package agent

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"

	"srn/internal/chain"
	"srn/internal/node"
)

// Opening contains only public data. Its filename distinguishes even competing
// openings at the same nonce. A record alone is not proof of inclusion.
type Opening struct {
	TxID    chain.Hash    `json:"txid"`
	Channel chain.Hash    `json:"channel"`
	Expiry  uint64        `json:"expiry"`
	Payer   chain.Address `json:"payer"`
	Chain   string        `json:"chain"`
}

func (o Opening) String() string {
	return fmt.Sprintf("channel=%s open_txid=%s refundable at height %d if still open", o.Channel, o.TxID, o.Expiry)
}
func (n *Node) openingPath(id chain.Hash) string {
	return filepath.Join(KeysDir, n.Cfg.Name+".opening."+id.String()+".json")
}
func (n *Node) saveOpening(o Opening) error {
	return WriteWalletRecord(n.openingPath(o.TxID), o)
}

// WriteWalletRecord publishes a private record durably before network submission.
func WriteWalletRecord(path string, record any) error {
	data, err := json.Marshal(record)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".wallet-record-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err = tmp.Write(data); err == nil {
		err = tmp.Sync()
	}
	closeErr := tmp.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return publishOpening(tmp.Name(), path)
}

var ErrRefundBalance = errors.New("wallet balance cannot cover the refund maximum miner fee")
var ErrChannelBalance = errors.New("wallet balance cannot cover both deposits, opening fees and both refund fees")
var ErrRefundFee = errors.New("refund maximum miner fee cannot cover the current signed transaction")

type RefundWait struct{ Opening Opening }

func (e *RefundWait) Error() string { return "too early: " + e.Opening.String() }

func refundQuote(w *node.Wallet, acct node.AccountView, tx *chain.Tx, requested uint64) (uint64, error) {
	w.Prepare(tx, acct)
	tx.MaxFee = math.MaxUint64
	if requested != 0 {
		tx.MaxFee = requested
		if _, err := node.MinimumFee(tx, acct.BaseFee); err != nil {
			return 0, ErrRefundFee
		}
		return requested, nil
	}
	if acct.BaseFee > math.MaxUint64/4 {
		return 0, ErrRefundFee
	}
	return node.MinimumFee(tx, acct.BaseFee*4)
}

func (n *Node) Refund(id chain.Hash) (chain.Hash, error) {
	return n.RefundWithFee(id, 0)
}
func (n *Node) RefundWithFee(id chain.Hash, requested uint64) (chain.Hash, error) {
	if !ValidWalletLabel(n.Cfg.Name) {
		return chain.Hash{}, errors.New("invalid wallet label")
	}
	var o Opening
	raw, err := os.ReadFile(n.openingPath(id))
	if err != nil {
		return chain.Hash{}, errors.New("opening record unavailable for this wallet")
	}
	if json.Unmarshal(raw, &o) != nil || o.TxID != id || o.Payer != n.Wallet.Addr || o.Chain != n.Wallet.Chain {
		return chain.Hash{}, errors.New("opening record does not match wallet or chain")
	}
	st, err := n.Wallet.TxStatus(id)
	if err != nil || !st.Included {
		return chain.Hash{}, errors.New("opening transaction is not confirmed")
	}
	ch, err := n.Wallet.Channel(o.Channel)
	if err != nil {
		return chain.Hash{}, err
	}
	if ch.Payer != o.Payer || ch.Cid != o.Channel || ch.Expiry != o.Expiry || ch.Opened != st.Height || ch.Closed {
		return chain.Hash{}, errors.New("recorded opening no longer matches an open channel")
	}
	acct, err := n.Wallet.Account()
	if err != nil {
		return chain.Hash{}, err
	}
	if acct.Height < ch.Expiry {
		return chain.Hash{}, &RefundWait{o}
	}
	tx := &chain.Tx{Type: chain.TxChannelRefund, Cid: &ch.Cid}
	fee, err := refundQuote(n.Wallet, acct, tx, requested)
	if err != nil {
		return chain.Hash{}, err
	}
	if fee > acct.Balance {
		return chain.Hash{}, ErrRefundBalance
	}
	old := n.Wallet.FeeCap
	n.Wallet.FeeCap = fee
	defer func() { n.Wallet.FeeCap = old }()
	// Refunds need no client key. Keep each signed attempt for this opening
	// even if the client disconnects before the chain returns its acknowledgement.
	attempt := struct {
		TxID    chain.Hash `json:"txid"`
		Opening chain.Hash `json:"open_txid"`
		State   string     `json:"state"`
	}{Opening: id}
	var path string
	txid, sendErr := n.Wallet.SendAt(tx, acct, func(signed *chain.Tx) error {
		attempt.TxID = signed.ID()
		path = filepath.Join(KeysDir, n.Cfg.Name+".refund."+attempt.TxID.String()+".json")
		attempt.State = "signed"
		return WriteWalletRecord(path, attempt)
	})
	if txid != (chain.Hash{}) {
		if sendErr == nil {
			attempt.State = "submitted"
		} else {
			attempt.State = "unconfirmed"
		}
		if err := WriteWalletRecord(path, attempt); err != nil {
			return txid, err
		}
	}
	return txid, sendErr
}

