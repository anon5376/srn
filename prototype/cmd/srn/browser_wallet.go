package main

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"srn/internal/agent"
	"srn/internal/chain"
	"srn/internal/gateway"
	"srn/internal/netx"
	"srn/internal/node"
)

type walletChain interface {
	Tip() (gateway.Tip, error)
	Account(chain.Address) (node.AccountView, error)
	Tx(chain.Hash) (node.TxStatus, error)
}

type browserWallet struct {
	directory, token, network string
	limit                     uint64
	connect                   func(context.Context) (*netx.Client, error)
	mu                        sync.Mutex
	pending                   *browserQuote
}

type browserQuote struct {
	ID                string        `json:"id"`
	TxID              chain.Hash    `json:"txid"`
	From              chain.Address `json:"from"`
	To                chain.Address `json:"to"`
	Amount            string        `json:"amount"`
	Fee               string        `json:"fee"`
	Total             string        `json:"total"`
	Network           string        `json:"network"`
	requestID         string
	recoveryPath      string
	label             string
	atoms, fee, nonce uint64
	expires           time.Time
}

type walletEntry struct {
	Label   string         `json:"label"`
	Address chain.Address  `json:"address"`
	Receipt *walletReceipt `json:"receipt,omitempty"`
}

func publicWallets(dir string) ([]walletEntry, error) {
	entries := []walletEntry{}
	root, err := os.OpenRoot(dir)
	if errors.Is(err, os.ErrNotExist) {
		return entries, nil
	}
	if err != nil {
		return nil, err
	}
	defer root.Close()
	files, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	for _, file := range files {
		name, ok := strings.CutSuffix(file.Name(), ".pub.json")
		if !ok || !agent.ValidWalletLabel(name) || !file.Type().IsRegular() {
			continue
		}
		seed, err := root.Lstat(name + ".seed")
		if err != nil || !seed.Mode().IsRegular() || seed.Size() != 32 {
			continue
		}
		info, err := file.Info()
		if err != nil || info.Size() > 4096 {
			continue
		}
		data, err := root.ReadFile(file.Name())
		var pub agent.PublicInfo
		if err == nil && json.Unmarshal(data, &pub) == nil && pub.Wallet != (chain.Address{}) {
			entries = append(entries, walletEntry{Label: name, Address: pub.Wallet})
		}
	}
	return entries, nil
}

func walletFor(dir, label, network string, expected chain.Address) (*node.Wallet, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	info, err := root.Lstat(label + ".seed")
	if err != nil || !info.Mode().IsRegular() || info.Size() != 32 {
		return nil, errors.New("invalid seed")
	}
	data, err := root.ReadFile(label + ".seed")
	if err != nil {
		return nil, err
	}
	defer clear(data)
	signer, err := agent.WalletSigner(data)
	if err != nil {
		return nil, err
	}
	wallet := node.NewWallet(signer, nil, network)
	if wallet.Addr != expected {
		return nil, errors.New("wallet identity mismatch")
	}
	return wallet, nil
}

func walletJSON(code int, obj any) (int, []byte) { b, _ := json.Marshal(obj); return code, b }
func walletError(code int, msg string) (int, []byte) {
	return walletJSON(code, map[string]string{"error": msg})
}

func walletDecode(data []byte, v any) bool {
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	return d.Decode(v) == nil && d.Decode(new(any)) == io.EOF
}

func walletConfirmation(token, id string) []byte {
	mac := hmac.New(sha256.New, []byte(token))
	mac.Write([]byte("srn-wallet-confirm-v1 " + id))
	return mac.Sum(nil)
}

