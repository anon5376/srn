package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"srn/internal/chain"
	"srn/internal/ident"
	"strings"
	"testing"
	"time"
)

type journalWallet struct {
	fakeSRN
	t        *testing.T
	crash    string
	preError bool
	included bool
	lookups  int
	secret   string
}

func (w *journalWallet) send(to chain.Address, amt uint64, p *paymentLimit) (chain.Hash, error) {
	if w.preError {
		return chain.Hash{}, errors.New(w.secret)
	}
	w.sends++
	tx := &chain.Tx{Type: chain.TxTransfer, Amount: amt, To: &to, Tip: 1000, MaxFee: 1000}
	if err := p.authorize(tx); err != nil {
		return chain.Hash{}, err
	}
	w.check(p, "reserved", 0)
	if w.crash == "reserved" {
		panic("simulated exit")
	}
	if err := p.beforeSubmit(tx); err != nil {
		return chain.Hash{}, err
	}
	w.check(p, "signed", 1)
	if w.crash == "signed" {
		panic("simulated exit")
	}
	if err := p.submitted(tx); err != nil {
		return chain.Hash{}, err
	}
	w.check(p, "submitted", 1)
	if w.crash == "submitted" {
		panic("simulated exit")
	}
	return tx.ID(), nil
}
func (w *journalWallet) check(p *paymentLimit, state string, ids int) {
	w.t.Helper()
	j := p.server.journal
	path := j.path(p.server.activeEntry.Key)
	e, err := j.read(path)
	if err != nil || e.State != state || len(e.Transactions) != ids {
		w.t.Fatal("incorrect write-ahead state", state, err)
	}
	info, err := os.Stat(path)
	if err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != 0600 {
		w.t.Fatal("record permissions", err)
	}
}
func (w *journalWallet) status(context.Context, chain.Hash) (bool, error) {
	w.lookups++
	return w.included, nil
}
func TestJournalRestartAndConcurrentWalletLock(t *testing.T) {
	for _, stage := range []string{"reserved", "signed", "submitted", "done"} {
		t.Run(stage, func(t *testing.T) {
			w := &journalWallet{t: t, crash: stage}
			dir := t.TempDir()
			server := func() *mcpServer {
				return &mcpServer{backend: w, allowSend: true, remaining: chain.Coin, journal: &paymentJournal{dir: dir, name: "wallet.v1", seedID: "fixture", status: w.status}}
			}
			s := server()
			lock, err := s.journal.lock()
			if err != nil {
				t.Fatal(err)
			}
			var args map[string]json.RawMessage
			json.Unmarshal([]byte(fmt.Sprintf(`{"to":"%s","amount_coins":1e-8,"idempotency_key":"fixture"}`, strings.Repeat("a", 64))), &args)
			if _, err := server().call(context.Background(), "srn_send", args); !errors.Is(err, errBusy) {
				t.Fatal("second process acquired wallet lock", err)
			}
			lock.Close()
			func() {
				defer func() {
					if value := recover(); (value != nil) != (stage != "done") || value != nil && value != "simulated exit" {
						t.Fatalf("unexpected exit %v", value)
					}
				}()
				if _, err := s.call(context.Background(), "srn_send", args); err != nil {
					t.Fatal(err)
				}
			}()
			restarted := server()
			result, err := restarted.call(context.Background(), "srn_send", args)
			switch stage {
			case "reserved":
				if err == nil || w.lookups != 0 {
					t.Fatal("interrupted before submission", err)
				}
			case "done":
				if err != nil || !strings.Contains(result, "Submitted") || w.lookups != 0 {
					t.Fatal("retained result", err)
				}
			default:
				if err == nil || !strings.Contains(err.Error(), "included=false") || w.lookups < 1 {
					t.Fatal("unconfirmed signed transaction", err)
				}
				w.included = true
				result, err = restarted.call(context.Background(), "srn_send", args)
				if err != nil || !strings.Contains(result, "Confirmed transfer txid=") {
					t.Fatal(result, err)
				}
			}
			if w.sends != 1 || restarted.remaining != chain.Coin {
				t.Fatal("restart charged a second time")
			}
			args["amount_coins"] = json.RawMessage("2e-8")
			if _, err := restarted.call(context.Background(), "srn_send", args); !errors.Is(err, errKeyConflict) {
				t.Fatal("changed payment replayed", err)
			}
		})
	}
}
func (w *journalWallet) ask(_ ident.ID, _ string, _ uint64, _ *paymentLimit) (string, uint64, error) {
	return "", 0, errors.New(w.secret)
}
func TestMissingKeysAndRedactedRetryableErrors(t *testing.T) {
	w := &journalWallet{t: t, preError: true}
	s := &mcpServer{backend: w, remaining: chain.Coin, allowAsk: true, allowSend: true}
	setupJournal(t, s)
	w.secret = strings.Repeat("peer-supplied error ", 128) + s.journal.dir
	for _, tool := range []string{"srn_send", "srn_ask"} {
		args := fmt.Sprintf(`{"to":"%s","amount_coins":1e-8}`, strings.Repeat("a", 64))
		if tool == "srn_ask" {
			args = fmt.Sprintf(`{"target":"%s","question":"q"}`, strings.Repeat("a", 64))
		}
		r := exchange(t, s, callLine(tool, args))[0]
		if !r.Result.IsError || !strings.Contains(r.Result.Content[0].Text, "missing idempotency_key") {
			t.Fatal(r)
		}
		args = strings.TrimSuffix(args, "}") + `,"idempotency_key":"once"}`
		r = exchange(t, s, callLine(tool, args))[0]
		raw, _ := json.Marshal(r.Result)
		if !r.Result.IsError || r.Result.StructuredContent == nil || r.Result.StructuredContent.Code != "payment_failed" || len(raw) > 1000 || strings.Contains(string(raw), s.journal.dir) || strings.Contains(string(raw), "peer-supplied") {
			t.Fatal("unsafe diagnostic")
		}
		if _, err := os.Stat(s.journal.path("once")); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("pre-sign failure cached")
		}
	}
}
func TestEOFDoesNotStartQueuedPayment(t *testing.T) {
	w := &waitingWallet{entered: make(chan struct{}), release: make(chan struct{})}
	s := &mcpServer{backend: w, allowSend: true, remaining: chain.Coin}
	setupJournal(t, s)
	in, writer := io.Pipe()
	done := make(chan error, 1)
	go func() { done <- s.serve(in, io.Discard) }()
	args := fmt.Sprintf(`{"to":"%s","amount_coins":1e-8,"idempotency_key":"once"}`, strings.Repeat("a", 64))
	fmt.Fprintln(writer, callLine("srn_send", args))
	select {
	case <-w.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("first job did not start")
	}
	fmt.Fprintln(writer, callLine("srn_send", args))
	writer.Close()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("disconnect did not release worker")
	}
	if w.sends != 1 || s.remaining != chain.Coin {
		t.Fatal("queued payment ran after EOF")
	}
}

