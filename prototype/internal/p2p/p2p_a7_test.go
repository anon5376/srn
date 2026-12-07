package p2p

import (
	"bytes"
	"encoding/json"
	"errors"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"srn/internal/chain"
	"srn/internal/ident"
	"srn/internal/netx"
	"srn/internal/pqc"
	"srn/internal/transport"
)

func a7Params() *chain.Params {
	return &chain.Params{ChainID: "srn-p2p-test", PoW: chain.PoWParams{EdgeBits: 12, CycleLen: 4}, TargetSpacing: 1000, ASERTHalfLife: 3_600_000,
		InitialTarget: strings.Repeat("f", 64), BurnBps: 300, IssueBps: 100, FloorPPM: 20000, BlocksPerYear: 525_600,
		MaxBlockBytes: 4 << 20, TargetBlockB: 1 << 20, InitialBaseFee: 1, BaseFeeV2Height: 1, MaxCheckDepth: 1 << 16, GenesisTime: 1_700_000_000_000}
}

func a7Session(t *testing.T, b byte) *ident.Session {
	r, _ := ident.NewRoot(pqc.SigHybFast, bytes.Repeat([]byte{b}, 32))
	s, err := ident.NewSession(r, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func a7Mine(t *testing.T, c *chain.Chain) {
	b, _ := c.Tip()
	tpl := c.BuildTemplate(chain.Address{1}, b.Header.Time+1000)
	c.Mine(tpl, 0, func() bool { return false })
	if err := c.AddBlock(tpl); err != nil {
		t.Fatal(err)
	}
}

// a7Serve serves h on a fresh listener; open counts live server-side sessions.
func a7Serve(t *testing.T, s *ident.Session, h func(c *transport.Conn) netx.Handler) (string, *atomic.Int32) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	var open atomic.Int32
	go netx.Serve(ln, s, nil, func(c *transport.Conn) {
		open.Add(1)
		defer open.Add(-1)
		netx.ServeRPC(c, h(c))
	})
	return ln.Addr().String(), &open
}

func a7Card(s *ident.Session, endpoint string) *ident.AgentCard {
	// A DHT card always carries an expiry; p2p drops expired ones (A9-H6).
	return &ident.AgentCard{Cert: s.Cert.Encode(), Role: "chain", Endpoint: endpoint, Seq: 1, Expiry: uint64(time.Now().Add(time.Hour).Unix())}
}

// A7 Medium 3: InitialSync must say whether a sync was observed to succeed, so a
// seeded miner never starts after empty discovery, unreachable peers or a
// partial download.
func TestA7InitialSyncReportsOutcome(t *testing.T) {
	p := a7Params()
	seedC, _ := chain.New(p)
	for i := 0; i < 3; i++ {
		a7Mine(t, seedC)
	}
	sSeed := a7Session(t, 1)
	seed := New(seedC, sSeed, nil, nil, nil)
	good, _ := a7Serve(t, sSeed, func(*transport.Conn) netx.Handler { return seed.Handle })
	sPartial := a7Session(t, 2)
	partial, _ := a7Serve(t, sPartial, func(*transport.Conn) netx.Handler {
		return func(peer *ident.SessionCert, op string, body json.RawMessage) (any, error) {
			if op == "p2p.blocks_after" {
				return nil, errors.New("not now")
			}
			return seed.Handle(peer, op, body)
		}
	})
	for _, tc := range []struct {
		name  string
		cards []*ident.AgentCard
		want  bool
	}{
		{"empty discovery", nil, false},
		{"unreachable peer", []*ident.AgentCard{a7Card(a7Session(t, 3), "127.0.0.1:1")}, false},
		{"tip known, download refused", []*ident.AgentCard{a7Card(sPartial, partial)}, false},
		{"reachable seed", []*ident.AgentCard{a7Card(sSeed, good)}, true},
	} {
		c, _ := chain.New(p)
		cards := tc.cards
		n := New(c, a7Session(t, 9), nil, nil, func() []*ident.AgentCard { return cards })
		if got := n.InitialSync(); got != tc.want {
			t.Errorf("%s: InitialSync = %v, want %v (local height %d)", tc.name, got, tc.want, c.Height())
		}
	}
}

// A7 Medium 4: a peer whose tip call works but whose block download fails in
// transport must not collect protocol strikes (which ban it): the successful
// tip call resets its transport failure count, so only strikes accumulated.
func TestA7TransportFailureIsNotAStrike(t *testing.T) {
	p := a7Params()
	seedC, _ := chain.New(p)
	a7Mine(t, seedC)
	sSeed := a7Session(t, 4)
	seed := New(seedC, sSeed, nil, nil, nil)
	addr, _ := a7Serve(t, sSeed, func(c *transport.Conn) netx.Handler {
		return func(peer *ident.SessionCert, op string, body json.RawMessage) (any, error) {
			if op == "p2p.blocks_after" {
				c.Close() // connection lost mid-download, no reply
				return nil, errors.New("gone")
			}
			return seed.Handle(peer, op, body)
		}
	})
	c, _ := chain.New(p)
	var mu sync.Mutex
	var evicted []string
	n := New(c, a7Session(t, 5), nil, func(typ string, d any) {
		if typ == "peer_evicted" {
			mu.Lock()
			evicted = append(evicted, d.(map[string]any)["reason"].(string))
			mu.Unlock()
		}
	}, nil)
	id := sSeed.ID()
	n.cards[id] = a7Card(sSeed, addr)
	for i := 0; i < MaxFails+1; i++ {
		n.SyncFrom(id)
	}
	mu.Lock()
	defer mu.Unlock()
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.strikes[id] != 0 || len(evicted) != 0 {
		t.Fatalf("transport failures earned strikes=%d evictions=%v", n.strikes[id], evicted)
	}
	if _, ok := n.cards[id]; !ok {
		t.Fatal("peer was dropped")
	}
}

// A7 Medium 5: concurrent first calls to one peer must end with one tracked
// session; the losing dials are closed, not left open and untracked.
func TestA7ConcurrentDialsKeepOneConnection(t *testing.T) {
	p := a7Params()
	seedC, _ := chain.New(p)
	sSeed := a7Session(t, 6)
	seed := New(seedC, sSeed, nil, nil, nil)
	addr, open := a7Serve(t, sSeed, func(*transport.Conn) netx.Handler { return seed.Handle })
	c, _ := chain.New(p)
	n := New(c, a7Session(t, 7), nil, nil, nil)
	id := sSeed.ID()
	n.cards[id] = a7Card(sSeed, addr)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var tip tipInfo
			if err := n.call(id, "p2p.tip", nil, &tip); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	deadline := time.Now().Add(5 * time.Second)
	for open.Load() != 1 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if got := open.Load(); got != 1 {
		t.Fatalf("%d sessions open to the peer after concurrent first calls, want 1 (the tracked one)", got)
	}

}

func TestRenewalSameEndpointKeepsActiveRPC(t *testing.T) {
	server, client := a7Session(t, 5), a7Session(t, 6)
	started, release := make(chan struct{}), make(chan struct{})
	endpoint, _ := a7Serve(t, server, func(*transport.Conn) netx.Handler {
		return func(*ident.SessionCert, string, json.RawMessage) (any, error) {
			close(started)
			<-release
			return "ok", nil
		}
	})
	card := a7Card(server, endpoint)
	n := New(nil, client, nil, nil, func() []*ident.AgentCard { return []*ident.AgentCard{card} })
	n.refresh()
	cl, err := n.client(server.ID())
	if err != nil {
		t.Fatal(err)
	}
	defer cl.Close()
	done := make(chan error, 1)
	go func() { done <- cl.CallTimeout("test.wait", nil, nil, 3*time.Second) }()
	<-started
	update := *card
	update.Seq++
	card = &update
	n.refresh()
	close(release)
	if err := <-done; err != nil {
		t.Fatalf("card refresh interrupted RPC: %v", err)
	}
	again, err := n.client(server.ID())
	if err != nil || again != cl {
		t.Fatal("lost cached session", err)
	}
}
