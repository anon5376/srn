package gateway

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/textproto"
	"strings"
	"sync"
	"testing"
	"time"

	"srn/internal/chain"
	"srn/internal/node"
	"srn/internal/pqc"
	"srn/internal/walletsign"
)

func TestSubmit(t *testing.T) {
	signer, err := pqc.NewSigner(pqc.SigHybFast, bytes.Repeat([]byte{42}, 32))
	if err != nil {
		t.Fatal(err)
	}
	to := chain.Address{9}
	w := node.NewWallet(signer, nil, "test")
	tx := chain.Tx{Type: chain.TxTransfer, To: &to, Amount: 123}
	w.Prepare(&tx, node.AccountView{BaseFee: 1})
	if err := tx.SignWith(signer); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(tx)
	submits, otherRPC := 0, 0
	s := newServer(&SRN{rpcHook: func(op string, req, resp any) error {
		if op == "chain.account" {
			otherRPC++
			resp.(*node.AccountView).Pub = signer.Public()
			return nil
		}
		if op != "chain.submit" || req.(*chain.Tx).ID() != tx.ID() {
			t.Fatalf("unexpected forwarded transfer")
		}
		submits++
		ack, _ := json.Marshal(map[string]any{"txid": tx.ID()})
		return json.Unmarshal(ack, resp)
	}}, nil)
	request := func(method, path, ct, body string) string {
		return fmt.Sprintf("%s %s HTTP/1.1\r\nHost: gw\r\nContent-Type: %s\r\nContent-Length: %d\r\n\r\n%s", method, path, ct, len(body), body)
	}
	for _, test := range []struct {
		method, path, ct, body string
		code                   int
	}{
		{"POST", "/v1/submit", "application/json", string(raw), 200},
		{"POST", "/v1/submit", "application/json", "{", 400},
		{"POST", "/v1/submit", "application/json", string(raw) + " {}", 400},
		{"POST", "/v1/submit", "application/json", strings.Replace(string(raw), "transfer", "channel_open", 1), 400},
		{"POST", "/v1/submit", "application/json", strings.Replace(string(raw), `"amount":123`, `"amount":124`, 1), 400},
		{"POST", "/v1/submit", "application/json", strings.Repeat(" ", maxSubmit+1), 413},
		{"POST", "/v1/submit", "text/plain", string(raw), 415},
		{"GET", "/v1/submit", "", "", 405}, {"POST", "/v1/tip", "application/json", "{}", 405},
	} {
		r, m := do(t, s, request(test.method, test.path, test.ct, test.body))
		if r.StatusCode != test.code || test.code == 200 && m["txid"] != tx.ID().String() {
			t.Errorf("%s %s: %d %v, want %d", test.method, test.path, r.StatusCode, m, test.code)
		}
	}
	tx.Pub = nil
	if err := tx.SignWith(signer); err != nil {
		t.Fatal(err)
	}
	raw, _ = json.Marshal(tx)
	r, _ := do(t, s, request("POST", "/v1/submit", "application/json", string(raw)))
	if r.StatusCode != 400 || submits != 1 || otherRPC != 0 {
		t.Fatalf("missing key: %d, %d submits, %d account reads", r.StatusCode, submits, otherRPC)
	}
	body, _, err := walletsign.SignTransfer(w, &tx)
	if err != nil {
		t.Fatal(err)
	}
	r, _ = do(t, s, request("POST", "/v1/submit", "application/json", body))
	if r.StatusCode != 200 || submits != 2 || otherRPC != 0 {
		t.Fatalf("registered-key transfer: %d (%d submissions)", r.StatusCode, submits)
	}
	limited := newServer(newFake(), func(cfg *Config) { cfg.Burst = 1 })
	bad := request("POST", "/v1/submit", "application/json", "{}")
	do(t, limited, bad)
	if r, _ := do(t, limited, bad); r.StatusCode != 429 {
		t.Fatalf("rate limit: %d", r.StatusCode)
	}
}

func TestSubmitSuiteBudget(t *testing.T) {
	for _, suite := range []uint16{pqc.SigHyb1, pqc.SigHybFast, pqc.SigHybRoot, pqc.SigSession} {
		fits := suite == pqc.SigHyb1 || suite == pqc.SigHybFast
		if submitSuiteAllowed(suite) != fits {
			t.Fatalf("suite %x allowed=%v", suite, !fits)
		}
	}
}

func TestSubmitAdmission(t *testing.T) {
	s := newServer(newFake(), nil)
	h := textproto.MIMEHeader{"Content-Type": {"application/json"}}
	var wg sync.WaitGroup
	release := make(chan struct{})
	defer func() { close(release); wg.Wait() }()
	for i := 0; i < 2; i++ {
		entered := make(chan struct{})
		wg.Add(1)
		go func() { defer wg.Done(); s.submit(io.Discard, nil, h, waitingBody{entered, release}, 2) }()
		select {
		case <-entered:
		case <-time.After(time.Second):
			t.Fatal("body reader was not admitted")
		}
	}
	var reply bytes.Buffer
	s.submit(&reply, nil, h, strings.NewReader("{}"), 2)
	if !strings.HasPrefix(reply.String(), "HTTP/1.1 429") {
		t.Fatal("third in-flight submit admitted")
	}
	if r, _ := get(t, s, "/v1"); r.StatusCode != 200 {
		t.Fatal("read unavailable")
	}
}

type waitingBody struct {
	entered chan struct{}
	release chan struct{}
}

func (b waitingBody) Read(p []byte) (int, error) {
	close(b.entered)
	<-b.release
	return copy(p, "{}"), nil
}

func TestSubmitGlobalRate(t *testing.T) {
	s := newServer(newFake(), func(cfg *Config) { cfg.Burst = 100 })
	// Admission here is after the independent per-IP limiter.
	h := textproto.MIMEHeader{"Content-Type": {"application/json"}}
	for i := 0; i <= 12; i++ {
		var reply bytes.Buffer
		s.submit(&reply, nil, h, strings.NewReader("{}"), 2)
		want := "400"
		if i == 12 {
			want = "429"
		}
		if !strings.HasPrefix(reply.String(), "HTTP/1.1 "+want) {
			t.Fatalf("attempt %d: wanted %s", i+1, want)
		}
	}
}
