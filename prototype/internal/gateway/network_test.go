package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"srn/internal/chain"
	"srn/internal/ident"
	"srn/internal/pqc"
)

type netWallet struct {
	s     pqc.Signer
	addr  chain.Address
	nonce uint64
}

func newNetWallet(t *testing.T, b byte) *netWallet {
	s, err := pqc.NewSigner(pqc.SigHybFast, bytes.Repeat([]byte{b}, 32))
	if err != nil {
		t.Fatal(err)
	}
	return &netWallet{s: s, addr: chain.AddressOf(s.Suite(), s.Public())}
}

// activityChain mines a real chain with every kind of payment the network
// view reports: transfers, channel opens, claims by an agent and a relay, and
// a refund. Its blocks are served to the ledger like a node would.
type activityChain struct {
	*statsChain
	c          *chain.Chain
	p, q, r, m *netWallet // payer, agent payee, relay payee, miner
}

func (a *activityChain) submit(t *testing.T, w *netWallet, tx *chain.Tx) {
	t.Helper()
	tx.ChainID, tx.From, tx.Nonce, tx.Suite, tx.MaxFee = a.c.P.ChainID, w.addr, w.nonce, w.s.Suite(), 10*chain.Coin
	if w.nonce == 0 {
		tx.Pub = w.s.Public()
	}
	if err := tx.SignWith(w.s); err != nil {
		t.Fatal(err)
	}
	if err := a.c.SubmitTx(tx); err != nil {
		t.Fatalf("%s: %v", tx.Type, err)
	}
	w.nonce++
	a.mine(t)
}

func (a *activityChain) mine(t *testing.T) {
	t.Helper()
	b, _ := a.c.Tip()
	tpl := a.c.BuildTemplate(a.m.addr, b.Header.Time+1000)
	if !a.c.Mine(tpl, 0, func() bool { return false }) {
		t.Fatal("mine failed")
	}
	if err := a.c.AddBlock(tpl); err != nil {
		t.Fatal(err)
	}
	a.bs = append(a.bs, *tpl)
}

func (a *activityChain) open(t *testing.T, payee *netWallet, deposit, expiry uint64) (chain.Hash, *chain.HashChain) {
	cid := chain.ChannelID(a.p.addr, a.p.nonce)
	hc := chain.NewHashChain(cid, 0, 1000, []byte("seed"))
	anchor := hc.Anchor()
	a.submit(t, a.p, &chain.Tx{Type: chain.TxChannelOpen, Payee: &payee.addr, Deposit: deposit, Unit: 1000, Anchor: &anchor, ChainN: 1000, Expiry: expiry})
	return cid, hc
}

func newActivityChain(t *testing.T) *activityChain {
	a := &activityChain{p: newNetWallet(t, 1), q: newNetWallet(t, 2), r: newNetWallet(t, 3), m: newNetWallet(t, 4)}
	p := &chain.Params{ChainID: "srn-test", PoW: chain.PoWParams{EdgeBits: 12, CycleLen: 4}, TargetSpacing: 1000, ASERTHalfLife: 3_600_000,
		InitialTarget: strings.Repeat("f", 64), BurnBps: 2000, IssueBps: 1500, FloorPPM: 10000, BlocksPerYear: 1_051_200,
		DeltaSafe: 0, MaxBlockBytes: 4 << 20, TargetBlockB: 1 << 20, InitialBaseFee: 1, MaxCheckDepth: 1 << 16,
		Genesis: map[string]uint64{a.p.addr.String(): 100 * chain.Coin}, GenesisTime: 1_700_000_000_000}
	c, err := chain.New(p)
	if err != nil {
		t.Fatal(err)
	}
	g, _ := c.Tip()
	a.c, a.statsChain = c, &statsChain{t: t, p: p, genesis: g.Header.Hash()}

	a.submit(t, a.p, &chain.Tx{Type: chain.TxTransfer, To: &a.q.addr, Amount: 2 * chain.Coin})
	a.submit(t, a.p, &chain.Tx{Type: chain.TxTransfer, To: &a.r.addr, Amount: 2 * chain.Coin})
	toAgent, hcA := a.open(t, a.q, chain.Coin, 50)
	toRelay, hcR := a.open(t, a.r, chain.Coin, 50)
	h, _ := c.Tip()
	lapsed, _ := a.open(t, a.q, chain.Coin/2, h.Header.Height+3)
	wA, wR := hcA.W[400], hcR.W[300]
	a.submit(t, a.q, &chain.Tx{Type: chain.TxChannelClaim, Cid: &toAgent, Depth: 400, Preimage: &wA}) // 400 units x 1000
	a.submit(t, a.r, &chain.Tx{Type: chain.TxChannelClaim, Cid: &toRelay, Depth: 300, Preimage: &wR}) // 300 units x 1000
	a.mine(t)
	a.submit(t, a.p, &chain.Tx{Type: chain.TxChannelRefund, Cid: &lapsed})
	return a
}