func (w *browserWallet) handle(ctx context.Context, op string, b []byte, backend walletChain) (int, []byte) {
	switch op {
	case "list":
		if !walletDecode(b, &struct{}{}) {
			break
		}
		list, err := publicWallets(w.directory)
		if err != nil {
			return walletError(400, "Could not read the wallet directory.")
		}
		for i, e := range list {
			paths, err := receiptPaths(w.directory, "browser", w.network, e.Address)
			if err != nil {
				return walletError(500, err.Error())
			}
			for _, path := range paths {
				var saved *walletReceipt
				saved, err = readReceipt(path)
				if err != nil {
					break
				}
				if saved != nil && (list[i].Receipt == nil || saved.Recorded > list[i].Receipt.Recorded) {
					list[i].Receipt = saved
				}
			}
			if r := list[i].Receipt; r != nil {
				r.Signed = nil
				r.JournalKey = ""
			}
			if err != nil {
				return walletError(500, err.Error())
			}
		}
		return walletJSON(200, list)
	case "status":
		var req struct{ ID chain.Hash }
		if !walletDecode(b, &req) || req.ID == (chain.Hash{}) {
			break
		}
		st, err := backend.Tx(req.ID)
		if err != nil {
			return walletError(502, "Confirmation status unavailable.")
		}
		return walletJSON(200, st)
	case "quote", "send":
		if !w.mu.TryLock() {
			return walletError(409, "A wallet operation is already in progress.")
		}
		defer w.mu.Unlock()
		if op == "quote" {
			return w.quote(b, backend)
		}
		return w.send(ctx, b)
	}
	return walletError(400, "Invalid wallet request.")
}

// A page's first intent for each sender/recipient/amount is stable across reloads.
const initialBrowserRequest = "00000000000000000000000000000000"

func browserReceiptReply(r *walletReceipt) (int, []byte) {
	public := *r
	public.Signed = nil
	public.JournalKey = ""
	return walletJSON(200, public)
}

