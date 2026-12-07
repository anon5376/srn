package agent

import (
	"encoding/json"
	"errors"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"srn/internal/chain"
	"srn/internal/dht"
	"srn/internal/ident"
	"srn/internal/netx"
	"srn/internal/node"
	"srn/internal/pay"
	"srn/internal/pqc"
	"srn/internal/relay"
	"srn/internal/transport"
)

// Gate relay.listen before the real handler reserves a slot. Accepted legs
// still go through the relay's normal watcher and circuit handoff.
type natParks struct {
	allow   chan bool
	attempt chan time.Time
	parked  chan *transport.Conn
}

func gateNATParks(r *Node) natParks {
	p := natParks{make(chan bool), make(chan time.Time, 32), make(chan *transport.Conn, 2)}
	r.mu.Lock()
	defer r.mu.Unlock()
	handle := r.relayHandler
	r.relayHandler = func(s *ident.Session, c *transport.Conn, op string, body json.RawMessage) (any, error) {
		if op != "relay.listen" {
			return handle(s, c, op, body)
		}
		select {
		case p.attempt <- time.Now():
		case <-r.ctx.Done():
			return nil, r.ctx.Err()
		}
		select {
		case ok := <-p.allow:
			if !ok {
				return nil, errors.New("refill refused")
			}
		case <-r.ctx.Done():
			return nil, r.ctx.Err()
		}
		result, err := handle(s, c, op, body)
		if err != nil {
			return nil, err
		}
		h := result.(netx.Hijack)
		return netx.Hijack{Reply: h.Reply, Take: func(c *transport.Conn) {
			h.Take(c)
			p.parked <- c
		}}, nil
	}
	return p
}

func natReceive[T any](t *testing.T, ch <-chan T, what string, timeout time.Duration) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(timeout):
		t.Fatalf("timed out waiting for %s", what)
		var zero T
		return zero
	}
}

func startNATRecoveryHost(t *testing.T, r *Node, role string) *Node {
	t.Helper()
	n := startRenewalNode(t, Config{Name: "host", NAT: true, AllowPrivateRelays: true, Role: role,
		Brain: "stub", Capability: "qa.answer", ParamsPath: r.Cfg.ParamsPath,
		SeedEndpoint: r.Identity().Card.Endpoint, SeedID: r.Identity().Session.ID().String()})
	if err := n.JoinNetwork(); err != nil {
		t.Fatal(err)
	}
	return n
}

func runParkingWorkers(t *testing.T, n *Node) {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- n.enableNAT(func(c *transport.Conn, _ ident.ID) { c.Close() }) }()
	t.Cleanup(func() {
		n.StopNetwork()
		if err := <-done; err != nil && !errors.Is(err, n.ctx.Err()) {
			t.Error(err)
		}
	})
}

func TestNATRetryWakesAfterStableLeg(t *testing.T) {
	renewalKeys(t, "relay", "host")
	r := startWebRelay(t, relay.DefaultWebLimits())
	p := gateNATParks(r)
	host := startNATRecoveryHost(t, r, "web")
	runParkingWorkers(t, host)
	natReceive(t, p.attempt, "first park", 5*time.Second)
	p.allow <- true
	leg := natReceive(t, p.parked, "stable leg", 5*time.Second)
	natReceive(t, p.attempt, "second worker", 5*time.Second)
	start := time.Now() // host counted the first leg before starting this dial
	close(p.allow)

	// Six refusals leave the other worker on a 32s retry (at least 24s
	// with jitter). The first refusal was the second worker's initial dial.
	var last time.Time
	for range 5 {
		last = natReceive(t, p.attempt, "next rejected refill", 19*time.Second)
	}
	time.Sleep(max(time.Until(start.Add(31*time.Second)), time.Until(last.Add(250*time.Millisecond))))
	if time.Until(last.Add(24*time.Second)) < 8*time.Second {
		t.Fatal("fixture missed the previous retry window")
	}
	leg.Close()
	// Losing a stable leg starts a fresh 1s backoff. A waiter that misses
	// the reset still holds the dial lock until the old deadline.
	natReceive(t, p.attempt, "dial after losing stable leg", 4*time.Second)
}

