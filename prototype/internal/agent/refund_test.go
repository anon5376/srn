package agent

import (
	"bytes"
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

	"srn/internal/chain"
	"srn/internal/dht"
	"srn/internal/ident"
	"srn/internal/netx"
	"srn/internal/node"
	"srn/internal/pqc"
	"srn/internal/transport"
)

// This pinned-node stand-in never connects to a network. Every submission
// inspects the journal before giving the caller its first acknowledgement.
type openingChain struct {
	t            *testing.T
	n            *Node
	acct         node.AccountView
	txs          []chain.Tx
	included     map[chain.Hash]bool
	open         map[chain.Hash]chain.Channel
	pendingReads int
	conflict     bool
	loseAck      int
	failConfs    bool
}

func (f *openingChain) CallWithin(op string, req, out any, _ time.Duration) error {
	return f.Call(op, req, out)
}
func (f *openingChain) Call(op string, req, out any) error {
	var result any
	switch op {
	case "chain.account":
		if f.pendingReads > 0 {
			f.pendingReads--
			if f.pendingReads == 0 {
				f.acct.Nonce++
			}
		}
		result = f.acct
	case "chain.channel":
		result = f.open[req.(chain.Hash)]
	case "chain.tx_status":
		if f.failConfs {
			return errors.New("confirmation unavailable")
		}
		result = node.TxStatus{Included: f.included[req.(chain.Hash)], Height: 10, Confs: 3}
	case "chain.submit":
		tx := req.(*chain.Tx)
		f.txs = append(f.txs, *tx)
		id := tx.ID()
		if tx.Type == chain.TxChannelOpen {
			cid := chain.ChannelID(tx.From, tx.Nonce)
			raw, err := os.ReadFile(f.n.openingPath(id))
			var o Opening
			if err != nil || json.Unmarshal(raw, &o) != nil || o.Channel != cid || o.TxID != id || o.Expiry != tx.Expiry {
				f.t.Fatal("signed opening was not recorded before submission")
			}
			if f.conflict {
				f.conflict = false
				f.pendingReads = 2
				return &netx.RemoteError{Msg: "tx: bad nonce 0 (want 1)"}
			}
			f.open[cid] = chain.Channel{Cid: cid, Payer: tx.From, Opened: 10, Expiry: tx.Expiry}
		}
		f.acct.Nonce++
		f.acct.Pub = f.n.Wallet.Signer.Public()
		f.included[id] = true
		if len(f.txs) == f.loseAck {
			return errors.New("lost acknowledgement")
		}
		result = map[string]any{"txid": id}
	default:
		return fmt.Errorf("unexpected op %s", op)
	}
	raw, err := json.Marshal(result)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, out)
}
func newOpeningChain(t *testing.T) *openingChain {
	t.Helper()
	old := KeysDir
	KeysDir = t.TempDir()
	t.Cleanup(func() { KeysDir = old })
	if err := os.WriteFile(filepath.Join(KeysDir, "payer.seed"), bytes.Repeat([]byte{9}, 32), 0600); err != nil {
		t.Fatal(err)
	}
	w := a7NewWallet(t, 9)
	n := &Node{Cfg: Config{Name: "payer"}, Params: &chain.Params{ChainID: "offline"}, Keys: &Keys{Wallet: w.s}}
	f := &openingChain{t: t, n: n, included: map[chain.Hash]bool{}, open: map[chain.Hash]chain.Channel{}}
	f.acct.Balance = chain.Coin
	f.acct.Height = 10
	f.acct.BaseFee = 1
	n.Wallet = node.NewWallet(w.s, nil, "offline")
	n.Wallet.RPC = f
	n.Wallet.FeeCap = 50000
	return f
}

