package agent

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"srn/internal/chain"
	"srn/internal/evlog"
	"srn/internal/ident"
	"srn/internal/pay"
	"srn/internal/pqc"
)

// WriteAuditFixture creates a complete offline exchange for the external
// verifier test. The paid events go through the production admission and drain.
func WriteAuditFixture(t *testing.T, dir string) {
	t.Helper()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	op, err := ident.NewRoot(pqc.SigHybFast, bytes.Repeat([]byte{99}, 32))
	check(err)
	type participant struct {
		session *ident.Session
		wallet  *a7Wallet
		card    *ident.AgentCard
		log     *evlog.Log
	}
	newParticipant := func(name, role string, index byte) participant {
		s, w := a7Session(t, index), a7NewWallet(t, index+10)
		card := &ident.AgentCard{Role: role, Cert: s.Cert.Encode(), Expiry: s.Cert.NotAfter, PayAddress: w.addr.String()}
		if role == "agent" {
			card.Capabilities = []ident.Capability{QACapability()}
			card.Binding, err = ident.NewOperatorBinding(op, s.ID(), "fixture", "", time.Hour)
			check(err)
			card.Attestation = ident.NewModelAttestation(op, s.ID(), name, "fixture", "", "")
			check(card.Attestation.SignBy(op))
		}
		check(card.SignWith(s))
		log := evlog.New(filepath.Join(dir, name+".log"), name, s)
		t.Cleanup(func() { log.Close() })
		check(log.Append("node_start", map[string]any{"role": role, "wallet": w.addr, "card": card}))
		check(log.Append("wire", map[string]any{"srn_magic": true}))
		return participant{s, w, card, log}
	}
	a, b, r := newParticipant("client", "agent", 1), newParticipant("server", "agent", 2), newParticipant("relay", "relay", 3)
	newParticipant("chain", "chain", 4)
	check(a.log.Append("discovered", map[string]any{"service_card": b.card, "relay_card": r.card}))
	check(b.log.Append("card_published", map[string]int{"stored_at": 1}))
	c, err := chain.New(a7Params(map[string]uint64{a.wallet.addr.String(): 100 * chain.Coin, b.wallet.addr.String(): chain.Coin, r.wallet.addr.String(): chain.Coin}))
	check(err)
	type channel struct {
		label string
		to    participant
		cid   chain.Hash
		token pay.Token
	}
	open := func(label string, to participant, units uint64) channel {
		cid := chain.ChannelID(a.wallet.addr, a.wallet.nonce)
		payer := pay.NewPayer(cid, ChannelUnit, chain.Coin, 100, []byte(label), a.wallet.s)
		anchor := payer.Anchor()
		tx := &chain.Tx{Type: chain.TxChannelOpen, Payee: &to.wallet.addr, Deposit: chain.Coin, Unit: ChannelUnit, Anchor: &anchor, ChainN: payer.N(), Expiry: 100}
		a.wallet.submit(t, c, tx)
		token, err := payer.Pay(units)
		check(err)
		check(a.log.Append("channel_open_submitted", map[string]any{"label": label, "cid": cid, "txid": tx.ID()}))
		return channel{label: label, to: to, cid: cid, token: token}
	}
	service, relay := open("service", b, PricePerCall), open("relay", r, 10)
	for range Confirmations {
		a7Mine(t, c)
	}
	for _, ch := range []channel{service, relay} {
		check(a.log.Append("channel_open_confirmed", map[string]any{"label": ch.label, "cid": ch.cid, "height": 1, "confirmations": Confirmations}))
		claim := &chain.Tx{Type: chain.TxChannelClaim, Cid: &ch.cid, Depth: ch.token.Depth, Preimage: &ch.token.Preimage}
		ch.to.wallet.submit(t, c, claim)
		check(ch.to.log.Append("claim_confirmed", map[string]any{"txid": claim.ID(), "cid": ch.cid}))
	}
	a7Mine(t, c)
	check(DumpChain(c, filepath.Join(dir, "chain.json")))
	check(a.log.Append("relay_handshake", map[string]string{"relay": r.session.ID().String(), "circuit": "fixture"}))
	check(a.log.Append("e2e_handshake", map[string]string{"sid": "ab", "peer": b.session.ID().String(), "via_relay": r.session.ID().String()}))
	check(b.log.Append("e2e_handshake", map[string]string{"sid": "ab", "rb_sid": "rb", "peer": a.session.ID().String(), "via_relay": r.session.ID().String()}))
	check(r.log.Append("circuit_open", map[string]string{"circuit": "fixture", "rb_sid": "rb", "payer_session": a.session.ID().String(), "target": b.session.ID().String()}))
	check(a.log.Append("relay_payment", map[string]any{"token": relay.token}))
	check(r.log.Append("relay_payment_accepted", map[string]uint64{"token_units": relay.token.Units()}))
	check(r.log.Append("circuit_closed", map[string]int{"bytes_up": 1024, "bytes_down": 1024}))

	// The JSON number is valid and its exact spelling is signed. The server's
	// two signatures put its envelope over budget; the client's copy fits.
	req := CallReq{ReqID: "q1", Capability: "qa.answer", Params: json.RawMessage(`{"question":"ok"}`), Token: service.token}
	result := json.RawMessage(`{"answer":"ok","confidence":0.9` + strings.Repeat("0", 1016<<10) + "}")
	sig, err := b.session.Sign("svc-response", RespTBS(ReqHash(&req), result, service.token.Units()))
	check(err)
	rc := Receipt{SID: "ab", BytesFromPay: 512, BytesToPay: 256}
	rc.Sig, err = b.session.Sign("delivery-receipt", rc.tbs())
	check(err)
	newWriter := func() *Node {
		return &Node{queue: newAuditQueue(), auditDone: make(chan struct{}), auditStop: make(chan string, 1)}
	}
	client, server := newWriter(), newWriter()
	client.observe("request_sent", map[string]any{"req_id": req.ReqID, "params": req.Params, "token": req.Token})
	client.observe("response_received", map[string]any{"req_id": req.ReqID, "result": result, "receipt": rc, "schema_valid": true, "receipt_sig_valid": true, "response_sig_valid": true})
	server.observe("request_served", map[string]any{"req_id": req.ReqID, "params": req.Params, "result": result, "token": req.Token, "receipt": rc, "signer_serial": b.session.Cert.Serial, "response_sig": sig, "model": "fixture"})
	client.auditStop <- "fixture"
	client.runAudit(a.log)
	server.auditStop <- "fixture"
	server.runAudit(b.log)
}
