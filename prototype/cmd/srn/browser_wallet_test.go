package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"srn/internal/agent"
	"srn/internal/chain"
	"srn/internal/gateway"
	"srn/internal/ident"
	"srn/internal/netx"
	"srn/internal/node"
	"srn/internal/pqc"
	"srn/internal/transport"
)

type browserChainFixture struct {
	account  node.AccountView
	network  string
	included chain.Hash
	pending  chain.Hash
}

func (f *browserChainFixture) Account(chain.Address) (node.AccountView, error) { return f.account, nil }
func (f *browserChainFixture) Tip() (gateway.Tip, error)                       { return gateway.Tip{ChainID: f.network}, nil }
func (f *browserChainFixture) Tx(id chain.Hash) (node.TxStatus, error) {
	return node.TxStatus{Included: id == f.included, Pending: id == f.pending, Confs: 2}, nil
}

func TestBrowserWallet(t *testing.T) {
	dir := t.TempDir()
	seed := bytes.Repeat([]byte("LOCAL-FIXTURE---"), 2)
	signer, err := agent.WalletSigner(seed)
	if err != nil {
		t.Fatal(err)
	}
	sender := chain.AddressOf(signer.Suite(), signer.Public())
	to := chain.Address{7}
	pub, _ := json.Marshal(agent.PublicInfo{Wallet: sender})
	for name, data := range map[string][]byte{"fixture.seed": seed, "fixture.pub.json": pub} {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	f := &browserChainFixture{network: "fixture", account: node.AccountView{Address: sender, Account: chain.Account{Balance: 500000, Nonce: 3}, BaseFee: 1}}
	// Serve a pinned RPC peer on loopback and verify the actual signed transaction.
	root, err := ident.NewRoot(pqc.SigHybFast, bytes.Repeat([]byte{13}, 32))
	if err != nil {
		t.Fatal(err)
	}
	session, err := ident.NewSession(root, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	var lost atomic.Pointer[[]byte]
	var submitted atomic.Int32
	var mined, pending atomic.Pointer[chain.Hash]
	var stale, wrongNetwork atomic.Bool
	var outcome atomic.Int32
	var nonceRejected atomic.Bool
	var activePath atomic.Value
	requestID := func(n int) string { return fmt.Sprintf("%032x", n) }
	pathFor := func(id string) string { return browserReceiptPath(dir, "fixture", sender, to, "500", id) }
	path := pathFor(requestID(1))
	activePath.Store(path)
	go netx.Serve(ln, session, nil, func(c *transport.Conn) {
		netx.ServeRPC(c, func(_ *ident.SessionCert, op string, b json.RawMessage) (any, error) {
			if op == "chain.best_tip" {
				q, err := netx.Decode[node.BestTipQuery](b)
				network := "fixture"
				if wrongNetwork.Load() {
					network = "other"
				}
				return node.BestTipReply{Challenge: q.Challenge, Header: chain.Header{ChainID: network}}, err
			}
			if op == "chain.account" {
				acct := f.account
				if nonceRejected.Swap(false) {
					acct.Nonce++
				}
				if stale.Load() {
					acct.BaseFee++
				}
				if outcome.Load() == 4 {
					return netx.Hijack{Reply: acct, Take: func(c *transport.Conn) { c.Close() }}, nil
				}
				return acct, nil
			}
			if op == "chain.tx_status" {
				id, err := netx.Decode[chain.Hash](b)
				p, m := mined.Load(), pending.Load()
				return node.TxStatus{Included: p != nil && *p == id, Pending: m != nil && *m == id}, err
			}
			if op == "chain.submit" {
				tx, err := netx.Decode[chain.Tx](b)
				if err != nil || tx.To == nil || *tx.To != to || tx.From != sender || tx.Amount != 500 || tx.Nonce != f.account.Nonce ||
					tx.Type != chain.TxTransfer || tx.ChainID != "fixture" || tx.MaxFee != tx.Size()+tx.Tip ||
					pqc.Verify(tx.Suite, signer.Public(), tx.SigningBytes(), tx.Sig) != nil {
					return nil, errors.New("bad fixture transfer")
				}
				r, err := readReceipt(activePath.Load().(string))
				if err != nil || r == nil || r.TxID != tx.ID() || r.Status != unacknowledged || r.Nonce != tx.Nonce || r.To == nil || *r.To != to || r.Amount != coins(500) {
					t.Error("public receipt was not durable at first submit")
				}
				if r.Signed == nil || !bytes.Equal(r.Signed.Sig, tx.Sig) {
					t.Error("signed witness missing on disk before first submission")
				}
				locker := paymentJournal{dir: dir, name: walletScope("fixture", sender)}
				if lock, err := locker.lock(); !errors.Is(err, errBusy) {
					if lock != nil {
						lock.Close()
					}
					t.Error("signed transfer submitted outside the address lock")
				}
				if prior := lost.Load(); prior != nil && !bytes.Equal(*prior, b) {
					t.Error("retry changed signed transaction")
				}
				submitted.Add(1)
				switch outcome.Load() {
				case 1:
					return nil, errors.New("mempool full")
				case 3:
					nonceRejected.Store(true)
					return nil, errors.New("tx: bad nonce 4 (want 5)")
				case 2:
					witness := append([]byte(nil), b...)
					lost.Store(&witness)
					c.Close()
					return nil, nil
				}
				return map[string]any{"txid": tx.ID()}, nil
			}
			return nil, errors.New("unexpected RPC")
		})
	})
	w := browserWallet{network: "fixture", directory: dir, limit: 500000, token: strings.Repeat("d", 64),
		connect: func(ctx context.Context) (*netx.Client, error) {
			id := session.ID()
			c, err := netx.DialContext(ctx, ln.Addr().String(), session, &id, nil, time.Second*5)
			return &netx.Client{C: c, Timeout: time.Second * 5}, err
		}}
	call := func(op string, req any, want int) []byte {
		t.Helper()
		b, _ := json.Marshal(req)
		code, res := w.handle(context.Background(), op, b, f)
		if code != want {
			t.Fatalf("%s returned %d, expected %d: %s", op, code, want, res)
		}
		for _, secret := range []string{string(seed), hex.EncodeToString(seed), base64.StdEncoding.EncodeToString(seed), w.token, dir, ".seed"} {
			if bytes.Contains(res, []byte(secret)) {
				t.Fatalf("%s leaked private material", op)
			}
		}
		return res
	}
	if !bytes.Contains(call("list", struct{}{}, 200), []byte(sender.String())) {
		t.Fatal("missing local wallet")
	}
	req := map[string]string{"from": sender.String(), "to": to.String(), "atoms": "500", "request_id": requestID(1)}
	for _, bad := range []string{"0", "-1", "1.1", "0001", "18446744073709551616", "500001", "500000"} {
		req["atoms"] = bad
		call("quote", req, 400)
	}
	req["atoms"] = "500"
	req["to"] = "../other"
	call("quote", req, 400)
	req["to"] = to.String()
	f.account.Balance = 500
	call("quote", req, 400)
	f.account.Balance = 500000
	req["fee"] = "0"
	call("quote", req, 400)
	delete(req, "fee")
	intent := 1
	newPayment := func() {
		intent++
		req["request_id"] = requestID(intent)
		path = pathFor(req["request_id"])
		activePath.Store(path)
	}
	var expectedID string
	quote := func() map[string]string {
		t.Helper()
		var q browserQuote
		if err := json.Unmarshal(call("quote", req, 200), &q); err != nil {
			t.Fatal(err)
		}
		if q.ID == "" {
			t.Fatal("expected approval quote, got a receipt")
		}
		expectedID = q.TxID.String()
		return map[string]string{"id": q.ID, "confirm": fmt.Sprintf("%x", walletConfirmation(w.token, q.ID))}
	}
	approve := quote()
	call("send", map[string]string{"id": approve["id"]}, 403)
	call("send", map[string]string{"id": approve["id"], "confirm": strings.Repeat("1", 64)}, 403)
	replaced := quote()
	call("send", approve, 403)
	approve = replaced
	w.pending.expires = time.Now().Add(-time.Second)
	call("send", approve, 403)
	approve = quote()
	stale.Store(true)
	call("send", approve, 409)
	stale.Store(false)
	call("send", approve, 403)
	approve = quote()
	if submitted.Load() != 0 {
		t.Fatal("sent before approval")
	}
	wrongNetwork.Store(true)
	call("send", approve, 502)
	wrongNetwork.Store(false)
	w.network = "other"
	call("quote", req, 502)
	w.network = "fixture"
	approve = quote()
	var receipt walletReceipt
	if err := json.Unmarshal(call("send", approve, 200), &receipt); err != nil || receipt.Status != "submitted" || receipt.TxID.String() != expectedID {
		t.Fatal("missing verified receipt")
	}
	call("send", approve, 403)
	call("status", map[string]string{"id": receipt.TxID.String()}, 200)
	if submitted.Load() != 1 {
		t.Fatal("expected exactly one signed submission")
	}
	f.pending = receipt.TxID
	if body := call("quote", req, 200); !bytes.Contains(body, []byte(accepted)) || w.pending != nil {
		t.Fatal(string(body))
	}
	f.account.Nonce++
	for _, tc := range []struct {
		mode   int32
		status string
	}{{1, refused}, {3, nonceRefused}, {2, unacknowledged}} {
		newPayment()
		outcome.Store(tc.mode)
		if err := json.Unmarshal(call("send", quote(), 200), &receipt); err != nil || receipt.Status != tc.status {
			t.Fatalf("wrong submission outcome: %+v", receipt)
		}
		reopened := browserWallet{directory: dir, network: "fixture"}
		code, body := reopened.handle(context.Background(), "list", []byte("{}"), nil)
		var entries []walletEntry
		if code != 200 || json.Unmarshal(body, &entries) != nil || len(entries) != 1 || entries[0].Receipt == nil {
			t.Fatal("receipt missing after reopen")
		}
		r := entries[0].Receipt
		if r.Status != tc.status || r.TxID.String() != expectedID || r.Nonce != f.account.Nonce || r.To == nil || *r.To != to || r.Amount != coins(500) {
			t.Fatalf("bad recovered receipt: %+v", r)
		}
	}
	info, err := os.Stat(path)
	if err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != 0600 {
		t.Fatal("receipt is not private", err)
	}
	req["atoms"] = "501"
	if body := call("quote", req, 409); !bytes.Contains(body, []byte("pending transaction")) {
		t.Fatal("missing pending nonce diagnostic")
	}
	req["atoms"] = "500"
	outcome.Store(0)
	// A new bridge instance has no prior quote or in-memory signature.
	w = browserWallet{directory: dir, network: w.network, limit: w.limit, token: w.token, connect: w.connect}
	f.account.BaseFee++ // replay the originally approved max fee
	if body := call("send", quote(), 200); !bytes.Contains(body, []byte(accepted)) || bytes.Contains(body, []byte(`"signed"`)) {
		t.Fatal("replay failed or exposed witness", string(body))
	}
	// Drop the RPC stream after account lookup, before the peer sees chain.submit.
	f.account.BaseFee = 1
	f.account.Nonce++
	newPayment()
	outcome.Store(4)
	lost.Store(nil)
	if body := call("send", quote(), 200); !bytes.Contains(body, []byte(unacknowledged)) || submitted.Load() != 5 {
		t.Fatal("pre-submit interruption", string(body))
	}
	saved, err := readReceipt(path)
	if err != nil || saved == nil || saved.Signed == nil {
		t.Fatal("missing signed transaction after interruption", err)
	}
	wire, _ := json.Marshal(saved.Signed)
	lost.Store(&wire)
	outcome.Store(0)
	w = browserWallet{directory: dir, network: w.network, limit: w.limit, token: w.token, connect: w.connect}
	if body := call("send", quote(), 200); !bytes.Contains(body, []byte(accepted)) {
		t.Fatal("failed pre-submit recovery", string(body))
	}
	if submitted.Load() != 6 {
		t.Fatal("unexpected number of signed submissions", submitted.Load())
	}
	// The node evicted the acknowledged transfer. Approval replays exactly
	// the witness already on disk, even after restarting the bridge.
	approval := quote()
	pending.Store(&saved.TxID)
	if body := call("send", approval, 200); !bytes.Contains(body, []byte(accepted)) || submitted.Load() != 6 {
		t.Fatal("pending witness resubmitted after lock-time check", string(body))
	}
	pending.Store(nil)
	if body := call("send", quote(), 200); !bytes.Contains(body, []byte(accepted)) || submitted.Load() != 7 {
		t.Fatal("evicted acknowledged witness was not replayed", string(body))
	}
	// Lose the acknowledgement, then mine the exact witness before retrying.
	for _, mineBeforeQuote := range []bool{true, false} {
		f.account.Nonce++
		newPayment()
		outcome.Store(2)
		lost.Store(nil)
		var r walletReceipt
		if err := json.Unmarshal(call("send", quote(), 200), &r); err != nil || r.Status != unacknowledged {
			t.Fatal("fixture did not lose acknowledgement", err)
		}
		before := submitted.Load()
		if mineBeforeQuote {
			f.account.Nonce++
			// An advanced nonce alone cannot establish inclusion or authorize a replacement.
			if body := call("quote", req, 409); !bytes.Contains(body, []byte(r.TxID.String())) {
				t.Fatal(string(body))
			}
			f.included = r.TxID
			if body := call("quote", req, 200); !bytes.Contains(body, []byte(confirmedTransfer)) || !bytes.Contains(body, []byte(r.TxID.String())) {
				t.Fatal(string(body))
			}
		} else {
			approval := quote()
			f.account.Nonce++
			mined.Store(&r.TxID)
			if body := call("send", approval, 200); !bytes.Contains(body, []byte(confirmedTransfer)) {
				t.Fatal(string(body))
			}
		}
		stored, err := readReceipt(path)
		if err != nil || stored.Status != confirmedTransfer || stored.TxID != r.TxID || submitted.Load() != before {
			t.Fatal("mined witness was replaced", err)
		}
		// A fresh bridge must answer a lost confirmation from disk, even offline.
		reopened := browserWallet{directory: dir, network: w.network}
		data, err := json.Marshal(req)
		if err != nil {
			t.Fatal(err)
		}
		code, body := reopened.handle(context.Background(), "quote", data, nil)
		var replay walletReceipt
		if code != 200 || json.Unmarshal(body, &replay) != nil || replay.TxID != r.TxID || replay.RequestID != req["request_id"] || replay.Status != confirmedTransfer || replay.Signed != nil || reopened.pending != nil {
			t.Fatal("confirmed intent did not return its public receipt", string(body))
		}
	}

	t.Run("legacy_receipt_after_wallet_rename", func(t *testing.T) {
		before := submitted.Load()
		req["request_id"] = initialBrowserRequest
		f.account.Nonce++
		// The old format did not store a signed witness. Its label can be
		// gone and a newer scoped receipt can coexist in the directory.
		old := walletReceipt{TxID: chain.Hash{93}, To: &to, Amount: coins(500), Nonce: f.account.Nonce}
		legacy := filepath.Join(dir, "retired.label"+legacyReceiptSuffix("browser", w.network, sender))
		if err := old.save(legacy, unacknowledged); err != nil {
			t.Fatal(err)
		}
		for _, amount := range []string{"501", "500"} {
			req["atoms"] = amount
			if body := call("quote", req, 409); !bytes.Contains(body, []byte(old.TxID.String())) || w.pending != nil {
				t.Fatal("legacy pending nonce yielded a quote", string(body))
			}
		}
		f.account.Nonce++
		call("quote", req, 409) // a different nonce does not prove inclusion
		f.included = old.TxID
		if body := call("quote", req, 200); !bytes.Contains(body, []byte(confirmedTransfer)) {
			t.Fatal(string(body))
		}
		r, err := readReceipt(legacy)
		if err != nil || r == nil || r.Status != confirmedTransfer || submitted.Load() != before {
			t.Fatal("legacy transfer was not reconciled in place", err)
		}
		// Lose the confirmation reply and restart the bridge. Repeated retries
		// must return the same public receipt and leave no approvable quote.
		w = browserWallet{directory: dir, network: w.network, limit: w.limit, token: w.token, connect: w.connect}
		for range 2 {
			var got walletReceipt
			body := call("quote", req, 200)
			if json.Unmarshal(body, &got) != nil || got.TxID != old.TxID || got.Status != confirmedTransfer || got.Signed != nil || w.pending != nil {
				t.Fatal(string(body))
			}
		}
		newPayment()
		outcome.Store(0)
		lost.Store(nil)
		call("send", quote(), 200)
		req["request_id"] = initialBrowserRequest
		var got walletReceipt
		if json.Unmarshal(call("quote", req, 200), &got) != nil || got.TxID != old.TxID || w.pending != nil || submitted.Load() != before+1 {
			t.Fatal("old request became payable after Send again")
		}
	})

}