func natRPC(t *testing.T, r *Node, s *ident.Session) *netx.Client {
	t.Helper()
	id := r.Identity().Session.ID()
	c, err := netx.Dial(r.Identity().Card.Endpoint, s, &id, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return &netx.Client{C: c, Timeout: 5 * time.Second}
}

func natRemoteCard(t *testing.T, rpc *netx.Client, id ident.ID, endpoint string, after uint64) *ident.AgentCard {
	t.Helper()
	var found *ident.AgentCard
	waitRenewal(t, time.Now().Add(5*time.Second), "remote signed "+endpoint, func() bool {
		var rep struct{ Values []*ident.AgentCard }
		if err := rpc.Call("dht.find_value", map[string]any{"Key": dht.NodeKey(id)}, &rep); err != nil {
			t.Fatal(err)
		}
		for _, card := range rep.Values {
			if card.Endpoint == endpoint && card.Seq > after {
				cert, err := card.Verify(uint64(time.Now().Unix()), pqc.DefaultPolicy())
				if err != nil || cert.ID() != id {
					t.Fatalf("invalid remote identity: %v", err)
				}
				found = card
				return true
			}
		}
		return false
	})
	return found
}

// The staged session signs only when refreshIdentity first tries to activate
// it. Failing its first signature leaves the old signed card in place.
type failFirstNATSign struct {
	pqc.Signer
	failed chan struct{}
	once   atomic.Bool
}

func (s *failFirstNATSign) Sign(msg []byte) ([]byte, error) {
	if s.once.CompareAndSwap(false, true) {
		close(s.failed)
		return nil, errors.New("injected card signature failure")
	}
	return s.Signer.Sign(msg)
}

func stageNATSession(t *testing.T, n *Node, fail bool) <-chan struct{} {
	t.Helper()
	s, err := ident.NewSession(n.Keys.Root, n.Cfg.SessionLifetime)
	if err != nil {
		t.Fatal(err)
	}
	var failed chan struct{}
	if fail {
		failed = make(chan struct{})
		s.Signer = &failFirstNATSign{Signer: s.Signer, failed: failed}
	}
	n.identityMu.Lock()
	n.nextSession, n.activateAt = s, time.Now()
	n.identityMu.Unlock()
	return failed
}

func TestNATRefreshFailureReconcilesEndpoint(t *testing.T) {
	for _, promotion := range []bool{false, true} {
		name := "withdrawal"
		if promotion {
			name = "promotion"
		}
		t.Run(name, func(t *testing.T) {
			renewalKeys(t, "relay", "host")
			r := startWebRelay(t, relay.DefaultWebLimits())
			p := gateNATParks(r)
			host := startNATRecoveryHost(t, r, "web")
			runParkingWorkers(t, host)
			reader := natRPC(t, r, a7Session(t, 67))
			id := host.Identity().Session.ID()
			endpoint := "relay:" + r.Identity().Session.ID().String() + "@" + r.Identity().Card.Endpoint
			natReceive(t, p.attempt, "first park", 5*time.Second)
			p.allow <- !promotion
			natReceive(t, p.attempt, "second park request", 5*time.Second)
			want := endpoint
			if promotion {
				want = "nat-pending"
			}
			before := natRemoteCard(t, reader, id, want, 0)
			failed := stageNATSession(t, host, true)
			if promotion {
				p.allow <- true
				leg := natReceive(t, p.parked, "acknowledged park", 5*time.Second)
				natReceive(t, failed, "failed promotion", 5*time.Second)
				// The relay watcher closes its socket when the host drops the leg.
				waitRenewal(t, time.Now().Add(time.Second), "relay to discard failed park", func() bool {
					return errors.Is(leg.SetWriteDeadline(time.Time{}), net.ErrClosed)
				})
				natReceive(t, p.attempt, "retry after failed promotion", 5*time.Second)
			} else {
				leg := natReceive(t, p.parked, "first parked leg", 5*time.Second)
				leg.Close()
				natReceive(t, failed, "failed withdrawal", 5*time.Second)
				p.allow <- true
				replacement := natReceive(t, p.parked, "replacement at same relay", 5*time.Second)
				natReceive(t, p.attempt, "refill after repark", 5*time.Second)
				if err := replacement.WriteRecord([]byte("PING")); err != nil {
					t.Fatal(err)
				}
			}
			if ep := host.Identity().Card.Endpoint; ep != want {
				t.Fatalf("signed endpoint %q, want %q", ep, want)
			}
			current, err := host.refreshIdentity(false, "")
			if err != nil {
				t.Fatal(err)
			}
			if current.Card.Endpoint != want {
				t.Fatalf("renewal signed %q, want %q", current.Card.Endpoint, want)
			}
			host.queuePublish()
			natRemoteCard(t, reader, id, want, max(before.Seq, current.Card.Seq-1))
		})
	}
}

// Serve two already-funded channel records through a read-only wallet RPC.
// Holding the service lookup pauses svc.hello after the nested handshake.
func TestNATFailedRefillDuringPaidCircuit(t *testing.T) {
	renewalKeys(t, "relay", "host")
	r := startWebRelay(t, relay.DefaultWebLimits())
	p := gateNATParks(r)
	host := startNATRecoveryHost(t, r, "agent")
	me := a7Session(t, 85)
	payingWallet := a7NewWallet(t, 86)
	caller := &Node{DHT: dht.New(me, nil, nil)}
	host.Params.MaxCheckDepth = 100
	svcID, relayID := chain.Hash{1}, chain.Hash{2}
	pp := pay.NewPayer(svcID, ChannelUnit, 2*chain.Coin, 100, []byte("refill"), payingWallet.s)
	records := make(map[chain.Hash]chain.Channel)
	for cid, n := range map[chain.Hash]*Node{svcID: host, relayID: r} {
		n.chainRPC = natRPC(t, r, n.Identity().Session)
		n.Wallet = node.NewWallet(n.Keys.Wallet, n.chainRPC, n.Params.ChainID)
		ch := chain.Channel{Cid: cid, Payee: n.Wallet.Addr, Payer: payingWallet.addr, Deposit: 2 * chain.Coin, Unit: ChannelUnit, Opened: 1, Expiry: 400, N: pp.N(), Anchor: pp.Anchor()}
		records[cid] = ch
		n.watched.Store(n.openKey(&ch), true)
	}
	hello, allowHello := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(allowHello) })
	defer release()
	waitHello := sync.OnceFunc(func() {
		close(hello)
		<-allowHello
	})
	r.Handle("chain", func(_ *ident.SessionCert, op string, body json.RawMessage) (any, error) {
		switch op {
		case "chain.account":
			return node.AccountView{Height: 20, Account: chain.Account{Suite: payingWallet.s.Suite(), Pub: payingWallet.s.Public()}}, nil
		case "chain.channel":
			cid, err := netx.Decode[chain.Hash](body)
			if err != nil {
				return nil, err
			}
			if cid == svcID {
				waitHello()
			}
			if ch, ok := records[cid]; ok {
				return ch, nil
			}
		}
		return nil, errors.New("unknown fixture request")
	})
	done := make(chan error, 1)
	go func() { done <- RunServerAgent(host) }()
	t.Cleanup(func() {
		host.StopNetwork()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	natReceive(t, p.attempt, "service park", 5*time.Second)
	p.allow <- true
	natReceive(t, p.parked, "relay slot", 5*time.Second)
	natReceive(t, p.attempt, "refill waiting at relay", 5*time.Second)
	reader := natRPC(t, r, me)
	id := host.Identity().Session.ID()
	endpoint := "relay:" + r.Identity().Session.ID().String() + "@" + r.Identity().Card.Endpoint
	quote := natRemoteCard(t, reader, id, endpoint, 0)
	stageNATSession(t, host, false)
	current, err := host.refreshIdentity(false, "")
	if err != nil {
		t.Fatal(err)
	}
	if liveTerms(quote, current.Session.Cert, host.DHT.Pol) == nil {
		t.Fatal("quote does not require WantCard")
	}
	outer := natRPC(t, r, me)
	type result struct {
		c   *paidCircuit
		err error
	}
	opened := make(chan result, 1)
	go func() {
		c, err := caller.openPaidCircuit(outer.C, quote, id, svcID, relayID)
		opened <- result{c, err}
	}()
	select {
	case <-hello:
	case res := <-opened:
		t.Fatalf("circuit returned before svc.hello: %v", res.err)
	case <-time.After(5 * time.Second):
		t.Fatal("service never received svc.hello")
	}
	if ep := host.Identity().Card.Endpoint; ep != endpoint {
		t.Fatalf("consuming the last leg withdrew %q before refill failed", ep)
	}
	close(p.allow)
	natRemoteCard(t, reader, id, "nat-pending", quote.Seq)
	release()
	res := natReceive(t, opened, "payer to accept refreshed terms", 5*time.Second)
	if res.err != nil {
		t.Fatal(res.err)
	}
	defer res.c.e2e.Close()
	defer res.c.tun.Suspend()
	token, err := pp.Pay(PricePerCall)
	if err != nil {
		t.Fatal(err)
	}
	req := CallReq{ReqID: "refill", Capability: "qa.answer", Params: json.RawMessage(`{"question":"ready?"}`), Token: token}
	var answer CallResp
	if err := res.c.svc.Call("svc.call", req, &answer); err != nil {
		t.Fatal(err)
	}
	schema, err := ParseSchema(QACapability().ResultSchema)
	if err != nil {
		t.Fatal(err)
	}
	if err := validateAnswer(res.c.e2e, &req, &answer, schema); err != nil {
		t.Fatal(err)
	}
}