type partialAskWallet struct {
	fakeSRN
	calls        int
	replaceFirst bool
}

func (w *partialAskWallet) ask(_ ident.ID, _ string, _ uint64, p *paymentLimit) (string, uint64, error) {
	w.calls++
	attempts := 2
	if w.replaceFirst {
		attempts++
	}
	for i := 0; i < attempts; i++ {
		tx := &chain.Tx{Type: chain.TxChannelOpen, Nonce: uint64(i), Expiry: 77, Deposit: 1000, Tip: 1000, MaxFee: 1000}
		if err := p.authorize(tx); err != nil {
			return "", 0, err
		}
		if err := p.beforeSubmit(tx); err != nil {
			return "", 0, err
		}
		if i == 0 && w.replaceFirst {
			if err := p.rejected(tx); err != nil {
				return "", 0, err
			}
			p.release(tx)
			continue
		}
		if i < attempts-1 {
			if err := p.submitted(tx); err != nil {
				return "", 0, err
			}
		}
	}
	return "", 0, errors.New("untrusted peer string")
}
func TestRestartPartialAskReturnsBothOpenings(t *testing.T) {
	w := &partialAskWallet{}
	s := &mcpServer{allowAsk: true, remaining: chain.Coin, backend: w}
	setupJournal(t, s)
	line := callLine("srn_ask", fmt.Sprintf(`{"target":"%s","question":"q","idempotency_key":"q"}`, strings.Repeat("a", 64)))
	first := exchange(t, s, line)[0].Result.StructuredContent
	if first == nil || len(first.Transactions) != 2 {
		t.Fatal(first)
	}
	j := s.journal
	j.status = func(_ context.Context, id chain.Hash) (bool, error) { return id == first.Transactions[0].TxID, nil }
	restarted := &mcpServer{allowAsk: true, remaining: chain.Coin, backend: w, journal: j}
	result := exchange(t, restarted, line)[0].Result.StructuredContent
	if result == nil || result.Code != "payment_pending" || len(result.Transactions) != 2 || w.calls != 1 {
		t.Fatal(result)
	}
	for i, r := range result.Transactions {
		if r.Included == nil || *r.Included != (i == 0) || r.Channel == nil || r.Expiry != 77 {
			t.Fatal(r)
		}
	}
}