func TestPartialOpenAndExpiredRefund(t *testing.T) {
	f := newOpeningChain(t)
	f.loseAck = 2
	var service, relay Opening
	_, _, err := f.n.openPair(chain.Address{1}, chain.Address{2}, 50000, 1000, time.Time{}, &service, &relay)
	if err == nil || !strings.Contains(err.Error(), relay.TxID.String()) || len(f.txs) != 2 {
		t.Fatal("lost acknowledgement did not retain txid")
	}
	if _, err = f.n.Refund(service.TxID); err == nil || !strings.Contains(err.Error(), service.String()) || len(f.txs) != 2 {
		t.Fatal("early refund accepted or recovery coordinates missing")
	}
	f.acct.Height = service.Expiry
	id, err := f.n.Refund(service.TxID)
	if err != nil || len(f.txs) != 3 || id != f.txs[2].ID() || f.txs[2].Type != chain.TxChannelRefund || *f.txs[2].Cid != service.Channel {
		t.Fatal("wrong refund", err)
	}
	ch := f.open[service.Channel]
	ch.Closed = true
	f.open[service.Channel] = ch
	if _, err = f.n.Refund(service.TxID); err == nil || len(f.txs) != 3 {
		t.Fatal("closed channel submitted again")
	}
}
func TestUnconfirmedOpeningRetainsRecovery(t *testing.T) {
	f := newOpeningChain(t)
	f.failConfs = true
	var o Opening
	_, err := f.n.openChannel(chain.Address{1}, 50000, 1000, "service", time.Time{}, &o)
	if err == nil || !strings.Contains(err.Error(), o.String()) {
		t.Fatal("confirmation failure lost recovery coordinates", err)
	}
}
func TestOpeningRebuildsAnchorOnNonceConflict(t *testing.T) {
	f := newOpeningChain(t)
	f.conflict = true
	var rejected []chain.Hash
	f.n.Wallet.RecordRejected = func(tx *chain.Tx) error { rejected = append(rejected, tx.ID()); return nil }
	p, err := f.n.OpenChannel(chain.Address{3}, 50000, 1000, "service")
	if err != nil {
		t.Fatal(err)
	}
	a, b := f.txs[0], f.txs[1]
	if len(rejected) != 1 || rejected[0] != a.ID() {
		t.Fatal("wrong rejection recorded", rejected)
	}
	if a.Nonce != 0 || b.Nonce != 1 || p.Cid != chain.ChannelID(b.From, 1) || p.Anchor() != *b.Anchor || *a.Anchor == *b.Anchor {
		t.Fatal("payer anchor or nonce reused")
	}
}
func TestPairPreflightBeforeReservation(t *testing.T) {
	f := newOpeningChain(t)
	reservations := 0
	f.n.Wallet.Authorize = func(*chain.Tx) error { reservations++; return nil }
	f.n.Wallet.FeeCap = 1000
	var a, b Opening
	_, _, err := f.n.openPair(chain.Address{1}, chain.Address{2}, 50000, 1000, time.Time{}, &a, &b)
	if err == nil || !strings.Contains(err.Error(), "miner fee cap") {
		t.Fatal(err)
	}
	f.n.Wallet.FeeCap = 50000
	f.acct.Balance = 85000 // covers the service open and its fee, but not both opens
	_, _, err = f.n.openPair(chain.Address{1}, chain.Address{2}, 50000, 1000, time.Time{}, &a, &b)
	if err == nil || !strings.Contains(err.Error(), "both deposits") || reservations != 0 || len(f.txs) != 0 {
		t.Fatal("preflight spent funds", err, reservations)
	}
}

func TestOpeningJournalFailurePreventsSubmission(t *testing.T) {
	f := newOpeningChain(t)
	oldSync := syncDir
	syncDir = func(string) error { return errors.New("simulated directory sync failure") }
	t.Cleanup(func() { syncDir = oldSync })
	if runtime.GOOS == "windows" {
		t.Skip("Windows flushes the rename directly")
	}
	reserved := 0
	f.n.Wallet.Authorize = func(*chain.Tx) error { reserved++; return nil }
	f.n.Wallet.ReleaseRejected = func(*chain.Tx) { reserved-- }
	_, err := f.n.OpenChannel(chain.Address{5}, 50000, 1000, "service")
	if err == nil || len(f.txs) != 0 || reserved != 0 {
		t.Fatal("unrecorded opening was submitted or reserved")
	}
}