// Quote the two openings against one tip, including the public key only on
// the first transaction of an unregistered account.
func (n *Node) preflightChannels(service, relay uint64) error {
	acct, err := n.Wallet.Account()
	if err != nil {
		return err
	}
	left := acct.Balance
	for _, deposit := range []uint64{service, relay} {
		var h chain.Hash
		tx := chain.Tx{Type: chain.TxChannelOpen, Deposit: deposit, Payee: &h, Anchor: &h}
		n.Wallet.Prepare(&tx, acct)
		fee, err := node.MinimumFee(&tx, acct.BaseFee)
		if err != nil {
			return err
		}
		if deposit > left || fee > left-deposit {
			return ErrChannelBalance
		}
		left -= deposit + fee
		acct.Pub = n.Wallet.Signer.Public()
		acct.Nonce++
	}
	var cid chain.Hash
	fee, err := refundQuote(n.Wallet, acct, &chain.Tx{Type: chain.TxChannelRefund, Cid: &cid}, 0)
	if err != nil {
		return err
	}
	if fee > left/2 {
		return ErrChannelBalance
	}
	return nil
}

type OpeningStatus struct {
	Opening
	Status string `json:"status"`
}
type OpeningPage struct {
	Openings []OpeningStatus `json:"openings"`
	Next     string          `json:"next,omitempty"`
}

func RecordedOpenings(name, after string) (OpeningPage, error) {
	page := OpeningPage{Openings: []OpeningStatus{}}
	if !ValidWalletLabel(name) {
		return page, errors.New("invalid wallet label")
	}
	files, err := os.ReadDir(KeysDir)
	if errors.Is(err, os.ErrNotExist) {
		return page, nil
	}
	if err != nil {
		return page, err
	}
	prefix := name + ".opening."
	for _, file := range files {
		stem, ok := strings.CutPrefix(file.Name(), prefix)
		if !ok {
			continue
		}
		id, ok := strings.CutSuffix(stem, ".json")
		if !ok || len(id) != 64 || id <= after {
			continue
		}
		if len(page.Openings) == 50 {
			page.Next = page.Openings[49].TxID.String()
			break
		}
		var o Opening
		data, err := os.ReadFile(filepath.Join(KeysDir, file.Name()))
		if err != nil || json.Unmarshal(data, &o) != nil || o.TxID.String() != id {
			return page, errors.New("invalid opening record")
		}
		page.Openings = append(page.Openings, OpeningStatus{Opening: o})
	}
	return page, nil
}

func (n *Node) CheckOpenings(page *OpeningPage) error {
	acct, err := n.Wallet.Account()
	if err != nil {
		return err
	}
	for i := range page.Openings {
		o := &page.Openings[i]
		if o.Chain != n.Wallet.Chain || o.Payer != n.Wallet.Addr {
			o.Status = "different_wallet_or_chain"
			continue
		}
		tx, err := n.Wallet.TxStatus(o.TxID)
		if err != nil {
			return err
		}
		if !tx.Included {
			o.Status = "unconfirmed"
			continue
		}
		ch, err := n.Wallet.Channel(o.Channel)
		if err != nil {
			return err
		}
		switch {
		case ch.Payer != o.Payer || ch.Cid != o.Channel || ch.Opened != tx.Height || ch.Expiry != o.Expiry:
			o.Status = "mismatch"
		case ch.Closed:
			o.Status = "closed"
		case acct.Height < ch.Expiry:
			o.Status = "waiting"
		default:
			o.Status = "refundable"
		}
	}
	return nil
}