func TestEOFCompletesStartedSignature(t *testing.T) {
	w := &waitingWallet{signed: true, entered: make(chan struct{}), release: make(chan struct{})}
	s := &mcpServer{backend: w, allowSend: true, remaining: chain.Coin}
	setupJournal(t, s)
	in, writer := io.Pipe()
	done := make(chan error, 1)
	go func() { done <- s.serve(in, io.Discard) }()
	fmt.Fprintln(writer, callLine("srn_send", fmt.Sprintf(`{"to":"%s","amount_coins":1e-8,"idempotency_key":"signed"}`, strings.Repeat("a", 64))))
	select {
	case <-w.entered:
	case <-time.After(time.Second):
		t.Fatal("signing did not start")
	}
	writer.Close()
	close(w.release)
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("worker did not finish")
	}
	e, err := s.journal.read(s.journal.path("signed"))
	if err != nil || e == nil || len(e.Transactions) != 1 || e.Failure == nil {
		t.Fatal("signed outcome was lost", err)
	}
}
func TestRefundConfirmationAndGuides(t *testing.T) {
	var text string
	for _, spec := range mcpTools {
		if spec.Name == "srn_refund" {
			text = spec.Description
		}
	}
	if !strings.Contains(text, "Confirm") || !strings.Contains(text, "user") {
		t.Fatal("refund tool lacks confirmation")
	}
	doc, err := os.ReadFile("../../docs/MCP.md")
	if err != nil {
		t.Fatal(err)
	}
	guide, err := os.ReadFile("../../friend-kit/FRIEND-GUIDE.md")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(guide), strings.TrimSpace(string(doc))) {
		t.Fatal("friend MCP instructions differ from MCP guide")
	}
	for _, key := range []string{"-allow-ask", "idempotency_key", "srn_openings", "refund_max_fee", "[mcp_servers.srn.tools.srn_refund]\napproval_mode = \"prompt\""} {
		if !strings.Contains(string(doc), key) {
			t.Fatal("guide missing", key)
		}
	}
}

