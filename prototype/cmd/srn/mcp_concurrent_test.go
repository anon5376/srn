package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"srn/internal/chain"
)

type waitingWallet struct {
	fakeSRN
	signed  bool
	entered chan struct{}
	release chan struct{}
}

func (w *waitingWallet) send(_ chain.Address, amount uint64, p *paymentLimit) (chain.Hash, error) {
	w.sends++
	tx := chain.Tx{Type: chain.TxTransfer, Amount: amount, MaxFee: 1000, Tip: 1000}
	if w.signed {
		if err := p.authorize(&tx); err != nil {
			return chain.Hash{}, err
		}
	}
	if w.sends == 1 {
		close(w.entered)
	} else {
		return chain.Hash{}, errors.New("fixture pre-sign failure")
	}
	if w.signed {
		if err := p.beforeSubmit(&tx); err != nil {
			return chain.Hash{}, err
		}
	}
	select {
	case <-p.ctx.Done():
		return chain.Hash{}, p.ctx.Err()
	case <-w.release:
		return tx.ID(), errors.New("lost acknowledgement")
	}
}
func TestBusyPingCancellationAndReplay(t *testing.T) {
	for _, signed := range []bool{false, true} {
		w := &waitingWallet{signed: signed, entered: make(chan struct{}), release: make(chan struct{})}
		s := mcpServer{backend: w, remaining: chain.Coin, allowSend: true}
		setupJournal(t, &s)
		in, writer := io.Pipe()
		reader, out := io.Pipe()
		done := make(chan error, 1)
		go func() { err := s.serve(in, out); out.Close(); done <- err }()
		replies := make(chan rpcReply, 10)
		go func() {
			scan := bufio.NewScanner(reader)
			for scan.Scan() {
				var r rpcReply
				if json.Unmarshal(scan.Bytes(), &r) == nil {
					replies <- r
				}
			}
		}()
		reply := func() rpcReply {
			t.Helper()
			select {
			case r := <-replies:
				return r
			case <-time.After(2 * time.Second):
				t.Fatal("timed out waiting for stdio")
				return rpcReply{}
			}
		}
		args := fmt.Sprintf(`{"to":"%s","amount_coins":1e-8,"idempotency_key":"transfer-1"}`, strings.Repeat("a", 64))
		send := func(id int, args string) {
			fmt.Fprintf(writer, "{\"jsonrpc\":\"2.0\",\"id\":%d,\"method\":\"tools/call\",\"params\":{\"name\":\"srn_send\",\"arguments\":%s}}\n", id, args)
		}
		send(1, args)
		select {
		case <-w.entered:
		case <-time.After(2 * time.Second):
			t.Fatal("payment did not start")
		}
		send(2, args)
		send(3, strings.Replace(args, "transfer-1", "different", 1))
		r := reply()
		if string(r.ID) != "3" || !r.Result.IsError || !strings.Contains(r.Result.Content[0].Text, "busy:") {
			t.Fatal("overlap was not refused", r)
		}
		fmt.Fprintln(writer, `{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":1}}`)
		fmt.Fprintln(writer, `{"jsonrpc":"2.0","id":4,"method":"ping"}`)
		if signed {
			r = reply()
			if string(r.ID) != "4" {
				t.Fatal("post-sign cancellation interrupted payment", r)
			}
			close(w.release)
		}
		var first, repeat string
		count := 2
		if !signed {
			count = 3
		}
		for i := 0; i < count; i++ {
			r = reply()
			switch string(r.ID) {
			case "1":
				first = r.Result.Content[0].Text
			case "2":
				repeat = r.Result.Content[0].Text
			case "4":
			default:
				t.Fatal(r)
			}
		}
		if first == "" || repeat == "" || (signed && (!strings.Contains(first, "txid=") || !strings.Contains(repeat, "txid="))) || (!signed && !strings.Contains(first, context.Canceled.Error())) {
			t.Fatal("unexpected original/replay", first, repeat)
		}
		send(5, strings.Replace(args, "1e-8", "0.00000001", 1))
		if r = reply(); r.Result.Content[0].Text != repeat {
			t.Fatal("late retry did not replay")
		}
		writer.Close()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if (signed && w.sends != 1) || (!signed && w.sends != 3) {
			t.Fatal("wallet submitted twice")
		}
	}
}

func TestMCPCompatibilityAndOptIn(t *testing.T) {
	s := mcpServer{backend: &fakeSRN{}, remaining: chain.Coin}
	badUTF := "{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"bad\xff\"}"
	r := exchange(t, &s, badUTF, `{"jsonrpc":"2.0","id":4,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`, `{"jsonrpc":"2.0","id":5,"method":"tools/list"}`)
	if r[0].Error == nil || r[0].Error.Code != -32700 || r[1].Result.ProtocolVersion == "" || len(r[2].Result.Tools) != 8 {
		t.Fatal(r)
	}
	args := fmt.Sprintf(`{"target":"%s","question":"ok","idempotency_key":"q1"}`, strings.Repeat("a", 64))
	r = exchange(t, &s, callLine("srn_ask", args))
	if !r[0].Result.IsError || !strings.Contains(r[0].Result.Content[0].Text, "-allow-ask") || s.remaining != chain.Coin {
		t.Fatal("default allowed a paid ask", r)
	}
	r = exchange(t, &s, `{"jsonrpc":"2.0","id":5,"method":"ping"}`)
	if r[0].Error == nil || r[0].Error.Code != -32600 {
		t.Fatal("reused request id accepted")
	}
	s.allowAsk = true

	first := exchange(t, &s, callLine("srn_ask", args))[0]
	left := s.remaining
	replay := exchange(t, &s, callLine("srn_ask", args))[0]
	if first.Result.IsError || first.Result.Content[0].Text != replay.Result.Content[0].Text || s.remaining != left {
		t.Fatal("paid ask failed to replay")
	}
	mismatch := exchange(t, &s, callLine("srn_ask", strings.Replace(args, "ok", "different", 1)))[0]
	if !mismatch.Result.IsError || s.remaining != left {
		t.Fatal("conflicting key was reused")
	}
}
