package main

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"srn/internal/agent"
	"srn/internal/chain"
	"srn/internal/netx"
	"srn/internal/node"
)

// Browser intents retain individual receipts. The MCP nonce receipt is shared
// with its journal. Both writers hold the same per-wallet payment lock.
type walletReceipt struct {
	RequestID     string         `json:"request_id,omitempty"`
	Signed        *chain.Tx      `json:"signed,omitempty"`
	RefundOpening *chain.Hash    `json:"refund_opening,omitempty"`
	JournalKey    string         `json:"journal_key,omitempty"`
	TxID          chain.Hash     `json:"txid"`
	To            *chain.Address `json:"to,omitempty"`
	Amount        string         `json:"amount"`
	Nonce         uint64         `json:"nonce,string"`
	Status        string         `json:"status"`
	Warning       string         `json:"warning,omitempty"`
	Recorded      int64          `json:"recorded"`
}

const (
	unacknowledged    = "submission unconfirmed"
	confirmedTransfer = "confirmed"
	accepted          = "submitted"
	refused           = "rejected"
	nonceRefused      = "nonce conflict"
)

var errWalletReceipt = errors.New("Could not read or save the local transfer receipt.")
var errPendingNonce = problem("pending_nonce", "A pending transaction already uses this wallet nonce. Check its confirmation before sending again.")

func receiptPath(dir, writer, network string, from chain.Address) string {
	return filepath.Join(dir, walletScope(network, from)+"."+writer+".json")
}

// Each payment intent keeps its receipt after later transfers from this wallet.
func browserReceiptPath(dir, network string, from, to chain.Address, atoms, requestID string) string {
	digest := sha256.Sum256([]byte(to.String() + "/" + atoms + "/" + requestID))
	return filepath.Join(dir, fmt.Sprintf("intent-%x%s", digest, legacyReceiptSuffix("browser", network, from)))
}

func walletScope(network string, from chain.Address) string {
	return fmt.Sprintf("wallet-%x", sha256.Sum256([]byte(network+"/"+from.String())))
}

func legacyReceiptSuffix(writer, network string, from chain.Address) string {
	return fmt.Sprintf(".%s.%x.json", writer, sha256.Sum256([]byte(network+"/"+from.String())))
}

func readReceipt(path string) (*walletReceipt, error) {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, errWalletReceipt
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, mcpBodyLimit+1))
	var r walletReceipt
	if err != nil || len(data) > mcpBodyLimit || json.Unmarshal(data, &r) != nil || r.TxID == (chain.Hash{}) {
		return nil, errWalletReceipt
	}
	if tx := r.Signed; tx != nil && (tx.ID() != r.TxID || tx.Nonce != r.Nonce || len(tx.Sig) == 0) {
		return nil, errWalletReceipt
	}
	switch r.Status {
	case confirmedTransfer, accepted, unacknowledged, refused, nonceRefused:
		return &r, nil
	default:
		return nil, errWalletReceipt
	}
}

// Include pre-upgrade receipts even after the wallet's label has changed.
func receiptPaths(dir, writer, network string, from chain.Address) ([]string, error) {
	files, err := os.ReadDir(dir)
	if err != nil {
		return nil, errWalletReceipt
	}
	paths := []string{receiptPath(dir, writer, network, from)}
	suffix := legacyReceiptSuffix(writer, network, from)
	for _, file := range files {
		if strings.HasSuffix(file.Name(), suffix) {
			if !file.Type().IsRegular() {
				return nil, errWalletReceipt
			}
			paths = append(paths, filepath.Join(dir, file.Name()))
		}
	}
	return paths, nil
}

func checkWalletNonce(dir, network string, from chain.Address, nonce uint64, skip string) error {
	for _, writer := range []string{"browser", "mcp"} {
		paths, err := receiptPaths(dir, writer, network, from)
		if err != nil {
			return err
		}
		for _, path := range paths {
			if path != skip {
				if err := checkReceiptNonce(path, nonce); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func checkReceiptNonce(path string, nonce uint64) error {
	r, err := readReceipt(path)
	if err != nil {
		return err
	}
	if r != nil && r.Nonce >= nonce && (r.Status == accepted || r.Status == unacknowledged || r.Status == confirmedTransfer) {
		return errPendingNonce
	}
	return nil
}

func submissionStatus(err error) string {
	var remote *netx.RemoteError
	switch {
	case err == nil:
		return accepted
	case node.IsNonceConflict(err):
		return nonceRefused
	case errors.As(err, &remote):
		return refused
	default:
		return unacknowledged
	}
}

func (r *walletReceipt) save(path, status string) error {
	r.Status = status
	if agent.WriteWalletRecord(path, r) != nil {
		return errWalletReceipt
	}
	return nil
}