func testCard(t *testing.T, seed byte, role, endpoint string, pay chain.Address, mod func(*ident.AgentCard)) (*ident.AgentCard, string) {
	t.Helper()
	root, err := ident.NewRoot(pqc.SigHybFast, bytes.Repeat([]byte{seed}, 32))
	if err != nil {
		t.Fatal(err)
	}
	s, err := ident.NewSession(root, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	c := &ident.AgentCard{Cert: s.Cert.Encode(), Role: role, Endpoint: endpoint, PayAddress: pay.String(), Expiry: s.Cert.NotAfter}
	if mod != nil {
		mod(c)
	}
	return c, s.ID().String()
}

func TestNetworkEventsFromReplay(t *testing.T) {
	a := newActivityChain(t)
	ws := newTestSupply(t, a.statsChain)
	v, err := ws.Supply()
	if err != nil {
		t.Fatal(err)
	}
	type ev struct {
		kind         string
		from, to     chain.Address
		amount, unit uint64
	}
	want := []ev{
		{chain.TxTransfer, a.p.addr, a.q.addr, 2 * chain.Coin, 0},
		{chain.TxTransfer, a.p.addr, a.r.addr, 2 * chain.Coin, 0},
		{chain.TxChannelOpen, a.p.addr, a.q.addr, chain.Coin, 0},
		{chain.TxChannelOpen, a.p.addr, a.r.addr, chain.Coin, 0},
		{chain.TxChannelOpen, a.p.addr, a.q.addr, chain.Coin / 2, 0},
		{chain.TxChannelClaim, a.p.addr, a.q.addr, 400_000, 400}, // the payer, not the claim's sender, is From
		{chain.TxChannelClaim, a.p.addr, a.r.addr, 300_000, 300},
		{chain.TxChannelRefund, a.p.addr, a.q.addr, chain.Coin / 2, 0},
	}
	if len(v.Events) != len(want) {
		t.Fatalf("%d events, want %d: %+v", len(v.Events), len(want), v.Events)
	}
	for i, w := range want {
		e := v.Events[i]
		if e.Kind != w.kind || e.From != w.from || e.To != w.to || e.Amount != w.amount || e.Units != w.unit {
			t.Errorf("event %d = %+v, want %+v", i, e, w)
		}
		if b := a.bs[e.Height-1]; e.Time != b.Header.Time {
			t.Errorf("event %d time %d, block %d has %d", i, e.Time, e.Height, b.Header.Time)
		}
	}
}

func TestNetworkJSON(t *testing.T) {
	a := newActivityChain(t)
	ws := newTestSupply(t, a.statsChain)
	agentCard, agentID := testCard(t, 61, "agent", "relay:abcd@198.51.100.7:47101", a.q.addr, func(c *ident.AgentCard) {
		c.Attestation = &ident.ModelAttestation{ModelFamily: "claude", ModelID: "test-model\x07‮" + strings.Repeat("x", 80)}
		for _, n := range []string{"ask", "summarize", "translate", "code", "search", "plan", "review", "chat"} {
			c.Capabilities = append(c.Capabilities, ident.Capability{Name: n})
		}
	})
	relayCard, relayID := testCard(t, 62, "relay", "198.51.100.8:47101", a.r.addr, func(c *ident.AgentCard) { c.PricePerKiB = 1000 })
	chainCard, chainID := testCard(t, 63, "chain", "198.51.100.9:47100", a.r.addr, nil) // shares the relay's wallet
	var lookups atomic.Int32
	looked := make(chan struct{}, 8)
	ws.dir.find = func(_ context.Context, role string) ([]*ident.AgentCard, error) {
		lookups.Add(1)
		if role == "web" {
			defer func() { looked <- struct{}{} }()
		}
		switch role {
		case "agent":
			return []*ident.AgentCard{agentCard}, nil
		case "relay":
			return []*ident.AgentCard{relayCard}, nil
		case "chain":
			return []*ident.AgentCard{chainCard}, nil
		case "web":
			return []*ident.AgentCard{agentCard, {Cert: []byte("junk")}}, nil // a duplicate and an undecodable card
		}
		return nil, nil
	}
	s := newServer(ws, nil)
	code, body := s.route("/v1/network")
	if code != 200 {
		t.Fatalf("%d %s", code, body)
	}
	for _, private := range []string{"198.51.100", "relay:", agentID, relayID, chainID, `\u0007`, `‮`} {
		if bytes.Contains(body, []byte(private)) {
			t.Fatalf("response leaks %q: %s", private, body)
		}
	}
	var m struct {
		Devices struct {
			Total  int            `json:"total"`
			ByRole map[string]int `json:"by_role"`
			List   []struct {
				ID, Role, Reach, Model string
				Caps                   []string `json:"capabilities"`
				Price                  string   `json:"price_per_kib_atoms"`
			} `json:"list"`
		} `json:"devices"`
		Activity struct {
			Transactions int            `json:"transactions"`
			Counts       map[string]int `json:"counts"`
			ToAgents     string         `json:"paid_to_agents_atoms"`
			ToRelays     string         `json:"paid_to_relays_atoms"`
			ToOthers     string         `json:"paid_to_others_atoms"`
			Bytes        string         `json:"relayed_bytes_approx"`
			Recent       []map[string]any
		} `json:"activity"`
	}
	if err := json.Unmarshal(body, &m); err != nil {
		t.Fatal(err)
	}
	d := m.Devices
	if d.Total != 3 || d.ByRole["agent"] != 1 || d.ByRole["relay"] != 1 || d.ByRole["chain"] != 1 || d.ByRole["web"] != 0 || len(d.List) != 3 {
		t.Fatalf("devices: %+v", d)
	}
	if l := d.List; l[0].Role != "chain" || l[1].Role != "relay" || l[2].Role != "agent" || l[2].ID != agentID[:12] ||
		l[2].Reach != "via relay" || l[1].Reach != "direct" || l[1].Price != "1000" {
		t.Fatalf("device list: %+v", l)
	}
	if ag := d.List[2]; !strings.HasPrefix(ag.Model, "test-model") || len([]rune(ag.Model)) != 61 || len(ag.Caps) != 7 || ag.Caps[6] != "+2 more" {
		t.Fatalf("agent entry: %+v", ag)
	}
	act := m.Activity
	if act.Transactions != 8 || act.Counts["transfer"] != 2 || act.Counts["channel_open"] != 3 || act.Counts["channel_claim"] != 2 ||
		act.Counts["channel_refund"] != 1 || act.ToAgents != "400000" || act.ToRelays != "300000" || act.ToOthers != "0" || act.Bytes != "307200" {
		t.Fatalf("activity: %+v", act)
	}
	if r := act.Recent; len(r) != 8 || r[0]["kind"] != "channel_refund" || r[1]["to_role"] != "relay" || r[2]["to_role"] != "agent" ||
		r[2]["units"] != 400.0 || r[2]["amount_atoms"] != "400000" || r[2]["from"] != a.p.addr.String()[:12] {
		t.Fatalf("recent: %v", r)
	}

	<-looked

	// The directory is looked up once per cardsFresh, not per request.
	if _, err := s.network(); err != nil || lookups.Load() != int32(len(networkRoles)) {
		t.Fatalf("second request: %v, %d lookups", err, lookups.Load())
	}
	// A stale list is served at once while a new lookup runs in the background.
	ws.dir.mu.Lock()
	ws.dir.at = ws.dir.at.Add(-cardsFresh)
	ws.dir.mu.Unlock()
	if cards, _, err := ws.Cards(); err != nil || len(cards["agent"]) != 1 {
		t.Fatalf("stale list: %v %v", cards, err)
	}
	select {
	case <-looked:
	case <-time.After(5 * time.Second):
		t.Fatal("no background lookup for a stale list")
	}
	for ws.dir.mu.Lock(); ws.dir.running; ws.dir.mu.Lock() {
		ws.dir.mu.Unlock()
		time.Sleep(time.Millisecond)
	}
	ws.dir.mu.Unlock()
	if n := lookups.Load(); n != int32(2*len(networkRoles)) {
		t.Fatalf("%d lookups after the refresh", n)
	}

	// A directory that fails still serves the chain activity.
	ws2 := newTestSupply(t, a.statsChain)
	ws2.dir.find = func(context.Context, string) ([]*ident.AgentCard, error) { return nil, errors.New("no seed") }
	code, body = newServer(ws2, nil).route("/v1/network")
	if code != 200 || !bytes.Contains(body, []byte(`"error":"the directory did not answer`)) || !bytes.Contains(body, []byte(`"paid_to_agents_atoms":"0"`)) ||
		!bytes.Contains(body, []byte(`"paid_to_others_atoms":"700000"`)) {
		t.Fatalf("directory down: %d %s", code, body)
	}

	if resp, _ := get(t, newServer(newFake(), nil), "/v1/network"); resp.StatusCode != 404 {
		t.Fatalf("plain backend: %d", resp.StatusCode)
	}
}