func (w *browserWallet) quote(b []byte, backend walletChain) (int, []byte) {
	w.pending = nil
	var req struct {
		From, To  chain.Address
		Atoms     string
		RequestID string `json:"request_id"`
	}
	if !walletDecode(b, &req) || req.From == (chain.Address{}) || req.To == (chain.Address{}) {
		return walletError(400, "Invalid sender or recipient address.")
	}
	if req.RequestID == "" {
		req.RequestID = initialBrowserRequest
	}
	if raw, err := hex.DecodeString(req.RequestID); err != nil || len(raw) != 16 || hex.EncodeToString(raw) != req.RequestID {
		return walletError(400, "Invalid payment request ID.")
	}
	amount, err := strconv.ParseUint(req.Atoms, 10, 64)
	if err != nil || amount == 0 || strconv.FormatUint(amount, 10) != req.Atoms {
		return walletError(400, "Enter a positive whole number of base units.")
	}
	entries, err := publicWallets(w.directory)
	var label string
	for _, e := range entries {
		if e.Address == req.From {
			label = e.Label
			break
		}
	}
	if err != nil || label == "" {
		return walletError(400, "Selected wallet is unavailable.")
	}
	paths, err := receiptPaths(w.directory, "browser", w.network, req.From)
	if err != nil {
		return walletError(500, err.Error())
	}
	var matched, pending *walletReceipt
	var matchedPath string
	for _, path := range paths {
		saved, err := readReceipt(path)
		if err != nil {
			return walletError(500, err.Error())
		}
		if saved == nil {
			continue
		}
		prev := saved.Signed
		same := saved.To != nil && *saved.To == req.To && saved.Amount == coins(amount)
		if prev != nil {
			if prev.Type != chain.TxTransfer || prev.ChainID != w.network || prev.From != req.From || prev.To == nil {
				return walletError(500, errWalletReceipt.Error())
			}
			same = *prev.To == req.To && prev.Amount == amount
		}
		same = same && (saved.RequestID == req.RequestID || saved.RequestID == "" && req.RequestID == initialBrowserRequest)
		if same {
			if matched != nil && matched.TxID != saved.TxID {
				return walletError(409, "Multiple saved transfers match this request. Check their receipts.")
			}
			matched, matchedPath = saved, path
		} else if (saved.Status == unacknowledged || saved.Status == accepted || saved.Status == confirmedTransfer) && (pending == nil || saved.Nonce > pending.Nonce) {
			pending = saved
		}
	}
	if matched != nil && matched.Status != unacknowledged && matched.Status != accepted {
		return browserReceiptReply(matched)
	}
	tip, err := backend.Tip()
	if err != nil || w.network == "" || tip.ChainID != w.network {
		return walletError(502, "Could not verify the expected wallet network.")
	}
	wallet, err := walletFor(w.directory, label, tip.ChainID, req.From)
	if err != nil {
		return walletError(400, "Selected wallet key does not match its public address.")
	}
	acct, err := backend.Account(req.From)
	if err != nil || acct.Address != req.From {
		return walletError(502, "Could not read the selected account.")
	}
	if matched != nil {
		saved, path := matched, matchedPath
		status, err := backend.Tx(saved.TxID)
		if err != nil {
			return walletError(502, "Could not check the saved transfer's transaction ID.")
		}
		if status.Included {
			j := paymentJournal{dir: w.directory, name: walletScope(w.network, req.From)}
			lock, err := j.lock()
			if err != nil {
				return walletError(409, "Wallet busy. Check the saved transfer again.")
			}
			defer lock.Close()
			current, err := readReceipt(path)
			if err != nil || current == nil || current.TxID != saved.TxID {
				return walletError(409, "The saved transfer changed. Check its status.")
			}
			if err := current.save(path, confirmedTransfer); err != nil {
				return walletError(500, err.Error())
			}
			return browserReceiptReply(current)
		}
		if saved.Status == accepted && status.Pending {
			return browserReceiptReply(saved)
		}
		if saved.Nonce != acct.Nonce || saved.Signed == nil {
			return walletError(409, "Check the saved transaction before retrying: "+saved.TxID.String())
		}
	}
	if pending != nil && pending.Nonce >= acct.Nonce {
		return walletError(409, "A pending transaction already uses this wallet nonce. Check transaction "+pending.TxID.String())
	}
	if amount > w.limit {
		return walletError(400, "Transfer exceeds the per-send limit.")
	}
	tx := chain.Tx{Type: chain.TxTransfer, To: &req.To, Amount: amount}
	wallet.Prepare(&tx, acct)
	var fee uint64
	if matched != nil {
		tx, fee = *matched.Signed, matched.Signed.MaxFee
	} else {
		fee, err = node.MinimumFee(&tx, acct.BaseFee)
		if err != nil {
			return walletError(400, "Could not quote the miner fee.")
		}
	}
	if fee > w.limit-amount {
		return walletError(400, "Amount and fee exceed the per-send limit.")
	}
	if amount+fee > acct.Balance {
		return walletError(400, "Insufficient balance for the amount and fee.")
	}
	var id [32]byte
	rand.Read(id[:])
	tx.MaxFee = fee
	q := &browserQuote{ID: hex.EncodeToString(id[:]), TxID: tx.ID(), From: req.From, To: req.To, Amount: coins(amount), Fee: coins(fee), Total: coins(amount + fee),
		requestID: req.RequestID, recoveryPath: matchedPath, label: label, Network: tip.ChainID, atoms: amount, fee: fee, nonce: acct.Nonce, expires: time.Now().Add(2 * time.Minute)}
	w.pending = q
	return walletJSON(200, q)
}

