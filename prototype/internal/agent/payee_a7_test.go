package agent

// Regression tests for A7 Highs 2-4 (astra/A7-merge-review.md): payee state
// bound to the channel's funding terms, claim retry after a transient failure,
// and relay usage that survives a restart.

import (
	"bytes"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"srn/internal/chain"
	"srn/internal/dht"
	"srn/internal/evlog"
	"srn/internal/ident"
	"srn/internal/netx"
	"srn/internal/node"
	"srn/internal/pay"
	"srn/internal/pqc"
	"srn/internal/transport"
)

type a7Wallet struct {
	s     pqc.Signer
	addr  chain.Address
	nonce uint64
}

func a7NewWallet(t *testing.T, b byte) *a7Wallet {
	s, err := pqc.NewSigner(pqc.SigHybFast, bytes.Repeat([]byte{b}, 32))
	if err != nil {
		t.Fatal(err)
	}
	return &a7Wallet{s: s, addr: chain.AddressOf(s.Suite(), s.Public())}
}

func (w *a7Wallet) submit(t *testing.T, c *chain.Chain, tx *chain.Tx) {
	t.Helper()
	tx.ChainID, tx.From, tx.Nonce, tx.Suite, tx.MaxFee = c.P.ChainID, w.addr, w.nonce, w.s.Suite(), 10*chain.Coin
	if w.nonce == 0 {
		tx.Pub = w.s.Public()
	}
	if err := tx.SignWith(w.s); err != nil {
		t.Fatal(err)
	}
	if err := c.SubmitTx(tx); err != nil {
		t.Fatal(err)
	}
	w.nonce++
}

func a7Params(gen map[string]uint64) *chain.Params {
	return &chain.Params{ChainID: "srn-agent-test", PoW: chain.PoWParams{EdgeBits: 12, CycleLen: 4}, TargetSpacing: 1000, ASERTHalfLife: 3_600_000,
		InitialTarget: strings.Repeat("f", 64), BurnBps: 300, IssueBps: 100, FloorPPM: 20000, BlocksPerYear: 525_600,
		MaxBlockBytes: 4 << 20, TargetBlockB: 1 << 20, InitialBaseFee: 1, BaseFeeV2Height: 1, MaxCheckDepth: 1 << 16, Genesis: gen, GenesisTime: 1_700_000_000_000}
}

func a7Mine(t *testing.T, c *chain.Chain) {
	b, _ := c.Tip()
	tpl := c.BuildTemplate(chain.Address{9}, b.Header.Time+1000)
	c.Mine(tpl, 0, func() bool { return false })
	if err := c.AddBlock(tpl); err != nil {
		t.Error(err)
	}
}

