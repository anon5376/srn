package main

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"srn/internal/agent"
	"srn/internal/chain"
	"srn/internal/ident"
	"srn/internal/netx"
	"srn/internal/node"
	"srn/internal/pqc"
	"srn/internal/transport"
)

// Use the normal MCP payer and channel-opening path without service discovery.
type openingWallet struct{ *srnBackend }

func (b openingWallet) ask(_ ident.ID, _ string, _ uint64, limit *paymentLimit) (string, uint64, error) {
	n, closeWallet, err := b.payer(limit)
	if err != nil {
		return "", 0, err
	}
	defer closeWallet()
	_, err = n.OpenChannel(chain.Address{7}, 50_000, 1000, "service")
	return "", 0, err
}

func waitForJournalDone(t *testing.T, j *paymentJournal, key string) *journalEntry {
	t.Helper()
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		e, err := j.read(j.path(key))
		if err != nil {
			t.Fatal(err)
		}
		if e != nil && e.State == "done" {
			return e
		}
	}
	t.Fatalf("journal %q did not settle without a retry", key)
	return nil
}

// Drive both command entry points through an authenticated loopback peer. The
// peer checks signatures on fixture refunds and one interrupted transfer.
func TestRefundCommandAndMCP(t *testing.T) {
	dir := t.TempDir()
	old, rootSuite, walletSuite := agent.KeysDir, agent.RootSuite, agent.WalletSuite
	agent.KeysDir, agent.RootSuite, agent.WalletSuite = dir, pqc.SigHybFast, pqc.SigHybFast
	t.Cleanup(func() { agent.KeysDir, agent.RootSuite, agent.WalletSuite = old, rootSuite, walletSuite })
	pi, err := agent.Keygen("wallet.v1")
	if err != nil {
		t.Fatal(err)
	}
	params := filepath.Join(dir, "params.json")
	data, _ := json.Marshal(chain.Params{ChainID: "fixture-chain"})
	if err := os.WriteFile(params, data, 0600); err != nil {
		t.Fatal(err)
	}
	t.Run("journal_identity_survives_alias", func(t *testing.T) {
		for _, suffix := range []string{".seed", ".pub.json"} {
			data, err := os.ReadFile(filepath.Join(dir, "wallet.v1"+suffix))
			if err != nil {
				t.Fatal(err)
			}
			if err = os.WriteFile(filepath.Join(dir, "alias"+suffix), data, 0600); err != nil {
				t.Fatal(err)
			}
		}
		old := paymentJournal{dir: dir, name: "wallet.v1", seedID: "pin"}
		entry := journalEntry{WalletAddress: &pi.Wallet, Key: "legacy-alias-test", Tool: "srn_send", SeedID: "pin", State: "done", Result: "saved result"}
		if err := old.save(&entry); err != nil {
			t.Fatal(err)
		}
		b := srnBackend{name: "alias", params: params, seedID: "pin"}
		alias := b.paymentJournal()
		other := b
		other.name = "wallet.v1"
		original := other.paymentJournal()
		if alias.path(entry.Key) != original.path(entry.Key) || old.path(entry.Key) == original.path(entry.Key) {
			t.Fatal("journal keyed by label")
		}
		server := mcpServer{journal: alias}
		for _, journal := range []*paymentJournal{alias, original} {
			server.journal = journal
			got, err := server.journalCall(context.Background(), entry.Key, entry.Tool, entry.Fingerprint, nil)
			if err != nil || got != entry.Result {
				t.Fatal("alias repeated an existing payment", got, err)
			}
		}
		if got, err := original.read(original.path(entry.Key)); err != nil || got == nil {
			t.Fatal("missing scoped journal", err)
		}
	})
	t.Run("unsigned_legacy_record_ownership", func(t *testing.T) {
		if _, err := agent.Keygen("reassigned"); err != nil {
			t.Fatal(err)
		}
		b := srnBackend{name: "wallet.v1", params: params, seedID: "pin"}
		server := mcpServer{journal: b.paymentJournal()}
		for _, label := range []string{"missing", "reassigned", walletScope("fixture-chain", chain.Address{91}), server.journal.name} {
			legacy := paymentJournal{dir: dir, name: label}
			for _, known := range []bool{true, false} {
				e := &journalEntry{Key: fmt.Sprintf("owner-%s-%t", label, known), Tool: "srn_send", SeedID: "pin", State: "done", Result: "prior receipt"}
				if known {
					e.WalletAddress = &pi.Wallet
				}
				if err := legacy.save(e); err != nil {
					t.Fatal(err)
				}
				got, err := server.journalCall(context.Background(), e.Key, e.Tool, e.Fingerprint, nil)
				if known {
					if err != nil || got != e.Result {
						t.Fatal(label, got, err)
					}
				} else if err == nil || err.Error() != "ambiguous legacy record: resolve manually" {
					t.Fatal(label, got, err)
				}
				// Other subtests run startup recovery over this directory.
				if err := os.Remove(legacy.path(e.Key)); err != nil {
					t.Fatal(err)
				}
			}
		}
	})
	t.Run("journal_recovers_key_after_original_label_is_gone", func(t *testing.T) {
		b := srnBackend{name: "wallet.v1", params: params, seedID: "pin"}
		j := b.paymentJournal()
		old := paymentJournal{dir: dir, name: "retired.label"}
		foreign := paymentJournal{dir: dir, name: "foreign.label"}
		key := "rename-retry"
		for _, item := range []struct {
			j    *paymentJournal
			from chain.Address
		}{{&old, pi.Wallet}, {&foreign, chain.Address{91}}} {
			tx := &chain.Tx{Type: chain.TxTransfer, From: item.from, ChainID: "fixture-chain", Sig: []byte{1}}
			e := &journalEntry{Key: key, Tool: "srn_send", SeedID: "pin"}
			e.addSigned(tx, false)
			if err := item.j.save(e); err != nil {
				t.Fatal(err)
			}
		}
		j.status = func(context.Context, chain.Hash) (bool, error) { return true, nil }
		if err := j.recoverPending(context.Background()); err != nil {
			t.Fatal(err)
		}
		e, err := j.read(j.path(key))
		if err != nil || e == nil || e.State != "done" || e.LegacyFile != filepath.Base(old.path(key)) {
			t.Fatal("renamed record not recovered at startup", err)
		}
		for _, tx := range e.Signed {
			if tx.From != pi.Wallet {
				t.Fatal("imported the other wallet's transaction")
			}
		}
		if err := os.Remove(j.path(key)); err != nil {
			t.Fatal(err)
		}
		server := mcpServer{journal: j}
		got, err := server.journalCall(context.Background(), key, e.Tool, e.Fingerprint, nil)
		if err != nil || got != e.Result {
			t.Fatal("retry did not return the saved transaction", got, err)
		}
		// A crash between saving the receipt and updating the legacy journal
		// leaves the only address and witness in the linked nonce receipt.
		pending := &journalEntry{Key: "rename-before-journal-write", Tool: "srn_send", SeedID: "pin", State: "reserved"}
		if err := old.save(pending); err != nil {
			t.Fatal(err)
		}
		tx := &chain.Tx{Type: chain.TxTransfer, From: pi.Wallet, ChainID: "fixture-chain", Sig: []byte{2}}
		r := &walletReceipt{TxID: tx.ID(), Signed: tx, JournalKey: filepath.Base(old.path(pending.Key))}
		path, err := j.receipt()
		if err != nil {
			t.Fatal(err)
		}
		if err := r.save(path, unacknowledged); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.Remove(path) })
		got, err = server.journalCall(context.Background(), pending.Key, pending.Tool, pending.Fingerprint, nil)
		if err != nil || !strings.Contains(got, tx.ID().String()) {
			t.Fatal("linked receipt did not recover renamed reservation", got, err)
		}
	})
	o := agent.Opening{Chain: "fixture-chain", Payer: pi.Wallet, TxID: chain.Hash{1}, Channel: chain.Hash{2}, Expiry: 42}
	data, _ = json.Marshal(o)
	if err := os.WriteFile(filepath.Join(dir, "wallet.v1.opening."+o.TxID.String()+".json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	root, err := ident.NewRoot(pqc.SigHybFast, bytes.Repeat([]byte{42}, 32))
	if err != nil {
		t.Fatal(err)
	}
	peer, err := ident.NewSession(root, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	card := ident.AgentCard{Cert: peer.Cert.Encode(), Role: "chain", Endpoint: ln.Addr().String(), Expiry: uint64(time.Now().Add(time.Hour).Unix())}
	card.IDNonce = ident.SolveIDNonce(peer.ID(), ident.IDPoWBits)
	if err := card.SignWith(peer); err != nil {
		t.Fatal(err)
	}
	var confirmedNonce atomic.Uint64
	var submissions, transfers, accountReads atomic.Int32
	discovery := make(chan struct{}, 1)
	finishDiscovery := make(chan struct{})
	defer close(finishDiscovery)
	received := make(chan chain.Hash, 1)
	release := make(chan struct{})
	defer close(release)
	var expectedRetry atomic.Pointer[chain.Tx]
	var transferID atomic.Pointer[chain.Hash]
	var openingID atomic.Pointer[chain.Hash]
	confirming := make(chan chain.Hash, 1)
	confirm := make(chan struct{})
	go netx.Serve(ln, peer, nil, func(c *transport.Conn) {
		netx.ServeRPC(c, func(_ *ident.SessionCert, op string, body json.RawMessage) (any, error) {
			switch op {
			case "dht.ping":
				return card, nil
			case "dht.find_value", "chain.name":
				discovery <- struct{}{}
				<-finishDiscovery
				return nil, errors.New("discovery stopped")
			case "chain.tx_status":
				id, err := netx.Decode[chain.Hash](body)
				if err != nil {
					return nil, err
				}
				sent := transferID.Load()
				if opening := openingID.Load(); opening != nil && *opening == id {
					select {
					case confirming <- id:
					default:
					}
					<-confirm
					return node.TxStatus{Included: true, Height: 42, Confs: 3}, nil
				}
				return node.TxStatus{Included: id == o.TxID || sent != nil && *sent == id, Height: 10, Confs: 33}, nil
			case "chain.channel":
				return chain.Channel{Cid: o.Channel, Payer: o.Payer, Expiry: o.Expiry, Opened: 10}, nil
			case "chain.best_tip":
				q, err := netx.Decode[node.BestTipQuery](body)
				return node.BestTipReply{Challenge: q.Challenge, Header: chain.Header{ChainID: "fixture-chain"}}, err
			case "chain.account":
				accountReads.Add(1)
				return node.AccountView{Address: pi.Wallet, Account: chain.Account{Balance: chain.Coin, Nonce: confirmedNonce.Load()}, Height: 42, BaseFee: 1}, nil
			case "chain.submit":
				tx, err := netx.Decode[chain.Tx](body)
				if err == nil && tx.Type == chain.TxChannelOpen && tx.From == pi.Wallet && pqc.Verify(tx.Suite, tx.Pub, tx.SigningBytes(), tx.Sig) == nil {
					id := tx.ID()
					openingID.Store(&id)
					confirmedNonce.Add(1)
					return map[string]any{"txid": id}, nil
				}
				if err == nil && tx.Type == chain.TxTransfer && tx.To != nil && *tx.To == pi.Wallet && tx.Amount == 1 && tx.From == pi.Wallet && pqc.Verify(tx.Suite, tx.Pub, tx.SigningBytes(), tx.Sig) == nil {
					id := tx.ID()
					prior := expectedRetry.Load()
					if prior != nil && (prior.ID() != id || !bytes.Equal(prior.Sig, tx.Sig)) {
						return nil, errors.New("changed signature on recovery")
					}
					if transfers.Add(1) == 1 && prior == nil {
						transferID.Store(&id)
						received <- id
						<-release
					}
					return map[string]any{"txid": id}, nil
				}
				if err != nil || tx.Type != chain.TxChannelRefund || tx.Cid == nil || *tx.Cid != o.Channel || tx.From != pi.Wallet || pqc.Verify(tx.Suite, tx.Pub, tx.SigningBytes(), tx.Sig) != nil {
					return nil, errors.New("incorrect refund")
				}
				submissions.Add(1)
				confirmedNonce.Add(1)
				return map[string]any{"txid": tx.ID()}, nil
			default:
				return nil, errors.New("unexpected call")
			}
		})
	})
	opts := []string{"-keys", dir, "-params", params, "-name", "wallet.v1", "-max-spend", "0", "-seed", ln.Addr().String(), "-seed-id", peer.ID().String()}
	var out bytes.Buffer
	if err := walletCommand("refund", append(opts, "-refund-max-fee", "120000", "-open-txid", o.TxID.String()), nil, &out); err != nil || !strings.Contains(out.String(), "Submitted refund txid=") {
		t.Fatal("CLI refund", err, out.String())
	}
	var notices bytes.Buffer
	backend := &srnBackend{name: "wallet.v1", params: params, seed: ln.Addr().String(), seedID: peer.ID().String()}
	if err := reportOpenings(context.Background(), backend, &notices, true); err != nil || !strings.Contains(notices.String(), "refundable") {
		t.Fatal("startup recovery report", err)
	}
	out.Reset()
	line := callLine("srn_refund", `{"open_txid":"`+o.TxID.String()+`"}`)
	run := func(r io.Reader, w io.Writer) error { return mcpCmd(opts, r, w) }
	replies := exchangeServer(t, run, line)
	if replies[0].Result.IsError || !strings.Contains(replies[0].Result.Content[0].Text, "Submitted refund txid=") || submissions.Load() != 2 {
		t.Fatal(replies)
	}
	list := exchangeServer(t, run, callLine("srn_openings", "{}"))[0]
	if list.Result.IsError || !strings.Contains(list.Result.Content[0].Text, "refundable") {
		t.Fatal(list)
	}
	if err := walletCommand("refund", append(opts, "-list"), nil, &out); err != nil || !strings.Contains(out.String(), "refundable") {
		t.Fatal(err, out.String())
	}
	low := exchangeServer(t, run, callLine("srn_refund", `{"open_txid":"`+o.TxID.String()+`","refund_max_fee":1}`))[0]
	if !low.Result.IsError || !strings.Contains(low.Result.Content[0].Text, "fee") || submissions.Load() != 2 {
		t.Fatal(low)
	}
	for _, target := range []string{peer.ID().String(), "example.site"} {
		t.Run("refund_during_ask_and_disconnect/"+target, func(t *testing.T) {
			j := backend.paymentJournal()
			s := &mcpServer{backend: backend, journal: j, remaining: chain.Coin, allowAsk: true}
			in, writer := io.Pipe()
			defer writer.Close()
			done := make(chan error, 1)
			go func() { done <- s.serve(in, io.Discard) }()
			fmt.Fprintln(writer, callLine("srn_ask", fmt.Sprintf(`{"idempotency_key":"discovery","target":"%s","question":"q"}`, target)))
			select {
			case <-discovery:
			case <-time.After(3 * time.Second):
				t.Fatal("ask never reached peer discovery")
			}
			before := accountReads.Load()
			other := &mcpServer{backend: backend, journal: j}
			reply := exchange(t, other, line)[0]
			if d := reply.Result.StructuredContent; d == nil || d.Code != "busy" {
				t.Fatal("MCP refund bypassed active ask", reply)
			}
			if err := walletCommand("refund", append(opts, "-open-txid", o.TxID.String()), nil, io.Discard); !errors.Is(err, errBusy) {
				t.Fatal("CLI refund bypassed active ask", err)
			}
			if accountReads.Load() != before {
				t.Fatal("overlapping refund read a nonce")
			}
			writer.Close()
			select {
			case err := <-done:
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(time.Second):
				t.Fatal("disconnect did not stop the outstanding discovery RPC")
			}
			if err := walletCommand("refund", append(opts, "-open-txid", o.TxID.String()), nil, io.Discard); err != nil {
				t.Fatal("wallet remained locked after EOF", err)
			}
		})
	}
	t.Run("initialize_with_stalled_recovery", func(t *testing.T) {
		// Both an interrupted journal key and a recorded opening exist. A
		// completely silent seed must not delay initialization or shutdown.
		ln, err := net.ListenTCP("tcp", &net.TCPAddr{IP: net.ParseIP("127.0.0.1")})
		if err != nil {
			t.Fatal(err)
		}
		defer ln.Close()
		j := paymentJournal{dir: dir, name: backend.name, seedID: backend.seedID}
		if err := j.save(&journalEntry{Key: "old", Tool: "srn_ask", SeedID: j.seedID, State: "signed", Transactions: []recoveryTx{{TxID: o.TxID}}}); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			os.Remove(j.path("old"))
			os.Remove(backend.paymentJournal().path("old"))
		})
		in, writer := io.Pipe()
		reader, out := io.Pipe()
		defer writer.Close()
		defer reader.Close()
		done := make(chan error, 1)
		go func() {
			err := mcpCmd(append(opts, "-seed", ln.Addr().String()), in, out)
			out.CloseWithError(err)
			done <- err
		}()
		ln.SetDeadline(time.Now().Add(3 * time.Second))
		socket, err := ln.Accept()
		if err != nil {
			t.Fatal("opening notice never contacted seed", err)
		}
		defer socket.Close()
		reply := make(chan rpcReply, 1)
		go func() {
			fmt.Fprintln(writer, initialize)
			var r rpcReply
			json.NewDecoder(reader).Decode(&r)
			reply <- r
		}()
		select {
		case r := <-reply:
			if r.Result.ProtocolVersion == "" {
				t.Fatal(r)
			}
		case <-time.After(time.Second):
			t.Fatal("initialize blocked on recovery")
		}
		writer.Close()
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(time.Second):
			t.Fatal("shutdown blocked on recovery")
		}
	})
	t.Run("crash_after_signed_transfer", func(t *testing.T) {
		// A second label for the same key sorts first in the browser wallet picker.
		for _, ext := range []string{".pub.json", ".seed"} {
			raw, err := os.ReadFile(filepath.Join(dir, "wallet.v1"+ext))
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "alias"+ext), raw, 0600); err != nil {
				t.Fatal(err)
			}
		}
		opts := append(append([]string{}, opts...), "-max-spend", "1", "-allow-send")
		line := callLine("srn_send", fmt.Sprintf(`{"to":"%s","amount_coins":1e-8,"idempotency_key":"os-crash"}`, pi.Wallet))
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		start := func() (*exec.Cmd, io.WriteCloser, *json.Decoder) {
			cmd := exec.CommandContext(ctx, os.Args[0], append([]string{"-test.run=^TestMCPProcessHelper$", "--"}, opts...)...)
			cmd.Env = append(os.Environ(), "SRN_MCP_TEST_CHILD=1")
			in, err := cmd.StdinPipe()
			if err != nil {
				t.Fatal(err)
			}
			out, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				in.Close()
				if cmd.ProcessState == nil {
					cmd.Process.Kill()
					cmd.Wait()
				}
			})
			return cmd, in, json.NewDecoder(out)
		}
		first, in, _ := start()
		fmt.Fprintln(in, line)
		var id chain.Hash
		select {
		case id = <-received:
		case <-ctx.Done():
			t.Fatal("signed transfer never reached the chain fixture")
		}
		browser := browserWallet{directory: dir, network: "fixture-chain", token: strings.Repeat("b", 64), limit: chain.Coin,
			connect: func(ctx context.Context) (*netx.Client, error) {
				pin := peer.ID()
				c, err := netx.DialContext(ctx, ln.Addr().String(), peer, &pin, nil, time.Second*3)
				return &netx.Client{C: c, Timeout: time.Second * 3}, err
			}}
		browserSend := func(want string) {
			t.Helper()
			f := browserChainFixture{account: node.AccountView{Address: pi.Wallet, Account: chain.Account{Balance: chain.Coin, Nonce: confirmedNonce.Load()}, BaseFee: 1}, network: "fixture-chain"}
			req, _ := json.Marshal(map[string]string{"from": pi.Wallet.String(), "to": pi.Wallet.String(), "atoms": "2"})
			code, body := browser.handle(ctx, "quote", req, &f)
			var q browserQuote
			if code != 200 || json.Unmarshal(body, &q) != nil {
				t.Fatalf("quote failed: %s", body)
			}
			req, _ = json.Marshal(map[string]string{"id": q.ID, "confirm": hex.EncodeToString(walletConfirmation(browser.token, q.ID))})
			code, body = browser.handle(ctx, "send", req, &f)
			if code != 409 || !strings.Contains(string(body), want) {
				t.Fatalf("expected %s, got %d %s", want, code, body)
			}
		}
		reads := accountReads.Load()
		browserSend("holds the nonce")
		if accountReads.Load() != reads {
			t.Fatal("browser read account while MCP held the lock")
		}
		if err := first.Process.Kill(); err != nil {
			t.Fatal(err)
		}
		first.Wait()
		in.Close()
		browserSend("pending transaction")
		confirmedNonce.Add(1) // the fixture mines the interrupted transfer
		j := backend.paymentJournal()
		e, err := j.read(j.path("os-crash"))
		if err != nil || e == nil || e.State != "signed" || len(e.Transactions) != 1 || e.Transactions[0].TxID != id {
			t.Fatal("missing signed transfer after kill", e, err)
		}
		if err := j.save(&journalEntry{Key: "rejected", Tool: "srn_send", SeedID: j.seedID, State: "signed", Transactions: []recoveryTx{{TxID: chain.Hash{99}, Rejected: true}}}); err != nil {
			t.Fatal(err)
		}
		again, in, result := start()
		e = waitForJournalDone(t, j, "os-crash")
		if e.Failure != nil || !strings.Contains(e.Result, "Confirmed transfer txid="+id.String()) {
			t.Fatal("unexpected recovered transfer", e)
		}
		if rejected := waitForJournalDone(t, j, "rejected"); rejected.Failure == nil || rejected.Failure.Code != "payment_rejected" {
			t.Fatal("rejected attempt lost", rejected)
		}
		fmt.Fprintln(in, line)
		var r rpcReply
		if err := result.Decode(&r); err != nil || r.Result.IsError || len(r.Result.Content) != 1 || !strings.Contains(r.Result.Content[0].Text, "Confirmed transfer txid="+id.String()) || transfers.Load() != 1 {
			t.Fatal("retry after process death", r, err, transfers.Load())
		}
		in.Close()
		if err := again.Wait(); err != nil {
			t.Fatal(err)
		}
		// In the reverse order, leave a browser transfer in the fixture mempool.
		f := browserChainFixture{account: node.AccountView{Address: pi.Wallet, Account: chain.Account{Balance: chain.Coin, Nonce: confirmedNonce.Load()}, BaseFee: 1}, network: "fixture-chain"}
		req, _ := json.Marshal(map[string]string{"from": pi.Wallet.String(), "to": pi.Wallet.String(), "atoms": "1"})
		code, body := browser.handle(ctx, "quote", req, &f)
		var quote browserQuote
		if code != 200 || json.Unmarshal(body, &quote) != nil {
			t.Fatalf("browser quote: %d %s", code, body)
		}
		req, _ = json.Marshal(map[string]string{"id": quote.ID, "confirm": hex.EncodeToString(walletConfirmation(browser.token, quote.ID))})
		code, body = browser.handle(ctx, "send", req, &f)
		var receipt walletReceipt
		if code != 200 || json.Unmarshal(body, &receipt) != nil || receipt.Status != accepted {
			t.Fatalf("browser submit: %d %s", code, body)
		}
		resp := exchangeServer(t, func(r io.Reader, w io.Writer) error { return mcpCmd(opts, r, w) },
			strings.Replace(line, "os-crash", "after-browser", 1))[0]
		if d := resp.Result.StructuredContent; d == nil || d.Code != "pending_nonce" || transfers.Load() != 2 {
			t.Fatal("MCP signed over pending browser transaction", resp)
		}
		confirmedNonce.Add(1)

	})

	t.Run("refund_retries_saved_witness", func(t *testing.T) {
		keys, err := agent.DeriveKeys(backend.name)
		if err != nil {
			t.Fatal(err)
		}
		w := node.NewWallet(keys.Wallet, nil, "fixture-chain")
		tx := &chain.Tx{Type: chain.TxChannelRefund, Cid: &o.Channel}
		w.FeeCap = 120000
		w.Prepare(tx, node.AccountView{Account: chain.Account{Nonce: confirmedNonce.Load()}, BaseFee: 1})
		if err := tx.SignWith(keys.Wallet); err != nil {
			t.Fatal(err)
		}
		r := walletReceipt{Signed: tx, RefundOpening: &o.TxID, TxID: tx.ID(), Nonce: tx.Nonce}
		path := receiptPath(dir, "mcp", w.Chain, w.Addr)
		if err := r.save(path, unacknowledged); err != nil {
			t.Fatal(err)
		}
		before := submissions.Load()
		if err := walletCommand("refund", append(opts, "-open-txid", o.TxID.String(), "-refund-max-fee", "1"), nil, io.Discard); err == nil {
			t.Fatal("exceeded newly supplied fee limit")
		}
		if err := walletCommand("refund", append(opts, "-open-txid", o.TxID.String(), "-refund-max-fee", "120000"), nil, io.Discard); err != nil {
			t.Fatal(err)
		}
		saved, err := readReceipt(path)
		if err != nil || saved == nil || saved.Status != accepted || !bytes.Equal(saved.Signed.Sig, tx.Sig) || submissions.Load() != before+1 {
			t.Fatal("saved refund not recovered", err)
		}
	})
	t.Run("saved_witness_before_first_submit", func(t *testing.T) {
		keys, err := agent.DeriveKeys(backend.name)
		if err != nil {
			t.Fatal(err)
		}
		wallet := node.NewWallet(keys.Wallet, nil, "fixture-chain")
		signed := &chain.Tx{Type: chain.TxTransfer, To: &pi.Wallet, Amount: 1}
		wallet.Prepare(signed, node.AccountView{Account: chain.Account{Nonce: confirmedNonce.Load()}, BaseFee: 1})
		if err := signed.SignWith(keys.Wallet); err != nil {
			t.Fatal(err)
		}
		j := backend.paymentJournal()
		e := &journalEntry{Key: "before-wire", State: "signed", Tool: "srn_send", SeedID: backend.seedID}
		e.addSigned(signed, false)
		r := walletReceipt{Signed: signed, TxID: signed.ID(), Nonce: signed.Nonce, JournalKey: filepath.Base(j.path(e.Key))}
		path, _ := j.receipt()
		if err := r.save(path, unacknowledged); err != nil {
			t.Fatal(err)
		}
		if err := j.save(e); err != nil {
			t.Fatal(err)
		}
		before := transfers.Load()
		expectedRetry.Store(signed)
		defer expectedRetry.Store(nil)
		s := &mcpServer{journal: backend.paymentJournal()}
		for range 2 {
			msg, err := s.journalCall(context.Background(), e.Key, e.Tool, e.Fingerprint, nil)
			if err != nil || !strings.Contains(msg, signed.ID().String()) {
				t.Fatal("failed retry", msg, err)
			}
		}
		if transfers.Load() != before+1 {
			t.Fatal("wrong number of submissions")
		}
		confirmedNonce.Add(1)
	})

	t.Run("EOF_during_opening_confirmation", func(t *testing.T) {
		j := backend.paymentJournal()
		s := &mcpServer{journal: j, backend: openingWallet{backend}, remaining: chain.Coin, allowAsk: true}
		in, writer := io.Pipe()
		defer writer.Close()
		done := make(chan error, 1)
		go func() { done <- s.serve(in, io.Discard) }()
		fmt.Fprintln(writer, callLine("srn_ask", fmt.Sprintf(`{"target":"%s","question":"q","idempotency_key":"opening"}`, peer.ID())))
		var id chain.Hash
		select {
		case id = <-confirming:
		case <-time.After(3 * time.Second):
			close(confirm)
			t.Fatal("opening never reached confirmation")
		}
		writer.Close()
		select {
		case err := <-done:
			close(confirm)
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(2 * time.Second):
			close(confirm)
			<-done
			t.Fatal("wallet remained blocked waiting for confirmation after EOF")
		}
		if err := walletCommand("refund", append(opts, "-open-txid", o.TxID.String()), nil, io.Discard); err != nil {
			t.Fatal("refund could not acquire wallet after EOF", err)
		}
		restart, stop := io.Pipe()
		go func() { done <- run(restart, io.Discard) }()
		defer func() {
			stop.Close()
			if err := <-done; err != nil {
				t.Error(err)
			}
		}()
		e := waitForJournalDone(t, j, "opening")
		if e.Failure == nil || e.Failure.Code != "answer_unavailable" || len(e.Transactions) != 1 || e.Transactions[0].TxID != id || e.Transactions[0].Included == nil || !*e.Transactions[0].Included {
			t.Fatal("interrupted opening outcome lost", e)
		}
	})
}

// Start the same stdio entry point in an OS process so abrupt termination
// genuinely drops the wallet lock and bypasses every deferred journal write.
func TestMCPProcessHelper(t *testing.T) {
	if os.Getenv("SRN_MCP_TEST_CHILD") != "1" {
		return
	}
	agent.RootSuite, agent.WalletSuite = pqc.SigHybFast, pqc.SigHybFast
	for i, arg := range os.Args {
		if arg == "--" {
			if mcpCmd(os.Args[i+1:], os.Stdin, os.Stdout) != nil {
				os.Exit(2)
			}
			os.Exit(0)
		}
	}
	os.Exit(2)
}
