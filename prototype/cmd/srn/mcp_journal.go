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
	"strings"
	"time"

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
	WalletAddress *chain.Address       `json:"wallet_address,omitempty"`
	ImportedFile  string               `json:"imported_file,omitempty"`
	LegacyFile    string               `json:"legacy_file,omitempty"`
	Signed        map[string]*chain.Tx `json:"signed,omitempty"`
	Key           string               `json:"key"`
	Fingerprint   [32]byte             `json:"fingerprint"`
	Tool          string               `json:"tool"`
	SeedID        string               `json:"seed_id"`
	State         string               `json:"state"`
	Transactions  []recoveryTx         `json:"transactions,omitempty"`
	Result        string               `json:"result,omitempty"`
	Failure       *diagnostic          `json:"error,omitempty"`
}
type paymentJournal struct {
	dir, name, seedID string
	scope             func() (string, error)
	network           string
	address           *chain.Address
	replay            func(context.Context, *chain.Tx) error
	receipt           func() (string, error)
	status            func(context.Context, chain.Hash) (bool, error)
}

func (j *paymentJournal) path(key string) string {
	separator := ".payment."
	if j.scope != nil {
		separator = ".mcp-payment."
	}
	return filepath.Join(j.dir, fmt.Sprintf("%s%s%x.json", j.name, separator, sha256.Sum256([]byte(key))))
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
	scope := j.name
	if j.scope != nil {
		var err error
		scope, err = j.scope()
		if err != nil || scope != j.name || scope == "" {
			return nil, errJournal
		}
	}
	f, err := os.OpenFile(filepath.Join(j.dir, scope+".payment.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, errJournal
	}
	if err := lockJournalFile(f); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

// Import a label-keyed journal under the wallet lock before allowing a new
// signature. Keep its original filename for a pre-upgrade receipt that may be
// the only durable copy of the witness after a crash.
func (j *paymentJournal) readKey(key string) (*journalEntry, error) {
	e, err := j.read(j.path(key))
	if e != nil || err != nil || j.scope == nil {
		return e, err
	}
	files, err := os.ReadDir(j.dir)
	if err != nil {
		return nil, errJournal
	}
	var match *journalEntry
	var source string
	suffix := fmt.Sprintf(".payment.%x.json", sha256.Sum256([]byte(key)))
	for _, file := range files {
		label, ok := strings.CutSuffix(file.Name(), suffix)
		if !ok {
			continue
		}
		entry, err := j.readForWallet(file, label)
		if err != nil {
			return nil, err
		}
		if entry == nil {
			continue
		}
		if entry.Key != key {
			return nil, errJournal
		}
		if entry.SeedID != j.seedID && len(entry.Signed) == 0 {
			return nil, problem("wrong_node", "Use the original pinned node to reconcile this legacy payment.")
		}
		// An earlier upgrade may have already imported the label record.
		// Its durable successor can contain a later reconciliation result.
		if match != nil {
			if match.LegacyFile == file.Name() {
				continue
			}
			if entry.LegacyFile != source {
				return nil, errJournal
			}
		}
		match, source = entry, file.Name()
	}
	if match != nil {
		if match.LegacyFile == "" {
			match.LegacyFile = source
		} else if match.LegacyFile != source {
			match.ImportedFile = source
		}
		err = j.save(match)
	}
	return match, err
}

// Label-prefixed and address-scoped files share the same key digest. Signed
// transactions identify their wallet even if the label's key files are gone.
func (j *paymentJournal) readForWallet(file os.DirEntry, label string) (*journalEntry, error) {
	if !file.Type().IsRegular() || !agent.ValidWalletLabel(label) {
		return nil, errJournal
	}
	old := *j
	old.name, old.scope = label, nil
	entry, err := old.read(filepath.Join(j.dir, file.Name()))
	if err != nil || entry == nil || j.scope == nil {
		return entry, err
	}
	var scope string
	for id, tx := range entry.Signed {
		if tx == nil || tx.ID().String() != id || len(tx.Sig) == 0 {
			return nil, errJournal
		}
		owner := walletScope(tx.ChainID, tx.From)
		if scope != "" && scope != owner {
			return nil, errJournal
		}
		scope = owner
	}
	// A crash can leave the signature in the nonce receipt alone. Its
	// journal filename binds that witness to the otherwise unsigned record.
	if scope == "" && j.receipt != nil {
		path, err := j.receipt()
		if err != nil {
			return nil, err
		}
		r, err := readReceipt(path)
		if err != nil {
			return nil, err
		}
		if r != nil && (r.JournalKey == file.Name() || entry.LegacyFile != "" && r.JournalKey == entry.LegacyFile) && r.Signed != nil {
			scope = walletScope(r.Signed.ChainID, r.Signed.From)
		}
	}
	if scope == "" {
		if entry.WalletAddress == nil || *entry.WalletAddress == (chain.Address{}) || j.network == "" {
			return nil, problem("ambiguous_legacy_record", "ambiguous legacy record: resolve manually")
		}
		scope = walletScope(j.network, *entry.WalletAddress)
	}
	if scope != j.name {
		return nil, nil
	}
	return entry, nil
}

func (j *paymentJournal) recoverPending(ctx context.Context) error {
	files, err := os.ReadDir(j.dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return errJournal
	}
	var scanErr error
	for _, file := range files {
		if err := ctx.Err(); err != nil {
			return err
		}
		name := file.Name()
		var e *journalEntry
		var err error
		if j.scope != nil && strings.HasPrefix(name, j.name+".mcp-payment.") && len(name) == len(j.name+".mcp-payment.")+64+len(".json") && strings.HasSuffix(name, ".json") {
			e, err = j.read(filepath.Join(j.dir, name))
		} else {
			i := strings.LastIndex(name, ".payment.")
			if i < 1 || !strings.HasSuffix(name, ".json") || len(name[i:]) != len(".payment.")+64+len(".json") {
				continue
			}
			label := name[:i]
			if label != j.name && j.scope == nil {
				continue
			}
			e, err = j.readForWallet(file, label)
		}
		if err == nil && e != nil && e.State != "done" && e.SeedID == j.seedID {
			err = j.recoverEntry(ctx, e.Key)
		}
		if err != nil {
			scanErr = err
		}
	}
	return scanErr
}

func (j *paymentJournal) recoverEntry(ctx context.Context, key string) error {
	for {
		lock, err := j.lock()
		if errors.Is(err, errBusy) {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(50 * time.Millisecond):
				continue
			}
		}
		if err != nil {
			return err
		}
		defer lock.Close()
		// A concurrent wallet could have finished this key before we took the lock.
		e, err := j.readKey(key)
		if err != nil || e == nil {
			return err
		}
		return j.reconcile(ctx, e, false)
	}
}

func (j *paymentJournal) reconcile(ctx context.Context, e *journalEntry, retry bool) error {
	if e.SeedID != j.seedID {
		return problem("wrong_node", "Use the original pinned node to reconcile this payment.")
	}
	if e.State == "done" {
		return nil
	}
	// A crash can separate the shared nonce reservation and the journal update.
	if j.receipt != nil {
		path, err := j.receipt()
		if err != nil {
			return err
		}
		r, err := readReceipt(path)
		if err != nil {
			return err
		}
		if r != nil && (r.JournalKey == filepath.Base(j.path(e.Key)) || (e.LegacyFile != "" && r.JournalKey == e.LegacyFile) || (e.ImportedFile != "" && r.JournalKey == e.ImportedFile)) && r.Signed != nil {
			found := false
			for i, rec := range e.Transactions {
				if rec.TxID == r.TxID {
					found = true
					if r.Status == refused || r.Status == nonceRefused {
						e.Transactions[i].Rejected = true
					}
				}
			}
			if !found {
				e.addSigned(r.Signed, r.Status == refused || r.Status == nonceRefused)
				if err := j.save(e); err != nil {
					return err
				}
			}
		}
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
		if retry && !included && j.replay != nil {
			tx := e.Signed[e.Transactions[i].TxID.String()]
			if tx != nil {
				if tx.ID() != e.Transactions[i].TxID {
					return errJournal
				}
				if err := j.replay(ctx, tx); err != nil {
					if status := submissionStatus(err); status == refused || status == nonceRefused {
						e.Transactions[i].Rejected = true
						continue
					}
					return problem("payment_pending", "Saved signed transaction could not be acknowledged. Retry the same key.")
				}
				if e.Tool == "srn_send" {
					e.State = "done"
					e.Result = fmt.Sprintf("Submitted txid=%s", tx.ID())
					e.Failure = nil
					return j.save(e)
				}
			}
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
	if errors.Is(err, errBusy) {
		// A final, atomically replaced record needs no signer or nonce lock.
		e, readErr := j.read(j.path(key))
		if readErr != nil {
			return "", readErr
		}
		if e != nil && e.State == "done" && e.SeedID == j.seedID {
			if e.Fingerprint != fp {
				return "", errKeyConflict
			}
			return e.result()
		}
	}
	if err != nil {
		return "", err
	}
	defer lock.Close()
	e, err := j.readKey(key)
	if err != nil {
		return "", err
	}
	if e != nil {
		if fp != e.Fingerprint {
			return "", errKeyConflict
		}
		if err := j.reconcile(ctx, e, true); err != nil {
			return "", err
		}
		return e.result()
	}
	e = &journalEntry{WalletAddress: j.address, Key: key, Fingerprint: fp, Tool: name, SeedID: j.seedID}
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
	// Finish recording a signature even if its client disconnected during
	// signing. If cancellation is already known, this attempt will never be sent.
	var cancelled error
	if p.ctx != nil {
		cancelled = p.ctx.Err()
	}
	e := p.server.activeEntry
	if e == nil {
		return cancelled
	}
	if e.State == "" {
		return errJournal
	}
	e.addSigned(tx, cancelled != nil)
	if err := p.server.journal.save(e); err != nil {
		return err
	}
	return cancelled
}
func (e *journalEntry) addSigned(tx *chain.Tx, rejected bool) {
	if e.Signed == nil {
		e.Signed = make(map[string]*chain.Tx)
	}
	e.Signed[tx.ID().String()] = tx
	r := recoveryTx{TxID: tx.ID(), Rejected: rejected}
	if tx.Type == chain.TxChannelOpen {
		cid := chain.ChannelID(tx.From, tx.Nonce)
		r.Channel = &cid
		r.Expiry = tx.Expiry
	}
	e.Transactions = append(e.Transactions, r)
	e.State = "signed"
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