func a7Session(t *testing.T, b byte) *ident.Session {
	r, _ := ident.NewRoot(pqc.SigHybFast, bytes.Repeat([]byte{b}, 32))
	s, err := ident.NewSession(r, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// a7ChainServer serves chain.* from whichever chain *cur points at (a reorg is
// a switch of that pointer); failSubmit > 0 rejects that many chain.submit calls.
type a7ChainServer struct {
	cur        atomic.Pointer[chain.Chain]
	failSubmit atomic.Int32
}

func (s *a7ChainServer) handle(peer *ident.SessionCert, op string, body json.RawMessage) (any, error) {
	if op == "chain.submit" && s.failSubmit.Add(-1) >= 0 {
		return nil, errors.New("chain node busy (injected transient failure)")
	}
	return (&node.ChainService{C: s.cur.Load()}).Handle(peer, op, body)
}

// a7PayeeNode is a payee node whose wallet talks to srv over a real SRN session.
func a7PayeeNode(t *testing.T, srv *a7ChainServer, p *chain.Params, payee *a7Wallet, dataDir string) *Node {
	t.Helper()
	sSrv, sCli := a7Session(t, 201), a7Session(t, 202)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go netx.Serve(ln, sSrv, nil, func(c *transport.Conn) { netx.ServeRPC(c, srv.handle) })
	id := sSrv.ID()
	tc, err := netx.Dial(ln.Addr().String(), sCli, &id, nil)
	if err != nil {
		t.Fatal(err)
	}
	rpc := &netx.Client{C: tc, Timeout: 10 * time.Second}
	l, err := evlog.Open(filepath.Join(t.TempDir(), "payee.log"), "payee", sCli)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	return &Node{Cfg: Config{DataDir: dataDir}, Params: p, DHT: dht.New(sCli, nil, nil), Log: l, chainRPC: rpc, Wallet: node.NewWallet(payee.s, rpc, p.ChainID)}
}

// openChannel opens payer->payee (payer's nonce 0) with a payer seed; returns cid and payer.
func a7Open(t *testing.T, c *chain.Chain, payer *a7Wallet, payee chain.Address, deposit, expiry uint64, seed string) (chain.Hash, *pay.Payer) {
	t.Helper()
	cid := chain.ChannelID(payer.addr, payer.nonce)
	pp := pay.NewPayer(cid, ChannelUnit, deposit, 100, []byte(seed), payer.s)
	a := pp.Anchor()
	payer.submit(t, c, &chain.Tx{Type: chain.TxChannelOpen, Payee: &payee, Deposit: deposit, Unit: ChannelUnit, Anchor: &a, ChainN: pp.N(), Expiry: expiry})
	return cid, pp
}

// A7 High 2: two branches open the same cid (payer, nonce 0) with different
// terms. After the switch, the payee built for the first branch must not be
// served or reused, and its saved token is set aside, not lost.
func TestA7PayeeBoundToChannelTerms(t *testing.T) {
	payer, payee := a7NewWallet(t, 11), a7NewWallet(t, 12)
	p := a7Params(map[string]uint64{payer.addr.String(): 100 * chain.Coin, payee.addr.String(): chain.Coin})
	cA, _ := chain.New(p)
	cB, _ := chain.New(p)
	payerB := *payer // same key and nonce on the other branch
	cid, ppA := a7Open(t, cA, payer, payee.addr, 2*chain.Coin, 400, "branch-a")
	cidB, ppB := a7Open(t, cB, &payerB, payee.addr, 3*chain.Coin, 400, "branch-b")
	if cid != cidB {
		t.Fatal("test setup: branches must share the cid")
	}
	for i := 0; i < Confirmations+1; i++ {
		a7Mine(t, cA)
		a7Mine(t, cB)
	}
	srv := &a7ChainServer{}
	srv.cur.Store(cA)
	dir := t.TempDir()
	n := a7PayeeNode(t, srv, p, payee, dir)

	pA, err := n.PayeeFor(cid.String())
	if err != nil {
		t.Fatal(err)
	}
	tokA, _ := ppA.Pay(PricePerCall)
	if _, err := pA.Accept(tokA); err != nil {
		t.Fatal(err)
	}

	srv.cur.Store(cB) // reorg: the winning branch has other terms for this cid
	if n.AcceptingPayments(pA) {
		t.Fatal("payee for superseded terms still accepts payments (would serve unsettleable tokens)")
	}
	pB, err := n.PayeeFor(cid.String())
	if err != nil {
		t.Fatal(err)
	}
	if pB == pA || pB.Ch.Anchor != ppB.Anchor() || pB.Ch.Deposit != 3*chain.Coin {
		t.Fatalf("PayeeFor returned the cached payee with superseded terms (deposit %d)", pB.Ch.Deposit)
	}
	if _, ok := pB.Best(); ok {
		t.Fatal("new terms inherited the old branch's token")
	}
	openA := n.openKey(&pA.Ch)
	if _, err := os.Stat(n.supersededPath(cid, openA)); err != nil {
		t.Fatalf("old branch token not quarantined: %v", err)
	}
	tokB, _ := ppB.Pay(PricePerCall)
	if _, err := pB.Accept(tokB); err != nil {
		t.Fatalf("token on the winning terms rejected: %v", err)
	}

	srv.cur.Store(cA) // and back: the quarantined token is restored for its terms
	pA2, err := n.PayeeFor(cid.String())
	if err != nil {
		t.Fatal(err)
	}
	if best, ok := pA2.Best(); !ok || best.Units() != tokA.Units() || pA2.Ch.Anchor != ppA.Anchor() {
		t.Fatalf("returning branch lost its token: ok=%v", ok)
	}
}

// A7 High 4: the watcher's claim fails once (transient chain node error). It
// must retry until the claim confirms, well before the channel expires.
func TestA7ClaimRetriesAfterTransientFailure(t *testing.T) {
	const poll = 50 * time.Millisecond
	payer, payee := a7NewWallet(t, 21), a7NewWallet(t, 22)
	p := a7Params(map[string]uint64{payer.addr.String(): 100 * chain.Coin, payee.addr.String(): chain.Coin})
	c, _ := chain.New(p)
	// Expiry just past the payee's claim margin: the watcher claims at once.
	cid, pp := a7Open(t, c, payer, payee.addr, 2*chain.Coin, ClaimMargin+3, "watch")
	a7Mine(t, c)
	srv := &a7ChainServer{}
	srv.cur.Store(c)
	srv.failSubmit.Store(1)
	n := a7PayeeNode(t, srv, p, payee, t.TempDir())
	n.Cfg.WatchPoll = poll
	_, st := c.Tip()
	ch := *st.Channels[cid]
	pe, err := n.sharedPayee(ch, payer.s.Suite(), payer.s.Public())
	if err != nil {
		t.Fatal(err)
	}
	tok, _ := pp.Pay(PricePerCall)
	if _, err := pe.Accept(tok); err != nil {
		t.Fatal(err)
	}
	var stop atomic.Bool
	defer stop.Store(true)
	go func() {
		for !stop.Load() {
			time.Sleep(100 * time.Millisecond)
			a7Mine(t, c)
		}
	}()
	n.Watch(pe, "test")
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		if _, st := c.Tip(); st.Channels[cid].Closed {
			if got := st.Channels[cid].ClaimedUnits; got != tok.Units() {
				t.Fatalf("claimed %d units, best token %d", got, tok.Units())
			}
			if srv.failSubmit.Load() >= 0 {
				t.Fatal("test setup: the injected failure never happened")
			}
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("no claim after a transient failure (height %d, expiry %d)", c.Height(), ch.Expiry)
}

// A7 High 3: a relay restarted from its data directory must count every byte
// an earlier run forwarded on an open channel (its reservation), with the paid
// units of the saved token, so the channel never gets a second free window.
// A relay without a data directory refuses channels it may already have served.
func TestA7RelayUsageSurvivesRestart(t *testing.T) {
	payer, payee := a7NewWallet(t, 31), a7NewWallet(t, 32)
	p := a7Params(map[string]uint64{payer.addr.String(): 100 * chain.Coin})
	c, _ := chain.New(p)
	cid, pp := a7Open(t, c, payer, payee.addr, 2*chain.Coin, 400, "relay")
	a7Mine(t, c)
	_, st := c.Tip()
	ch := *st.Channels[cid]
	dir := t.TempDir()
	l, _ := evlog.Open(filepath.Join(dir, "relay.log"), "relay", a7Session(t, 33))
	defer l.Close()
	mk := func(data string) *Node {
		return &Node{Cfg: Config{DataDir: data}, Params: p, Log: l}
	}

	run1 := mk(dir)
	p1, err := run1.sharedPayee(ch, payer.s.Suite(), payer.s.Public())
	if err != nil {
		t.Fatal(err)
	}
	tok, _ := pp.Pay(10)
	if _, err := p1.Accept(tok); err != nil {
		t.Fatal(err)
	}
	const forwarded = 200 << 10 // within one 256 KiB window, mostly unpaid
	if err := run1.saveRelayUsage(p1, forwarded); err != nil {
		t.Fatal(err)
	}

	run2 := mk(dir) // restart: fresh memory, same data directory
	p2, err := run2.sharedPayee(ch, payer.s.Suite(), payer.s.Public())
	if err != nil {
		t.Fatal(err)
	}
	u, err := run2.relayPriorUsage(p2, c.Height())
	if err != nil {
		t.Fatal(err)
	}
	if u.up+u.down < forwarded || u.reserved < forwarded {
		t.Fatalf("restart forgot forwarded bytes: meter starts at %d (reserved %d), earlier run forwarded %d", u.up+u.down, u.reserved, forwarded)
	}
	if u.paid != tok.Units() {
		t.Fatalf("restart paid units %d, saved token %d", u.paid, tok.Units())
	}

	mem := mk("")
	if _, err := mem.relayPriorUsage(p2, ch.Opened+Confirmations-1); err == nil {
		t.Fatal("memory-only relay accepted a channel that was payable before it started")
	}
	if _, err := mem.relayPriorUsage(p2, ch.Opened); err != nil {
		t.Fatalf("memory-only relay refused a channel opened after it started: %v", err)
	}
}