func (w *browserWallet) send(ctx context.Context, b []byte) (int, []byte) {
	var req struct{ ID, Confirm string }
	q := w.pending
	if !walletDecode(b, &req) || q == nil || q.ID != req.ID || !time.Now().Before(q.expires) {
		return walletError(403, "No current transfer approval. Review a fresh quote.")
	}
	proof, err := hex.DecodeString(req.Confirm)
	if err != nil || !hmac.Equal(proof, walletConfirmation(w.token, q.ID)) {
		return walletError(403, "Native confirmation required.")
	}
	w.pending = nil // consume even if the signer, network or acknowledgement fails
	j := paymentJournal{dir: w.directory, name: walletScope(q.Network, q.From)}
	lock, err := j.lock()
	if errors.Is(err, errBusy) {
		return walletError(409, "Another wallet operation holds the nonce. Review a fresh quote.")
	}
	if err != nil {
		return walletError(500, "Could not lock the wallet.")
	}
	defer lock.Close()
	wallet, err := walletFor(w.directory, q.label, w.network, q.From)
	if err != nil {
		return walletError(400, "Selected wallet key is unavailable.")
	}
	rpc, err := w.connect(ctx)
	if err != nil {
		return walletError(502, "Could not reach the pinned chain node.")
	}
	defer rpc.Close()
	var challenge chain.Hash
	rand.Read(challenge[:])
	var tip node.BestTipReply
	if err := rpc.Call("chain.best_tip", node.BestTipQuery{Challenge: challenge}, &tip); err != nil || tip.Challenge != challenge || tip.Header.ChainID != w.network {
		return walletError(502, "Could not verify the expected wallet network.")
	}
	wallet.RPC = rpc
	acct, err := wallet.Account()
	if err != nil || acct.Address != q.From {
		return walletError(502, "Could not refresh the account.")
	}
	path := q.recoveryPath
	if path == "" {
		path = browserReceiptPath(w.directory, w.network, q.From, q.To, strconv.FormatUint(q.atoms, 10), q.requestID)
	}
	saved, err := readReceipt(path)
	if err != nil {
		return walletError(500, err.Error())
	}
	if q.recoveryPath != "" && (saved == nil || saved.TxID != q.TxID) {
		return walletError(409, "The saved transfer changed. Check its status.")
	}
	replay := saved != nil
	if replay {
		if saved.Status != unacknowledged && saved.Status != accepted {
			return browserReceiptReply(saved)
		}
		if saved.TxID != q.TxID || saved.Signed == nil {
			return walletError(409, "The saved transfer changed. Check its status.")
		}
		status, err := wallet.TxStatus(q.TxID)
		if err != nil {
			return walletError(502, "Could not check the saved transfer's transaction ID.")
		}
		if status.Included {
			if err := saved.save(path, confirmedTransfer); err != nil {
				return walletError(500, err.Error())
			}
			return browserReceiptReply(saved)
		}
		if saved.Status == accepted && status.Pending {
			return browserReceiptReply(saved)
		}
	}
	if acct.Nonce != q.nonce || acct.Balance < q.atoms+q.fee {
		return walletError(409, "Balance or nonce changed. Review a fresh quote.")
	}
	wallet.FeeCap = q.fee
	tx := chain.Tx{Type: chain.TxTransfer, To: &q.To, Amount: q.atoms}
	wallet.Prepare(&tx, acct)
	if fee, err := node.MinimumFee(&tx, acct.BaseFee); !replay && (err != nil || fee != q.fee || tx.ID() != q.TxID) {
		return walletError(409, "Miner fee changed. Review a fresh quote.")
	}
	skip := ""
	if replay {
		skip = path
	}
	if err := checkWalletNonce(w.directory, w.network, q.From, acct.Nonce, skip); err != nil {
		if errors.Is(err, errPendingNonce) {
			return walletError(409, err.Error())
		}
		return walletError(500, err.Error())
	}
	receipt := walletReceipt{RequestID: q.requestID, TxID: q.TxID, To: &q.To, Amount: q.Amount, Nonce: q.nonce, Recorded: time.Now().UnixMilli()}
	var id chain.Hash
	if replay {
		receipt = *saved
		if receipt.Status == accepted {
			// Record uncertainty before the RPC: its acknowledgement can also be lost.
			if err := receipt.save(path, unacknowledged); err != nil {
				return walletError(500, err.Error())
			}
		}
		id, err = wallet.SubmitSigned(receipt.Signed)
	} else {
		id, err = wallet.SendAt(&tx, acct, func(signed *chain.Tx) error { receipt.Signed = signed; return receipt.save(path, unacknowledged) })
	}
	if errors.Is(err, errWalletReceipt) {
		return walletError(500, err.Error())
	}
	if err != nil && id == (chain.Hash{}) {
		return walletError(502, "Could not sign the transfer.")
	}
	status := submissionStatus(err)
	if status != unacknowledged && receipt.save(path, status) != nil {
		// The pre-submit receipt is already durable. Keep the known outcome in the reply.
		receipt.Warning = "Could not update the saved receipt."
	}
	receipt.Signed = nil
	return walletJSON(200, receipt)
}
