package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"srn/internal/agent"
	"srn/internal/chain"
)

// Only locally constructed messages and public transaction coordinates cross stdio.
type recoveryTx struct {
	TxID     chain.Hash  `json:"txid"`
	Channel  *chain.Hash `json:"channel_id,omitempty"`
	Expiry   uint64      `json:"refund_after_height,omitempty"`
	Rejected bool        `json:"rejected,omitempty"`
	Included *bool       `json:"included,omitempty"`
}

type diagnostic struct {
	Code         string       `json:"code"`
	Message      string       `json:"message"`
	Transactions []recoveryTx `json:"transactions,omitempty"`
}

func (d *diagnostic) Error() string {
	text := d.Message
	for _, tx := range d.Transactions {
		text += fmt.Sprintf(" txid=%s", tx.TxID)
		if tx.Channel != nil {
			text += fmt.Sprintf(" channel=%s refund_after_height=%d", *tx.Channel, tx.Expiry)
		}
		if tx.Rejected {
			text += " rejected=true"
		}
		if tx.Included != nil {
			text += fmt.Sprintf(" included=%t", *tx.Included)
		}
	}
	return text
}
func problem(code, message string) *diagnostic { return &diagnostic{Code: code, Message: message} }

var errJournal = problem("journal_unavailable", "Could not read or durably save the payment journal. Retry with the same idempotency_key.")
var errBusy = problem("busy", "busy: a paid call is in progress, retry later")
var errKeyConflict = problem("key_conflict", "idempotency_key already used with different arguments")

type journalEntry struct {
	Key          string       `json:"key"`
	Fingerprint  [32]byte     `json:"fingerprint"`
	Tool         string       `json:"tool"`
	SeedID       string       `json:"seed_id"`
	State        string       `json:"state"`
	Transactions []recoveryTx `json:"transactions,omitempty"`
	Result       string       `json:"result,omitempty"`
	Failure      *diagnostic  `json:"error,omitempty"`
}
type paymentJournal struct {
	dir, name, seedID string
	status            func(context.Context, chain.Hash) (bool, error)
}

func (j *paymentJournal) path(key string) string {
	return filepath.Join(j.dir, fmt.Sprintf("%s.payment.%x.json", j.name, sha256.Sum256([]byte(key))))
}
func (j *paymentJournal) save(e *journalEntry) error {
	if agent.WriteWalletRecord(j.path(e.Key), e) != nil {
		return errJournal
	}
	return nil
}
func (j *paymentJournal) read(path string) (*journalEntry, error) {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, errJournal
	}
	defer f.Close()
	var e journalEntry
	raw, err := io.ReadAll(io.LimitReader(f, 2*mcpBodyLimit+1))
	if err != nil || len(raw) > 2*mcpBodyLimit || json.Unmarshal(raw, &e) != nil || e.Key == "" || j.path(e.Key) != path || (e.Tool != "srn_send" && e.Tool != "srn_ask") || len(e.Transactions) > 4 {
		return nil, errJournal
	}
	if d := e.Failure; d != nil && (len(d.Code) > 48 || len(d.Message) > 320 || len(d.Transactions) > 4) {
		return nil, errJournal
	}
	switch e.State {
	case "reserved", "signed", "submitted", "done":
	default:
		return nil, errJournal
	}
	return &e, nil
}
func (e *journalEntry) result() (string, error) {
	if e.Failure != nil {
		return "", e.Failure
	}
	return e.Result, nil
}