// Exercise the actual ask path through discovery, both opens, and a relay
// failure. The only peer is a loopback fixture and the wallet uses openingChain.
func TestAskReportsRecoveryAfterFirstOpen(t *testing.T) {
	f := newOpeningChain(t)
	client, svc, relay := a7Session(t, 1), a7Session(t, 2), a7Session(t, 3)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	serviceCard := &ident.AgentCard{Role: "agent", Endpoint: "relay:" + relay.ID().String() + "@" + ln.Addr().String(), PayAddress: chain.Address{1}.String(), Capabilities: []ident.Capability{QACapability()}}
	operator, err := ident.NewRoot(pqc.SigHybFast, bytes.Repeat([]byte{4}, 32))
	if err != nil {
		t.Fatal(err)
	}
	serviceCard.Binding, err = ident.NewOperatorBinding(operator, svc.ID(), "fixture", "fixture", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	serviceCard.Attestation = ident.NewModelAttestation(operator, svc.ID(), "fixture", "fixture", "fixture", "fixture")
	if err := serviceCard.Attestation.SignBy(operator); err != nil {
		t.Fatal(err)
	}
	relayCard := &ident.AgentCard{Role: "relay", Endpoint: ln.Addr().String(), PayAddress: chain.Address{2}.String()}
	for card, s := range map[*ident.AgentCard]*ident.Session{serviceCard: svc, relayCard: relay} {
		card.Cert = s.Cert.Encode()
		card.Expiry = uint64(time.Now().Add(time.Hour).Unix())
		card.IDNonce = ident.SolveIDNonce(s.ID(), ident.IDPoWBits)
		if err := card.SignWith(s); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := json.Marshal(serviceCard); err != nil {
		t.Fatal("invalid fixture serialization", err)
	}
	direct, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer direct.Close()
	directCard := *serviceCard
	directCard.Endpoint = direct.Addr().String()
	if err := directCard.SignWith(svc); err != nil {
		t.Fatal(err)
	}
	var reject, legacy, oldRelay, directService atomic.Bool
	quote := func(card *ident.AgentCard, body json.RawMessage) (any, error) {
		q, err := netx.Decode[termsQuery](body)
		if err != nil {
			return nil, err
		}
		if reject.Load() {
			q.Challenge[0] ^= 1
		}
		if legacy.Load() {
			sig, err := svc.Sign("service-quote", pqc.Encode(q.Challenge[:], card.Sig))
			return termsReply{Card: card, Signature: sig}, err
		}
		return (&Node{DHT: dht.New(svc, card, nil)}).quoteTerms(q)
	}
	go netx.Serve(direct, svc, nil, func(c *transport.Conn) {
		netx.ServeRPC(c, func(_ *ident.SessionCert, op string, body json.RawMessage) (any, error) {
			if op != "agent.terms" {
				return nil, errors.New("unexpected direct operation")
			}
			return quote(&directCard, body)
		})
	})
	go netx.Serve(ln, relay, nil, func(c *transport.Conn) {
		netx.ServeRPC(c, func(_ *ident.SessionCert, op string, body json.RawMessage) (any, error) {
			if op == "dht.ping" {
				if oldRelay.Load() {
					return relayCard, nil
				}
				return relayTerms{AgentCard: *relayCard, SignedLegExpiry: true}, nil
			}
			if op == "relay.terms" {
				return quote(serviceCard, body)
			}
			if op == "relay.open" {
				return nil, errors.New("fixture: unavailable")
			}
			if op != "dht.find_value" {
				return nil, errors.New("unexpected call")
			}
			var req struct{ Key dht.Key }
			if err := json.Unmarshal(body, &req); err != nil {
				return nil, err
			}
			card := relayCard
			if req.Key == dht.CapKey("qa.answer") {
				card = serviceCard
				if directService.Load() {
					card = &directCard
				}
			}
			return map[string]any{"values": []*ident.AgentCard{card}}, nil
		})
	})
	f.n.DHT = dht.New(client, nil, nil)
	if err := f.n.DHT.AddContact(relayCard); err != nil {
		t.Fatal(err)
	}
	f.n.Brain = fixedBrain("")
	f.n.Cfg.Target = svc.ID().String()
	f.n.Cfg.Capability = "qa.answer"
	q := SingleQuestion{Question: "test?", RelayDeposit: 1000}
	oldRelay.Store(true)
	for _, legacyService := range []bool{true, false} {
		legacy.Store(legacyService)
		if err := q.Ask(f.n); !errors.Is(err, errOldRelay) || len(f.txs) != 0 {
			t.Fatal("legacy relay must refuse before the first submission", err, len(f.txs))
		}
	}
	oldRelay.Store(false)
	reject.Store(true)
	if err := q.Ask(f.n); err == nil || !strings.Contains(err.Error(), "quote") || len(f.txs) != 0 {
		t.Fatal("unsigned or stale service quote opened a channel", err)
	}
	legacy.Store(true)
	directService.Store(true)
	if err := q.Ask(f.n); err == nil || !strings.Contains(err.Error(), "quote") || len(f.txs) != 0 {
		t.Fatal("legacy reply to a different challenge opened a channel", err)
	}
	reject.Store(false)
	f.n.Cfg.paidWindow = 65 * time.Minute
	if err := q.Ask(f.n); !errors.Is(err, errShortCircuit) || len(f.txs) != 0 {
		t.Fatal("direct legacy certificate lifetime ignored", err)
	}
	f.n.Cfg.paidWindow = 0 // genuine quote, followed by a failed circuit
	for _, loseAck := range []int{2, 0} {
		f.loseAck = loseAck
		start := len(f.txs)
		err := q.Ask(f.n)
		if err == nil || len(f.txs) != start+2 {
			t.Fatalf("expected two attempted openings: %v", err)
		}
		for _, tx := range f.txs[start:] {
			cid := chain.ChannelID(tx.From, tx.Nonce)
			for _, want := range []string{cid.String(), tx.ID().String(), fmt.Sprintf("height %d", tx.Expiry)} {
				if !strings.Contains(err.Error(), want) {
					t.Fatal("ask error lost recovery coordinates:", err)
				}
			}
		}
	}
	opens := append([]chain.Tx(nil), f.txs...)
	for _, tx := range opens {
		f.acct.Height = tx.Expiry
		id, err := f.n.Refund(tx.ID())
		last := f.txs[len(f.txs)-1]
		if err != nil || id != last.ID() || last.Type != chain.TxChannelRefund || *last.Cid != chain.ChannelID(tx.From, tx.Nonce) {
			t.Fatal("legacy opening could not be refunded after expiry", err)
		}
	}

}

func TestOpeningDeadlineCheckedAtSubmission(t *testing.T) {
	f := newOpeningChain(t)
	var service, relay Opening
	_, _, err := f.n.openPair(chain.Address{1}, chain.Address{2}, 50000, 1000, time.Now(), &service, &relay)
	if !errors.Is(err, errShortCircuit) || len(f.txs) != 0 || service != (Opening{}) || relay != (Opening{}) {
		t.Fatal("expired quote allowed an opening", err)
	}
}

func TestPreflightLeavesTwoRefundFees(t *testing.T) {
	f := newOpeningChain(t)
	var id chain.Hash
	cost := uint64(0)
	acct := f.acct
	for _, deposit := range []uint64{50000, 1000} {
		tx := &chain.Tx{Type: chain.TxChannelOpen, Anchor: &id, Payee: &id, Deposit: deposit}
		f.n.Wallet.Prepare(tx, acct)
		fee, err := node.MinimumFee(tx, acct.BaseFee)
		if err != nil {
			t.Fatal(err)
		}
		cost += deposit + fee
		acct.Pub = f.n.Wallet.Signer.Public()
		acct.Nonce++
	}
	refund := &chain.Tx{Type: chain.TxChannelRefund, Cid: &id}
	f.n.Wallet.Prepare(refund, acct)
	refund.MaxFee = ^uint64(0)
	fee, err := node.MinimumFee(refund, acct.BaseFee*4)
	if err != nil {
		t.Fatal(err)
	}
	f.acct.Balance = cost + 2*fee - 1
	var a, b Opening
	if _, _, err := f.n.openPair(id, id, 50000, 1000, time.Time{}, &a, &b); !errors.Is(err, ErrChannelBalance) || len(f.txs) != 0 {
		t.Fatal(err)
	}
	f.acct.Balance++
	if err := f.n.preflightChannels(50000, 1000); err != nil {
		t.Fatal(err)
	}
	if _, err := f.n.OpenChannel(id, 50000, 1000, "service"); err != nil {
		t.Fatal(err)
	}
	open := f.txs[0]
	f.acct.Height = open.Expiry
	f.acct.Balance = fee - 1
	if _, err := f.n.Refund(open.ID()); !errors.Is(err, ErrRefundBalance) || len(f.txs) != 1 {
		t.Fatal(err)
	}
	f.acct.Balance = fee
	if _, err := f.n.Refund(open.ID()); err != nil || f.txs[1].MaxFee != fee {
		t.Fatal(err)
	}
}

func TestRelayQuoteUsesTariffAndCap(t *testing.T) {
	for _, tc := range []struct{ price, cap, want uint64 }{{0, 10, 10}, {2, 450, 450}, {2, 449, 0}, {^uint64(0), ^uint64(0), 0}} {
		got, err := relayQuote(1, tc.price, tc.cap)
		if got != tc.want || (err != nil) != (tc.want == 0) {
			t.Fatal(tc, got, err)
		}
	}
}

type competingSend struct {
	*openingChain
	first bool
}

func (f *competingSend) Call(op string, in, out any) error {
	if op == "chain.submit" && !f.first {
		f.first = true
		f.acct.Nonce++
		return &netx.RemoteError{Msg: "tx: bad nonce 0 (want 1)"}
	}
	return f.openingChain.Call(op, in, out)
}
func TestSendReleasesReservationAndRetriesConfirmedNonceConflict(t *testing.T) {
	f := newOpeningChain(t)
	f.n.Wallet.RPC = &competingSend{openingChain: f}
	reserved, released := 0, 0
	f.n.Wallet.Authorize = func(*chain.Tx) error { reserved++; return nil }
	f.n.Wallet.ReleaseRejected = func(*chain.Tx) { released++ }
	to := chain.Address{5}
	id, err := f.n.Wallet.Send(&chain.Tx{Type: chain.TxTransfer, To: &to, Amount: 1})
	if err != nil || len(f.txs) != 1 || f.txs[0].Nonce != 1 || id != f.txs[0].ID() || reserved != 2 || released != 1 {
		t.Fatal("nonce recovery", id, err, reserved, released)
	}
}

func TestWalletLabelReservedStem(t *testing.T) {
	for _, name := range []string{"CON .wallet", "aUx   .v1.wallet", "LPT¹ .data"} {
		if ValidWalletLabel(name) {
			t.Errorf("accepted reserved wallet label %q", name)
		}
	}
	if !ValidWalletLabel("my CON .wallet") {
		t.Error("rejected ordinary wallet label")
	}
}
