package main

import (
	"bytes"
	"context"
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
	var submissions, transfers, accountReads atomic.Int32
	discovery := make(chan struct{}, 1)
	finishDiscovery := make(chan struct{})
	defer close(finishDiscovery)
	received := make(chan chain.Hash, 1)
	release := make(chan struct{})
	defer close(release)
	var transferID atomic.Pointer[chain.Hash]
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
				return node.TxStatus{Included: id == o.TxID || sent != nil && *sent == id, Height: 10, Confs: 33}, nil
			case "chain.channel":
				return chain.Channel{Cid: o.Channel, Payer: o.Payer, Expiry: o.Expiry, Opened: 10}, nil
			case "chain.account":
				accountReads.Add(1)
				return node.AccountView{Account: chain.Account{Balance: chain.Coin}, Height: 42, BaseFee: 1}, nil
			case "chain.submit":
				tx, err := netx.Decode[chain.Tx](body)
				if err == nil && tx.Type == chain.TxTransfer && tx.To != nil && *tx.To == pi.Wallet && tx.Amount == 1 && tx.From == pi.Wallet && pqc.Verify(tx.Suite, tx.Pub, tx.SigningBytes(), tx.Sig) == nil {
					id := tx.ID()
					if transfers.Add(1) == 1 {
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
			j := &paymentJournal{dir: dir, name: backend.name, seedID: backend.seedID, status: backend.included}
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
		if err := first.Process.Kill(); err != nil {
			t.Fatal(err)
		}
		first.Wait()
		in.Close()
		again, in, result := start()
		fmt.Fprintln(in, line)
		var r rpcReply
		if err := result.Decode(&r); err != nil || r.Result.IsError || len(r.Result.Content) != 1 || !strings.Contains(r.Result.Content[0].Text, "Confirmed transfer txid="+id.String()) || transfers.Load() != 1 {
			t.Fatal("retry after process death", r, err, transfers.Load())
		}
		in.Close()
		if err := again.Wait(); err != nil {
			t.Fatal(err)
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