// The wallet's OS lock spans read, first signature, submission and final fsync.
// A process exit releases it. An unconfirmed tx is never replaced on a retry.
func (j *paymentJournal) lock() (*os.File, error) {
	f, err := os.OpenFile(filepath.Join(j.dir, j.name+".payment.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, errJournal
	}
	if err := lockJournalFile(f); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}
func (j *paymentJournal) reconcile(ctx context.Context, e *journalEntry) error {
	if e.SeedID != j.seedID {
		return problem("wrong_node", "Use the original pinned node to reconcile this payment.")
	}
	if e.State == "done" {
		return nil
	}
	all := true
	confirmed := 0
	for i := range e.Transactions {
		if e.Transactions[i].Rejected {
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		included, err := j.status(ctx, e.Transactions[i].TxID)
		if err != nil {
			e.Transactions[i].Included = nil
			all = false
			continue
		}
		if included {
			confirmed++
		}
		e.Transactions[i].Included = &included
		all = all && included
	}
	switch {
	case len(e.Transactions) == 0:
		e.State = "done"
		e.Failure = problem("interrupted", "Payment interrupted before submission.")
	case all && confirmed == 0:
		e.State = "done"
		e.Failure = problem("payment_rejected", "All recorded submission attempts were rejected.")
		e.Failure.Transactions = e.Transactions
	case e.Tool == "srn_send" && e.Transactions[len(e.Transactions)-1].Included != nil && *e.Transactions[len(e.Transactions)-1].Included:
		e.State = "done"
		e.Result = fmt.Sprintf("Confirmed transfer txid=%s", e.Transactions[len(e.Transactions)-1].TxID)
		e.Failure = nil
	default:
		e.Failure = problem("payment_pending", "Payment interrupted. Check the recorded transactions before approving another payment.")
		// Older journals lack rejection markers. An ask opens exactly two
		// channels, so two confirmed openings also settle such a journal.
		if all || (e.Tool == "srn_ask" && confirmed == 2) {
			e.State = "done"
			e.Failure = problem("answer_unavailable", "Channel opening confirmed. No completed answer was recorded.")
		}
		e.Failure.Transactions = e.Transactions
	}
	return j.save(e)
}
func (s *mcpServer) journalCall(ctx context.Context, key, name string, fp [32]byte, args map[string]json.RawMessage) (string, error) {
	j := s.journal
	lock, err := j.lock()
	if err != nil {
		return "", err
	}
	defer lock.Close()
	e, err := j.read(j.path(key))
	if err != nil {
		return "", err
	}
	if e != nil {
		if fp != e.Fingerprint {
			return "", errKeyConflict
		}
		if err := j.reconcile(ctx, e); err != nil {
			return "", err
		}
		return e.result()
	}
	e = &journalEntry{Key: key, Fingerprint: fp, Tool: name, SeedID: j.seedID}
	s.activeEntry = e
	defer func() { s.activeEntry = nil }()
	result, err := s.execute(ctx, name, args)
	if e.State == "" {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return result, err
	}
	e.Result = result
	if err != nil {
		e.Failure = localDiagnostic(err)
	}
	// An uncertain send can still appear on chain after the process exits.
	if err == nil || len(e.Transactions) == 0 {
		e.State = "done"
	}
	if err := j.save(e); err != nil {
		return "", err
	}
	return e.result()
}
func (p *paymentLimit) beforeSubmit(tx *chain.Tx) error {
	e := p.server.activeEntry
	if e == nil {
		return nil
	}
	if e.State == "" {
		return errJournal
	}
	r := recoveryTx{TxID: tx.ID()}
	if tx.Type == chain.TxChannelOpen {
		cid := chain.ChannelID(tx.From, tx.Nonce)
		r.Channel = &cid
		r.Expiry = tx.Expiry
	}
	e.Transactions = append(e.Transactions, r)
	e.State = "signed"
	return p.server.journal.save(e)
}
func (p *paymentLimit) rejected(tx *chain.Tx) error {
	e := p.server.activeEntry
	if e == nil {
		return nil
	}
	last := len(e.Transactions) - 1
	if last < 0 || e.Transactions[last].TxID != tx.ID() {
		return errJournal
	}
	e.Transactions[last].Rejected = true
	return p.server.journal.save(e)
}

func (p *paymentLimit) submitted(tx *chain.Tx) error {
	e := p.server.activeEntry
	if e == nil {
		return nil
	}
	e.State = "submitted"
	return p.server.journal.save(e)
}