func TestReconcileConfirmedReplacementOpenings(t *testing.T) {
	w := &partialAskWallet{replaceFirst: true}
	s := &mcpServer{allowAsk: true, remaining: chain.Coin, backend: w}
	line := callLine("srn_ask", fmt.Sprintf(`{"target":"%s","question":"q","idempotency_key":"q"}`, strings.Repeat("a", 64)))
	first := exchange(t, s, line)[0].Result.StructuredContent
	if first == nil || len(first.Transactions) != 3 || !first.Transactions[0].Rejected {
		t.Fatal(first)
	}
	j := s.journal
	lookups := 0
	j.status = func(_ context.Context, id chain.Hash) (bool, error) {
		lookups++
		if id == first.Transactions[0].TxID {
			return false, errors.New("rechecked definitively rejected attempt")
		}
		return true, nil
	}
	restarted := &mcpServer{allowAsk: true, remaining: chain.Coin, backend: w, journal: j}
	result := exchange(t, restarted, line)[0].Result.StructuredContent
	if result == nil || result.Code != "answer_unavailable" || w.calls != 1 || lookups != 2 {
		t.Fatal(result)
	}
	e, err := j.read(j.path("q"))
	if err != nil || e.State != "done" || !e.Transactions[0].Rejected {
		t.Fatal(e, err)
	}
	// Replay a pre-marker journal for the same three attempts.
	e.Transactions[0].Rejected = false
	e.State = "submitted"
	if err := j.save(e); err != nil {
		t.Fatal(err)
	}
	j.status = func(_ context.Context, id chain.Hash) (bool, error) { return id != first.Transactions[0].TxID, nil }
	legacy := &mcpServer{allowAsk: true, remaining: chain.Coin, backend: w, journal: j}
	result = exchange(t, legacy, line)[0].Result.StructuredContent
	e, err = j.read(j.path("q"))
	if err != nil || e.State != "done" || result == nil || result.Code != "answer_unavailable" || w.calls != 1 {
		t.Fatal("legacy journal", result, err)
	}
}

func TestSignedJournalRetryUsesSavedWitnessUnderAddressLock(t *testing.T) {
	dir := t.TempDir()
	addr := chain.Address{1}
	scope := func() (string, error) { return walletScope("chain", addr), nil }
	j := &paymentJournal{dir: dir, name: walletScope("chain", addr), seedID: "pin", scope: scope, status: func(context.Context, chain.Hash) (bool, error) { return false, nil }}
	browser := &paymentJournal{dir: dir, name: walletScope("chain", addr)}
	tx := chain.Tx{Type: chain.TxTransfer, ChainID: "chain", From: addr, To: &addr, Amount: 20, Sig: []byte{1, 2, 3}}
	e := &journalEntry{Key: "retry", Tool: "srn_send", SeedID: "pin", State: "reserved"}
	if err := j.save(e); err != nil {
		t.Fatal(err)
	}
	path := receiptPath(dir, "mcp", "chain", addr)
	j.receipt = func() (string, error) { return path, nil }
	r := walletReceipt{Signed: &tx, JournalKey: filepath.Base(j.path(e.Key)), TxID: tx.ID(), Nonce: tx.Nonce}
	if err := r.save(path, unacknowledged); err != nil {
		t.Fatal(err)
	}
	if err := checkWalletNonce(dir, "chain", addr, tx.Nonce, ""); !errors.Is(err, errPendingNonce) {
		t.Fatal("alias missed pending reservation", err)
	}
	// The process stopped after saving the shared signed receipt, before journal update or submission.
	calls := 0
	j.replay = func(ctx context.Context, saved *chain.Tx) error {
		calls++
		if !reflect.DeepEqual(saved, &tx) {
			t.Fatal("changed signed wire transaction")
		}
		if lock, err := browser.lock(); !errors.Is(err, errBusy) {
			if lock != nil {
				lock.Close()
			}
			t.Fatal("replay outside address lock", err)
		}
		return nil
	}
	s := mcpServer{journal: j}
	if err := j.recoverPending(context.Background()); err != nil || calls != 0 {
		t.Fatal("startup should only reconcile", err)
	}
	for range 2 {
		if _, err := s.journalCall(context.Background(), e.Key, e.Tool, e.Fingerprint, nil); err != nil {
			t.Fatal(err)
		}
	}
	if calls != 1 {
		t.Fatal("expected one replay", calls)
	}
	other := paymentJournal{dir: dir, name: walletScope("another", addr)}
	lock, err := browser.lock()
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	l, err := other.lock()
	if err != nil {
		t.Fatal("different chains share a lock", err)
	}
	l.Close()
}
