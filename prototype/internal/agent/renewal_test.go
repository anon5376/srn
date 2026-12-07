package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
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
	"srn/internal/relay"
	"srn/internal/transport"
	"srn/internal/web"
)

func renewalKeys(t *testing.T, names ...string) {
	t.Helper()
	dir, root, wallet := KeysDir, RootSuite, WalletSuite
	KeysDir, RootSuite, WalletSuite = t.TempDir(), pqc.SigHybFast, pqc.SigHybFast
	t.Cleanup(func() { KeysDir, RootSuite, WalletSuite = dir, root, wallet })
	for _, name := range names {
		if _, err := Keygen(name); err != nil {
			t.Fatal(err)
		}
	}
}

func startRenewalNode(t *testing.T, cfg Config) *Node {
	t.Helper()
	if cfg.Listen == "" {
		cfg.Listen = "127.0.0.1:0"
	}
	cfg.LogPath = filepath.Join(t.TempDir(), "events.jsonl")
	n, err := Start(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(n.Close)
	return n
}

func waitRenewal(t *testing.T, deadline time.Time, what string, ok func() bool) {
	t.Helper()
	for time.Now().Before(deadline) {
		if ok() {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func TestRuntimeRenewsWebIdentityAndRemoteCard(t *testing.T) {
	renewalKeys(t, "seed", "site")
	seed := startRenewalNode(t, Config{Name: "seed", Role: "web"})
	site := startRenewalNode(t, Config{Name: "site", Role: "web", SessionLifetime: 10 * time.Second, cardLifetime: 4 * time.Second,
		SeedID: seed.Identity().Session.ID().String(), SeedEndpoint: seed.Identity().Card.Endpoint,
		WebApp: func(*web.Request) *web.Reply {
			return &web.Reply{Code: 200, Body: []byte("still here"), ContentType: "text/plain"}
		}})
	var stop atomic.Bool
	done := make(chan error, 1)
	go func() { done <- RunWeb(site, &stop) }()
	t.Cleanup(func() {
		stop.Store(true)
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	if err := site.JoinNetwork(); err != nil {
		t.Fatal(err)
	}
	first := site.Identity()
	me := a7Session(t, 99)
	siteID := first.Session.ID()
	old, err := netx.Dial(first.Card.Endpoint, me, &siteID, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	oldRPC := &netx.Client{C: old, Timeout: time.Second}
	seedID := seed.Identity().Session.ID()
	sc, err := netx.Dial(seed.Identity().Card.Endpoint, me, &seedID, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer sc.Close()
	seedRPC := &netx.Client{C: sc, Timeout: time.Second}
	remote := func(test func(*ident.AgentCard, *ident.SessionCert) bool) bool {
		var rep struct{ Values []*ident.AgentCard }
		if err := seedRPC.Call("dht.find_value", map[string]any{"Key": dht.NodeKey(siteID)}, &rep); err != nil {
			t.Fatal(err)
		}
		for _, card := range rep.Values {
			cert, err := card.Verify(uint64(time.Now().Unix()), pqc.DefaultPolicy())
			if err == nil && cert.ID() == siteID && test(card, cert) {
				return true
			}
		}
		return false
	}
	expiry := time.Unix(int64(first.Session.Cert.NotAfter), 0)
	waitRenewal(t, expiry, "independent remote card refresh", func() bool {
		return remote(func(card *ident.AgentCard, cert *ident.SessionCert) bool {
			return card.Seq > first.Card.Seq && cert.Serial == first.Session.Cert.Serial
		})
	})
	waitRenewal(t, expiry, "renewed certified card on seed", func() bool {
		return remote(func(card *ident.AgentCard, cert *ident.SessionCert) bool {
			return !bytes.Equal(cert.SessionPub, first.Session.Cert.SessionPub) && card.Endpoint == first.Card.Endpoint
		})
	})
	var card ident.AgentCard
	if err := oldRPC.Call("dht.ping", nil, &card); err != nil {
		t.Fatalf("pre-renewal socket during overlap: %v", err)
	}
	time.Sleep(time.Until(expiry.Add(time.Second))) // beyond even the inclusive certificate verification window
	if err := oldRPC.Call("dht.ping", nil, &card); err == nil {
		t.Fatal("expired socket still served RPC")
	}
	u, err := web.ParseURL("srn://" + web.HostID(siteID) + "@" + first.Card.Endpoint + "/")
	if err != nil {
		t.Fatal(err)
	}
	resp, err := web.Fetch(me, u, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := web.VerifyResponse(resp); err != nil || string(resp.Body) != "still here" || bytes.Equal(resp.PeerCert.SessionPub, first.Session.Cert.SessionPub) {
		t.Fatalf("renewed signed page: %q, %v", resp.Body, err)
	}
}

type waitingBrain struct {
	fixedBrain
	started    chan struct{}
	release    chan struct{}
	auditReady chan struct{}
}

// ModelID is read when constructing the audit event for a served request.
func (b *waitingBrain) ModelID() string {
	if b.auditReady != nil {
		<-b.auditReady
	}
	return b.fixedBrain.ModelID()
}

func (b *waitingBrain) Complete(ctx context.Context, _ string) (string, error) {
	close(b.started)
	select {
	case <-b.release:
		return string(b.fixedBrain), nil
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func TestPaidAnswerAcrossAutomaticRenewal(t *testing.T) {
	renewalKeys(t, "service")
	keys, err := DeriveKeys("service")
	if err != nil {
		t.Fatal(err)
	}
	payer := a7NewWallet(t, 31)
	payee := &a7Wallet{s: keys.Wallet, addr: chain.AddressOf(keys.Wallet.Suite(), keys.Wallet.Public())}
	params := a7Params(map[string]uint64{payer.addr.String(): 100 * chain.Coin, payee.addr.String(): chain.Coin})
	ch, err := chain.New(params)
	if err != nil {
		t.Fatal(err)
	}
	cid, pp := a7Open(t, ch, payer, payee.addr, 2*chain.Coin, 400, "paid renewal")
	for range Confirmations + 1 {
		a7Mine(t, ch)
	}
	srv := &a7ChainServer{}
	srv.cur.Store(ch)
	wallet := a7PayeeNode(t, srv, params, payee, t.TempDir())
	defer wallet.chainRPC.Close()
	path := filepath.Join(t.TempDir(), "params.json")
	raw, err := json.Marshal(params)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	me := a7Session(t, 34)
	n := startRenewalNode(t, Config{Name: "service", Role: "agent", Brain: "stub", Capability: "qa.answer", ParamsPath: path, paidWindow: 5 * time.Second, SessionLifetime: 20 * time.Second, cardLifetime: 3 * time.Second})
	n.Wallet, n.chainRPC = wallet.Wallet, wallet.chainRPC
	_, state := ch.Tip()
	n.watched.Store(n.openKey(state.Channels[cid]), true) // the test owns the opening; no background claim
	brain := &waitingBrain{fixedBrain: fixedBrain(`{"answer":"verified","confidence":0.9}`), auditReady: make(chan struct{}), started: make(chan struct{}), release: make(chan struct{})}
	n.Brain = brain
	done := make(chan error, 1)
	go func() { done <- RunServerAgent(n) }()
	t.Cleanup(func() {
		n.StopNetwork()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	release := sync.OnceFunc(func() { close(brain.release) })
	defer release()
	first := n.Identity()
	id := first.Session.ID()
	rb, err := netx.Dial(first.Card.Endpoint, me, &id, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer rb.Close()
	relayRPC := &netx.Client{C: rb, Timeout: time.Second}
	waitRenewal(t, time.Now().Add(time.Second), "agent listener", func() bool { return relayRPC.Call("agent.inbound", nil, nil) == nil })
	e2e, err := transport.Client(rb, me, transport.Options{Expect: &id})
	if err != nil {
		t.Fatal(err)
	}
	defer e2e.Close()
	svc := &netx.Client{C: e2e, Timeout: 20 * time.Second}
	if err := svc.Call("svc.hello", map[string]any{"Cid": cid.String()}, nil); err != nil {
		t.Fatal(err)
	}
	token, err := pp.Pay(PricePerCall)
	if err != nil {
		t.Fatal(err)
	}
	req := CallReq{ReqID: "rotation", Capability: "qa.answer", Params: json.RawMessage(`{"question":"ready?"}`), Token: token}
	// A short payer-to-relay leg can expire before both end-to-end identities.
	var answer CallResp
	if err := svc.Call("svc.hello", map[string]any{"Cid": cid.String(), "Expires": time.Now().Add(time.Second).Unix()}, nil); err != nil {
		t.Fatal(err)
	}
	if err := svc.Call("svc.call", req, &answer); err == nil || !strings.Contains(err.Error(), errShortCircuit.Error()) {
		t.Fatal("short circuit accepted payment", err)
	}
	if err := svc.Call("svc.hello", map[string]any{"Cid": cid.String()}, nil); err != nil {
		t.Fatal(err)
	}
	// The same token must still pay for one answer after the declined request.
	stall := stalledAuditWrite{make(chan struct{}), make(chan struct{})}
	unblock := sync.OnceFunc(func() { close(stall.release) })
	defer unblock()
	n.observe("stall", stall)
	select {
	case <-stall.started:
	case <-time.After(time.Second):
		t.Fatal("audit writer did not stall")
	}
	allowAudit := sync.OnceFunc(func() { close(brain.auditReady) })
	defer allowAudit()
	result := make(chan error, 1)
	go func() { result <- svc.Call("svc.call", req, &answer) }()
	select {
	case <-brain.started:
	case err := <-result:
		t.Fatalf("call stopped before brain: %v", err)
	case <-time.After(2 * time.Second):
		t.Fatal("service did not accept payment")
	}
	if n.Identity().Session.Cert.Serial != e2e.Peer.Serial {
		t.Fatal("fixture missed pre-renewal window")
	}
	waitRenewal(t, time.Unix(int64(e2e.Peer.NotAfter), 0), "rotation during paid question", func() bool { return n.Identity().Session.Cert.Serial != e2e.Peer.Serial })
	release()
	select {
	case err := <-result:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("paid RPC blocked behind full audit queue")
	}
	allowAudit() // the payer already has the reply before the event can even be built
	unblock()
	schema, err := ParseSchema(QACapability().ResultSchema)
	if err != nil {
		t.Fatal(err)
	}
	if err := validateAnswer(e2e, &req, &answer, schema); err != nil {
		t.Fatal(err)
	}
	// The original discovery card is now stale, while the circuit is still live.
	var hello struct{ Card *ident.AgentCard }
	if err := svc.Call("svc.hello", map[string]any{"Cid": cid.String(), "WantCard": true}, &hello); err != nil {
		t.Fatal(err)
	}
	if err := liveTerms(hello.Card, e2e.Peer, n.DHT.Pol); err != nil || hello.Card.Expiry <= first.Card.Expiry {
		t.Fatalf("stale terms on existing circuit: %v", err)
	}
	// The new certified key cannot substitute for the key on this paid circuit.
	if ok, receipt := verifyLiveAnswer(&transport.Conn{Peer: n.Identity().Session.Cert, SID: e2e.SID}, &req, &answer); ok || receipt {
		t.Fatal("answer or receipt accepted under another session")
	}
	n.Close() // drain the circuit audit queue before offline verification
	log, err := evlog.Read(n.Cfg.LogPath, pqc.DefaultPolicy())
	if err != nil {
		t.Fatal(err)
	}
	served := log.Find("request_served")
	if len(served) != 1 || !log.VerifySignature(served[0], &e2e.Peer.Serial, "delivery-receipt", answer.Receipt.tbs(), answer.Receipt.Sig) {
		t.Fatal("offline receipt did not verify across log signer change")
	}
}

func TestRenewalStagesCredentialsAcrossClockSkew(t *testing.T) {
	renewalKeys(t, "skew")
	n := startRenewalNode(t, Config{Name: "skew", Role: "web"})
	old := n.Identity()
	card := *old.Card
	var err error
	card.Binding, err = ident.NewOperatorBinding(n.Keys.Operator, old.Session.ID(), "operator", "descriptor", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	n.DHT.SetIdentity(old.Session, &card)
	current, err := n.refreshIdentity(true, "")
	if err != nil || current.Session != old.Session || current.Card.Binding != card.Binding {
		t.Fatal("old credentials must serve during staging", err)
	}
	check := func(want *ident.Session) {
		t.Helper()
		for _, offset := range []time.Duration{-5 * time.Minute, 5 * time.Minute} {
			now := uint64(time.Now().Add(offset).Unix())
			raw, err := net.Dial("tcp", n.ln.Addr().String())
			if err != nil {
				t.Fatal(err)
			}
			id := want.ID()
			c, err := transport.Client(raw, old.Session, transport.Options{Expect: &id, Now: func() uint64 { return now }})
			if err != nil {
				raw.Close()
				t.Fatal(offset, err)
			}
			if c.Peer.Serial != want.Cert.Serial {
				t.Fatal("unexpected handshake signer")
			}
			c.Close()
			if err := n.Identity().Card.Binding.Verify(id, now); err != nil {
				t.Fatal(offset, err)
			}
		}
	}
	check(old.Session)
	n.identityMu.Lock()
	if time.Until(n.activateAt) < 9*time.Minute {
		t.Fatal("insufficient staging time")
	}
	n.activateAt = time.Now().Add(-time.Second)
	n.identityMu.Unlock()
	current, err = n.refreshIdentity(true, "")
	if err != nil || current.Session == old.Session || current.Card.Binding == card.Binding {
		t.Fatal("activation failed", err)
	}
	check(current.Session)
}

func TestRenewalSurvivesUnavailableAudit(t *testing.T) {
	renewalKeys(t, "audit")
	n := startRenewalNode(t, Config{Name: "audit", Role: "web"})
	old := n.Identity()
	if err := n.Log.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := n.refreshIdentity(true, ""); err != nil {
		t.Fatal(err)
	}
	n.identityMu.Lock()
	n.activateAt = time.Now().Add(-time.Second)
	n.identityMu.Unlock()
	next, err := n.refreshIdentity(true, "")
	if err != nil || next.Session == old.Session {
		t.Fatal("audit blocked rotation", err)
	}
	data, err := os.ReadFile(filepath.Join(KeysDir, "audit.renewal.json"))
	var cert ident.SessionCert
	if err != nil || json.Unmarshal(data, &cert) != nil || cert.Serial != next.Session.Cert.Serial || cert.Verify(uint64(time.Now().Unix()), pqc.DefaultPolicy()) != nil {
		t.Fatal("missing durable certified transition", err)
	}
	id := old.Session.ID()
	c, err := netx.Dial(n.ln.Addr().String(), old.Session, &id, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if c.Peer.Serial != cert.Serial {
		t.Fatal("handshake used stale session")
	}
}

func TestRenewalRetriesMissingPublicationKeysFromStart(t *testing.T) {
	renewalKeys(t, "seed", "publisher")
	seed := startRenewalNode(t, Config{Name: "seed", Role: "web"})
	path := filepath.Join(t.TempDir(), "params.json")
	if err := os.WriteFile(path, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if seed.publishOnce(context.Background()) {
		t.Fatal("zero remote acknowledgements reported as success")
	}
	var allow atomic.Bool
	var role, node, capability atomic.Int32
	seed.Handle("dht", func(peer *ident.SessionCert, op string, body json.RawMessage) (any, error) {
		if op == "dht.store" {
			var req struct {
				Key  dht.Key
				Card *ident.AgentCard
			}
			if err := json.Unmarshal(body, &req); err != nil {
				return nil, err
			}
			switch req.Key {
			case dht.CapKey("qa.answer"):
				capability.Add(1)
				if !allow.Load() {
					return "refused", nil
				}
			case dht.CapKey("role:agent"):
				role.Add(1)
			case dht.NodeKey(peer.ID()):
				node.Add(1)
			}
		}
		return seed.DHT.Handle(peer, op, body)
	})
	n := startRenewalNode(t, Config{Name: "publisher", Role: "agent", Capability: "qa.answer", Brain: "stub", ParamsPath: path, SeedID: seed.Identity().Session.ID().String(), SeedEndpoint: seed.ln.Addr().String()})
	waitRenewal(t, time.Now().Add(8*time.Second), "failed capability retry", func() bool { return capability.Load() >= 2 })
	if log, err := evlog.Read(n.Cfg.LogPath, pqc.DefaultPolicy()); err != nil || len(log.Find("card_published")) != 0 {
		t.Fatal("partial publication reported success", err)
	}
	allow.Store(true)
	waitRenewal(t, time.Now().Add(8*time.Second), "all keys acknowledged", func() bool {
		n.publicationMu.Lock()
		defer n.publicationMu.Unlock()
		return n.acks[dht.CapKey("qa.answer")] > 0
	})
	if role.Load() != 1 || node.Load() != 1 {
		t.Fatalf("repeated acknowledged keys: role=%d node=%d", role.Load(), node.Load())
	}
}

func TestRenewalCloseInterruptsHandshakeAndRPC(t *testing.T) {
	renewalKeys(t, "shutdown")
	n := startRenewalNode(t, Config{Name: "shutdown", Role: "web"})
	ep := n.ln.Addr().String()
	raw, err := net.Dial("tcp", ep)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	own := n.Identity()
	id := own.Session.ID()
	c, err := netx.Dial(ep, own.Session, &id, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	rpc := netx.Client{C: c, Timeout: time.Second}
	if err := rpc.Call("dht.ping", nil, nil); err != nil {
		t.Fatal(err)
	}
	n.Close()
	if err := rpc.Call("dht.ping", nil, nil); err == nil {
		t.Fatal("closed node still served RPC")
	}
	raw.SetReadDeadline(time.Now().Add(time.Second))
	_, err = raw.Read(make([]byte, 1))
	if err == nil {
		t.Fatal("handshake still open")
	}
	if e, ok := err.(net.Error); ok && e.Timeout() {
		t.Fatal("handshake leaked")
	}
}

func TestBridgeRenewsSessionAndDiscoveryCard(t *testing.T) {
	seed := a7Session(t, 45)
	root, err := ident.NewRoot(pqc.SigHybFast, bytes.Repeat([]byte{5}, 32))
	if err != nil {
		t.Fatal(err)
	}
	old, err := ident.NewSession(root, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	card := &ident.AgentCard{Role: "client", Endpoint: "nat-pending", Cert: old.Cert.Encode(), Expiry: old.Cert.NotAfter, Seq: 1}
	n := &Net{root: root, Sess: old, DHT: dht.New(old, card, nil)}
	next, err := n.Session()
	if err != nil || next == old || next.ID() != old.ID() {
		t.Fatal("did not renew bridge signer", err)
	}
	if current, err := n.Session(); err != nil || current != next {
		t.Fatal("unstable bridge session", err)
	}
	active := n.DHT.Identity()
	cert, err := active.Card.Verify(uint64(time.Now().Unix()), pqc.DefaultPolicy())
	if err != nil || active.Session != next || cert.Serial != next.Cert.Serial || active.Card.Seq <= card.Seq {
		t.Fatal("stale DHT identity", err)
	}
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	done := make(chan error, 1)
	go func() {
		c, err := transport.Server(b, seed, transport.Options{})
		if err == nil {
			if c.Peer.Serial != next.Cert.Serial {
				err = errors.New("old bridge signer")
			}
			c.Close()
		}
		done <- err
	}()
	id := seed.ID()
	c, err := transport.Client(a, next, transport.Options{Expect: &id})
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

type resetFailure struct {
	net.Conn
	closed atomic.Bool
}

func (c *resetFailure) SetDeadline(t time.Time) error {
	if t.IsZero() {
		return errors.New("reset failed")
	}
	return c.Conn.SetDeadline(t)
}
func (c *resetFailure) Close() error { c.closed.Store(true); return c.Conn.Close() }
func TestRenewalTunneledResetErrorClosesStream(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	client, server := a7Session(t, 48), a7Session(t, 49)
	id := server.ID()
	rb := &resetFailure{Conn: b}
	done := make(chan error, 1)
	go func() { _, err := serveHandshake(rb, server); done <- err }()
	c, err := transport.Client(a, client, transport.Options{Expect: &id})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err := <-done; err == nil || !rb.closed.Load() {
		t.Fatal("inner session retained after failed deadline reset", err)
	}
}

func TestPaidCircuitRedialsBeforeTokenIssuance(t *testing.T) {
	payer := pay.NewPayer(chain.Hash{3}, 1, 1000, 100, make([]byte, 32), a7Session(t, 3).Signer)
	stale := &paidCircuit{expires: time.Now().Add(time.Second)}
	for _, renew := range []bool{false, true} {
		calls := 0
		_, token, err := paymentOnCircuit(stale, time.Minute, payer, func() (*paidCircuit, error) {
			calls++
			if payer.Paid() != 0 {
				t.Fatal("token issued before replacement")
			}
			if !renew {
				return stale, nil
			}
			return &paidCircuit{expires: time.Now().Add(time.Hour)}, nil
		})
		if calls != 1 {
			t.Fatalf("redials=%d", calls)
		}
		if renew {
			if err != nil || token.Units() != PricePerCall {
				t.Fatal("fresh circuit", err)
			}
		} else if !errors.Is(err, errShortCircuit) || payer.Paid() != 0 {
			t.Fatal("paid on short replacement", err)
		}
	}
}

type stalledAuditWrite struct {
	started, release chan struct{}
}

func (stalledAuditWrite) auditPassthrough() {}

func (w stalledAuditWrite) MarshalJSON() ([]byte, error) {
	close(w.started)
	<-w.release // hold the real signed log writer's mutex for the entire check
	return []byte("{}"), nil
}

func TestRenewalAuditStallAllowsHandshakesAndPublication(t *testing.T) {
	renewalKeys(t, "seed", "publisher")
	params := filepath.Join(t.TempDir(), "params.json")
	if err := os.WriteFile(params, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	seed := startRenewalNode(t, Config{Name: "seed", Role: "chain", ParamsPath: params})
	n := startRenewalNode(t, Config{Name: "publisher", Role: "web", ParamsPath: params})
	stall := stalledAuditWrite{make(chan struct{}), make(chan struct{})}
	n.observe("stall", stall)
	release := sync.OnceFunc(func() { close(stall.release) })
	defer release()
	select {
	case <-stall.started:
	case <-time.After(time.Second):
		t.Fatal("audit worker did not reach writer")
	}
	required := []string{"discovered", "e2e_handshake", "relay_handshake", "circuit_open", "circuit_closed",
		"channel_open_submitted", "channel_open_confirmed", "request_sent", "request_served", "response_received",
		"relay_payment", "relay_payment_accepted", "channel_accepted", "relay_payment_rejected", "claim_confirmed"}
	done := make(chan error, 1)
	go func() {
		runtime.GC()
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		const flood = 100_000
		for range flood {
			n.obs("out", "test", []byte("SRN"))
		}
		runtime.GC()
		runtime.ReadMemStats(&after)
		growth := int64(after.HeapAlloc) - int64(before.HeapAlloc)
		t.Logf("wire observations=%d retained=%d drops=%d live heap delta=%d bytes", flood, len(n.queue.events), n.queue.buckets["wire_other"].queueFull.Load(), growth)
		if len(n.queue.diagnostics) != cap(n.queue.diagnostics) || n.queue.buckets["wire_other"].queueFull.Load() < flood-uint64(cap(n.queue.diagnostics)) || growth > 8<<20 {
			done <- errors.New("unbounded retained heap or incorrect queue accounting")
			return
		}
		for _, kind := range required {
			n.observe(kind, nil)
		}
		id := n.Identity().Session.ID()
		c, err := netx.Dial(n.ln.Addr().String(), seed.Identity().Session, &id, nil)
		if err == nil {
			err = (&netx.Client{C: c, Timeout: time.Second}).Call("dht.ping", nil, nil)
			c.Close()
		}
		if err == nil {
			err = n.DHT.AddContact(seed.Identity().Card)
		}
		if err == nil && !n.publishOnce(n.ctx) {
			err = errors.New("no remote acknowledgement")
		}
		if err == nil {
			err = seed.DHT.AddContact(n.Identity().Card)
		}
		if err == nil && !seed.publishOnce(seed.ctx) {
			err = errors.New("chain card not published")
		}
		if err == nil {
			err = n.ConnectChain()
		}
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil || n.queue.buckets["wire_other"].queueFull.Load() == 0 {
			t.Fatal("blocked observer or missing drops", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("audit writer blocked network operations")
	}
	for len(n.queue.events) < cap(n.queue.events) {
		n.observe("relay_payment_accepted", nil)
	}
	// Both the producer and an authenticated ping finish while the signed writer is stalled.
	resumed := make(chan struct{})
	go func() { n.observe("claim_confirmed", nil); close(resumed) }()
	id := n.Identity().Session.ID()
	c, err := netx.Dial(n.ln.Addr().String(), seed.Identity().Session, &id, nil)
	if err != nil {
		t.Fatal(err)
	}
	err = (&netx.Client{C: c, Timeout: time.Second}).Call("dht.ping", nil, nil)
	c.Close()
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-resumed:
	case <-time.After(time.Second):
		t.Fatal("audit producer blocked behind signed writer")
	}
	release()
	n.Close()
	log, err := evlog.Read(n.Cfg.LogPath, pqc.DefaultPolicy())
	if err != nil || len(log.Find("chain_connected")) != 1 || len(log.Find("card_published")) == 0 || len(log.Find("wire")) == 0 || len(log.Find("wire")) > cap(n.queue.diagnostics) || len(log.Find("audit_observations_dropped")) == 0 {
		t.Fatal("queued observations or drop count missing after flush", err)
	}
	other := 0
	for _, e := range log.Find("audit_observations_dropped") {
		var counts struct {
			Other int `json:"wire_other"`
		}
		if err := json.Unmarshal(e.Data, &counts); err != nil {
			t.Fatal(err)
		}
		other += counts.Other
	}
	retained := 0
	for _, e := range log.Find("wire") {
		var data struct{ Remote string }
		if err := json.Unmarshal(e.Data, &data); err != nil {
			t.Fatal(err)
		}
		if data.Remote == "test" {
			retained++
		}
	}
	if other+retained != 100_000 {
		t.Fatalf("lost wire accounting: %d dropped and %d retained", other, retained)
	}
	for _, kind := range required {
		if len(log.Find(kind)) < 1 || kind == "claim_confirmed" && len(log.Find(kind)) != 1 {
			t.Errorf("lost %s under diagnostic queue saturation", kind)
		}
	}
}

func TestRenewalRetriesSeedAndRestoresCardAfterRestart(t *testing.T) {
	renewalKeys(t, "wrong", "seed", "site")
	wrong := startRenewalNode(t, Config{Name: "wrong", Role: "web"})
	ep := wrong.ln.Addr().String()
	id, err := RootID("seed")
	if err != nil {
		t.Fatal(err)
	}
	n := startRenewalNode(t, Config{Name: "site", Role: "web", SeedEndpoint: ep, SeedID: id.String(), ackLifetime: 500 * time.Millisecond})
	if err := n.JoinNetwork(); err != nil {
		t.Fatal("handshake failure aborted startup", err)
	}
	wrong.Close()
	cfg := Config{Name: "seed", Role: "web", Listen: ep}
	seed := startRenewalNode(t, cfg)
	var ready atomic.Bool
	seed.Handle("dht", func(peer *ident.SessionCert, op string, body json.RawMessage) (any, error) {
		if op == "dht.ping" && !ready.Load() {
			bad := *seed.Identity().Card
			bad.Sig = nil
			return &bad, nil
		}
		return seed.DHT.Handle(peer, op, body)
	})
	if err := n.JoinNetwork(); err != nil {
		t.Fatal("invalid bootstrap card aborted startup", err)
	}
	ready.Store(true)
	own := n.Identity()
	check := func(target *Node) bool {
		for _, key := range dht.PublicationKeys(own) {
			req, _ := json.Marshal(map[string]any{"Key": key})
			reply, err := target.DHT.Handle(own.Session.Cert, "dht.find_value", req)
			raw, _ := json.Marshal(reply)
			var rep struct{ Values []*ident.AgentCard }
			if err != nil || json.Unmarshal(raw, &rep) != nil {
				return false
			}
			found := false
			for _, card := range rep.Values {
				if card.Seq == own.Card.Seq && bytes.Equal(card.Sig, own.Card.Sig) {
					found = true
				}
			}
			if !found {
				return false
			}
		}
		return true
	}
	waitRenewal(t, time.Now().Add(7*time.Second), "publication after bootstrap failure", func() bool { return check(seed) })
	seed.Close()
	restarted := startRenewalNode(t, cfg)
	waitRenewal(t, time.Now().Add(7*time.Second), "same card on restarted seed", func() bool { return check(restarted) })
}

func TestLegacyPayerQuoteAndIdleServiceShutdown(t *testing.T) {
	renewalKeys(t, "service")
	params := filepath.Join(t.TempDir(), "params.json")
	if err := os.WriteFile(params, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	n := startRenewalNode(t, Config{Name: "service", Role: "agent", Brain: "stub", ParamsPath: params})
	done := make(chan error, 1)
	go func() { done <- RunServerAgent(n) }()
	defer n.StopNetwork()
	own := n.Identity()
	id := own.Session.ID()
	payer := a7Session(t, 16)
	c, err := netx.Dial(n.ln.Addr().String(), payer, &id, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	rpc := netx.Client{C: c, Timeout: time.Second}
	challenge := chain.Hash{3}
	var rep termsReply
	waitRenewal(t, time.Now().Add(time.Second), "legacy service quote", func() bool {
		return rpc.Call("agent.terms", map[string]any{"Target": id, "Challenge": challenge}, &rep) == nil
	})
	if err := ident.VerifySession(own.Session.Cert.SessionPub, "service-quote", pqc.Encode(challenge[:], rep.Card.Sig), rep.Signature); err != nil {
		t.Fatal(err)
	}
	if err := rpc.Call("agent.inbound", nil, nil); err != nil {
		t.Fatal(err)
	}
	e, err := transport.Client(c, payer, transport.Options{Expect: &id})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	n.StopNetwork()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("idle circuit delayed shutdown")
	}
}

func TestRelayAndServiceShutdownWithActiveCircuitAndStalledAudit(t *testing.T) {
	renewalKeys(t, "relay", "service")
	payer, payee := a7NewWallet(t, 61), a7NewWallet(t, 62)
	params := a7Params(map[string]uint64{payer.addr.String(): 100 * chain.Coin})
	c, err := chain.New(params)
	if err != nil {
		t.Fatal(err)
	}
	cid, _ := a7Open(t, c, payer, payee.addr, 2*chain.Coin, 400, "shutdown")
	for range Confirmations + 1 {
		a7Mine(t, c)
	}
	srv := &a7ChainServer{}
	srv.cur.Store(c)
	fixture := a7PayeeNode(t, srv, params, payee, t.TempDir())
	path := filepath.Join(t.TempDir(), "params.json")
	raw, err := json.Marshal(params)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	r := startRenewalNode(t, Config{Name: "relay", Role: "relay", ParamsPath: path, DataDir: t.TempDir()})
	s := startRenewalNode(t, Config{Name: "service", Role: "agent", Brain: "stub", ParamsPath: path})
	r.Wallet, r.chainRPC = fixture.Wallet, fixture.chainRPC
	_, state := c.Tip()
	r.watched.Store(r.openKey(state.Channels[cid]), true)
	done := make(chan error, 2)
	go func() { done <- RunRelay(r) }()
	go func() { done <- RunServerAgent(s) }()
	defer r.StopNetwork()
	defer s.StopNetwork()
	me := a7Session(t, 63)
	relayID, serviceID := r.Identity().Session.ID(), s.Identity().Session.ID()
	outer, err := netx.Dial(r.ln.Addr().String(), me, &relayID, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer outer.Close()
	rpc := netx.Client{C: outer, Timeout: 2 * time.Second}
	waitRenewal(t, time.Now().Add(3*time.Second), "relay circuit", func() bool {
		return rpc.Call("relay.open", relay.OpenReq{TargetID: serviceID.String(), TargetEndpoint: s.ln.Addr().String(), Cid: cid.String()}, nil) == nil
	})
	inner, err := transport.Client(relay.NewTunnel(outer), me, transport.Options{Expect: &serviceID})
	if err != nil {
		t.Fatal(err)
	}
	defer inner.Close()
	release := make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	for _, n := range []*Node{r, s} {
		stall := stalledAuditWrite{make(chan struct{}), release}
		n.observe("stall", stall)
		select {
		case <-stall.started:
		case <-time.After(time.Second):
			t.Fatal("writer did not stall", n.Cfg.Name)
		}
	}
	// This RPC records a service event and leaves the tunnel connected.
	if err := (&netx.Client{C: inner, Timeout: time.Second}).Call("svc.close", nil, nil); err != nil {
		t.Fatal(err)
	}
	r.StopNetwork()
	s.StopNetwork()
	deadline := time.After(3 * time.Second)
	for range 2 {
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
		case <-deadline:
			t.Fatal("active circuit blocked daemon shutdown")
		}
	}
	unblock()
	for _, n := range []*Node{r, s} {
		select {
		case <-n.auditDone:
		case <-time.After(time.Second):
			t.Fatal("writer did not finish", n.Cfg.Name)
		}
		log, err := evlog.Read(n.Cfg.LogPath, pqc.DefaultPolicy())
		event := "session_close_requested"
		if n == r {
			event = "circuit_closed"
		}
		if err != nil || len(log.Find(event)) != 1 || len(log.Find("node_stop")) != 1 {
			t.Fatal(n.Cfg.Name, event, err)
		}
	}
}

func TestShutdownBoundsBlockedAuditAndCancelsModel(t *testing.T) {
	renewalKeys(t, "service")
	n := startRenewalNode(t, Config{Name: "service", Role: "web"})
	stall := stalledAuditWrite{make(chan struct{}), make(chan struct{})}
	release := sync.OnceFunc(func() { close(stall.release) })
	defer release()
	n.observe("stall", stall)
	select {
	case <-stall.started:
	case <-time.After(time.Second):
		t.Fatal("audit writer did not block")
	}
	brain := &waitingBrain{started: make(chan struct{}), release: make(chan struct{})}
	n.Brain = brain
	modelDone := make(chan error, 1)
	go func() { _, err := n.answer("ready?", nil); modelDone <- err }()
	select {
	case <-brain.started:
	case <-time.After(time.Second):
		t.Fatal("model call did not start")
	}
	if !n.beginCircuit() {
		t.Fatal("circuit admission failed")
	}
	finishCircuit := sync.OnceFunc(n.circuits.Done)
	defer finishCircuit()
	closed := make(chan struct{})
	go func() { n.CloseWithResult(context.Canceled); close(closed) }()
	select {
	case err := <-modelDone:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("shutdown left the model running")
	}
	select {
	case <-closed:
	case <-time.After(3 * time.Second):
		t.Fatal("blocked audit prevented shutdown")
	}
	finishCircuit()
	release()
	select {
	case <-n.auditDone:
	case <-time.After(time.Second):
		t.Fatal("released writer did not finish closing")
	}
	log, err := evlog.Read(n.Cfg.LogPath, pqc.DefaultPolicy())
	if err != nil || len(log.Find("node_stop")) != 1 {
		t.Fatal("final event missing after writer recovered", err)
	}
}

func TestTaskSeedTimeoutAndDaemonRetry(t *testing.T) {
	renewalKeys(t, "client")
	path := filepath.Join(t.TempDir(), "params.json")
	if err := os.WriteFile(path, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, task := range []string{"question", ""} {
		n := startRenewalNode(t, Config{Name: "client", Role: "agent", Task: task, Brain: "stub",
			SeedEndpoint: "127.0.0.1:0", SeedName: "missing", ParamsPath: path})
		done := make(chan error, 1)
		go func() {
			if err := n.JoinNetwork(); err != nil {
				done <- err
				return
			}
			done <- n.waitForChain(80 * time.Millisecond)
		}()
		if task != "" {
			select {
			case err := <-done:
				if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), n.Cfg.SeedEndpoint) {
					t.Fatal("missing task startup diagnostic", err)
				}
			case <-time.After(time.Second):
				t.Fatal("task did not time out")
			}
		} else {
			select {
			case err := <-done:
				t.Fatal("daemon stopped retrying", err)
			case <-time.After(200 * time.Millisecond):
			}
			n.StopNetwork()
			if err := <-done; !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
		}
	}
}

// The service signs the nested handshake but omits Expires from svc.hello,
// as v0.1.0 does. Only the relay can see the parked socket's older expiry.
func TestRotatedRelayReportsSelectedParkedLegBeforePayment(t *testing.T) {
	renewalKeys(t, "relay", "service")
	wallet, payee := a7NewWallet(t, 73), a7NewWallet(t, 74)
	params := a7Params(map[string]uint64{wallet.addr.String(): 100 * chain.Coin})
	ch, err := chain.New(params)
	if err != nil {
		t.Fatal(err)
	}
	cid, payer := a7Open(t, ch, wallet, payee.addr, 2*chain.Coin, 400, "parked")
	for range Confirmations + 1 {
		a7Mine(t, ch)
	}
	chainServer := &a7ChainServer{}
	chainServer.cur.Store(ch)
	fixture := a7PayeeNode(t, chainServer, params, payee, t.TempDir())
	raw, err := json.Marshal(params)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "params.json")
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	r := startRenewalNode(t, Config{Name: "relay", Role: "relay", ParamsPath: path, DataDir: t.TempDir()})
	s := startRenewalNode(t, Config{Name: "service", Role: "agent", Capability: "qa.answer", Brain: "stub", ParamsPath: path, NAT: true})
	r.Wallet, r.chainRPC = fixture.Wallet, fixture.chainRPC
	_, st := ch.Tip()
	r.watched.Store(r.openKey(st.Channels[cid]), true)
	long := r.Identity()
	short, err := ident.NewSession(r.Keys.Root, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	card := *long.Card
	card.Cert = short.Cert.Encode()
	if err := card.SignWith(short); err != nil {
		t.Fatal(err)
	}
	r.DHT.SetIdentity(short, &card)
	go RunRelay(r)
	defer r.StopNetwork()
	id := short.ID()
	leg, err := netx.Dial(r.ln.Addr().String(), s.Identity().Session, &id, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer leg.Close()
	waitRenewal(t, time.Now().Add(time.Second), "parked socket", func() bool {
		return (&netx.Client{C: leg, Timeout: time.Second}).Call("relay.listen", nil, nil) == nil
	})
	service := s.Identity()
	if _, err := s.refreshIdentity(false, "relay:"+id.String()+"@"+r.ln.Addr().String()); err != nil {
		t.Fatal(err)
	}
	go func() {
		wake, err := leg.ReadRecord()
		if err != nil || string(wake) != "CIRCUIT" {
			return
		}
		inner, err := serveHandshake(leg, service.Session)
		if err != nil {
			return
		}
		netx.ServeRPC(inner, func(_ *ident.SessionCert, op string, _ json.RawMessage) (any, error) {
			if op != "svc.hello" {
				return nil, errors.New("unexpected legacy operation")
			}
			return map[string]any{"capabilities": service.Card.Capabilities}, nil
		})
	}()
	r.DHT.SetIdentity(long.Session, long.Card)
	me := a7Session(t, 75)
	n := &Node{DHT: dht.New(me, nil, nil)}
	outer, err := netx.Dial(r.ln.Addr().String(), me, &id, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer outer.Close()
	circuit, err := n.openPaidCircuit(outer, s.Identity().Card, service.Session.ID(), chain.Hash{}, cid)
	if err != nil {
		t.Fatal(err)
	}
	defer circuit.e2e.Close()
	if circuit.expires.Unix() != int64(short.Cert.NotAfter) || time.Until(circuit.e2e.Expires()) < 5*time.Minute {
		t.Fatal("incorrect hidden-leg deadline", circuit.expires, circuit.e2e.Expires())
	}
	_, _, err = paymentOnCircuit(circuit, 5*time.Minute, payer, func() (*paidCircuit, error) { return circuit, nil })
	if !errors.Is(err, errShortCircuit) || payer.Paid() != 0 {
		t.Fatal("short parked leg released a token", err, payer.Paid())
	}
}

func TestAuditIgnoresOldSpills(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.log")
	old := path + ".overflow-old"
	if err := os.WriteFile(old, []byte("{\"Kind\":\"tx_received\",\"Data\":null}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	renewalKeys(t, "site")
	n, err := Start(Config{Name: "site", Role: "web", Listen: "127.0.0.1:0", LogPath: path})
	if err != nil {
		t.Fatal(err)
	}
	n.observe("claim_confirmed", nil)
	n.Close()
	v, err := evlog.Read(path, pqc.DefaultPolicy())
	if err != nil || len(v.Find("tx_received")) != 0 || len(v.Find("claim_confirmed")) != 1 {
		t.Fatal("legacy spill replayed or fresh event lost", err)
	}
}

func TestChainSubmitAcknowledgesWithStalledAudit(t *testing.T) {
	renewalKeys(t, "seed")
	payer := a7NewWallet(t, 17)
	params := a7Params(map[string]uint64{payer.addr.String(): 100 * chain.Coin})
	path := filepath.Join(t.TempDir(), "params.json")
	raw, err := json.Marshal(params)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	n := startRenewalNode(t, Config{Name: "seed", Role: "chain", ParamsPath: path, ChainDump: filepath.Join(t.TempDir(), "chain.json")})
	var stop atomic.Bool
	done := make(chan error, 1)
	go func() { done <- RunChainNode(n, &stop) }()
	defer func() {
		stop.Store(true)
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	id := n.Identity().Session.ID()
	c, err := netx.Dial(n.ln.Addr().String(), a7Session(t, 18), &id, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	rpc := netx.Client{C: c, Timeout: time.Second}
	waitRenewal(t, time.Now().Add(2*time.Second), "chain ready", func() bool { return rpc.Call("chain.tip", nil, nil) == nil })
	stall := stalledAuditWrite{make(chan struct{}), make(chan struct{})}
	defer close(stall.release)
	n.observe("stall", stall)
	select {
	case <-stall.started:
	case <-time.After(time.Second):
		t.Fatal("writer did not stall")
	}
	for len(n.queue.events) < cap(n.queue.events) {
		n.observe("claim_confirmed", nil)
	}
	dest := chain.Address{23}
	tx := &chain.Tx{Type: chain.TxTransfer, To: &dest, Amount: 1, ChainID: params.ChainID, From: payer.addr, Suite: payer.s.Suite(), MaxFee: chain.Coin, Pub: payer.s.Public()}
	if err := tx.SignWith(payer.s); err != nil {
		t.Fatal(err)
	}
	var ack struct{ TxID chain.Hash }
	if err := rpc.Call("chain.submit", tx, &ack); err != nil || ack.TxID != tx.ID() {
		t.Fatal("submit acknowledgement", ack, err)
	}
	var status struct{ Pending bool }
	if err := rpc.Call("chain.tx_status", ack.TxID, &status); err != nil || !status.Pending {
		t.Fatal("same session did not remain responsive after acknowledgement", status, err)
	}
	waitRenewal(t, time.Now().Add(time.Second), "signed writer accounting for admitted transaction", func() bool { return n.queue.buckets["tx_received"].queueFull.Load() == 1 })
	if files, err := filepath.Glob(n.Cfg.LogPath + ".overflow-*"); err != nil || len(files) != 0 {
		t.Fatal("unexpected audit spill", files, err)
	}
}

func TestPaidQuestionSkipsLegacyRelay(t *testing.T) {
	renewalKeys(t, "payer", "service", "relay", "legacy", "seed")
	addr, err := WalletAddress("payer")
	if err != nil {
		t.Fatal(err)
	}
	params := a7Params(map[string]uint64{addr.String(): 100 * chain.Coin})
	c, err := chain.New(params)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "params.json")
	raw, err := json.Marshal(params)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	seed := startRenewalNode(t, Config{Name: "seed", Role: "chain", ParamsPath: path})
	var mine sync.Mutex
	seed.Handle("chain", (&node.ChainService{C: c, OnNewTx: func(*chain.Tx) {
		mine.Lock()
		defer mine.Unlock()
		for range Confirmations {
			a7Mine(t, c)
		}
	}}).Handle)
	start := func(name, role string) *Node {
		t.Helper()
		n := startRenewalNode(t, Config{Name: name, Role: role, Brain: "stub", Capability: "qa.answer",
			ParamsPath: path, DataDir: t.TempDir(), PricePerKiB: 1})
		id := seed.Identity().Session.ID()
		conn, err := netx.Dial(seed.Identity().Card.Endpoint, n.Identity().Session, &id, nil)
		if err != nil {
			t.Fatal(err)
		}
		n.chainRPC = &netx.Client{C: conn, Timeout: time.Second}
		n.Wallet = node.NewWallet(n.Keys.Wallet, n.chainRPC, params.ChainID)
		return n
	}
	payer, svc, upgraded := start("payer", "agent"), start("service", "agent"), start("relay", "relay")
	go RunServerAgent(svc)
	go RunRelay(upgraded)
	waitRenewal(t, time.Now().Add(time.Second), "relay and service handlers", func() bool {
		svc.mu.Lock()
		defer svc.mu.Unlock()
		upgraded.mu.Lock()
		defer upgraded.mu.Unlock()
		return svc.handlers["agent"] != nil && upgraded.relayHandler != nil
	})
	// The v0.1.0 ping returns just the signed relay card.
	legacy := startRenewalNode(t, Config{Name: "legacy", Role: "web"})
	oldCard := *legacy.Identity().Card
	oldCard.Role = "relay"
	if err := oldCard.SignWith(legacy.Identity().Session); err != nil {
		t.Fatal(err)
	}
	var probes, oldOpens atomic.Int32
	legacy.Handle("dht", func(*ident.SessionCert, string, json.RawMessage) (any, error) {
		probes.Add(1)
		return &oldCard, nil
	})
	legacy.Handle("relay", func(*ident.SessionCert, string, json.RawMessage) (any, error) {
		oldOpens.Add(1)
		return nil, errors.New("unexpected legacy relay operation")
	})
	var payees []chain.Address
	payer.Wallet.BeforeSubmit = func(tx *chain.Tx) error {
		if tx.Type == chain.TxChannelOpen {
			payees = append(payees, *tx.Payee)
		}
		return nil
	}
	q := SingleQuestion{Question: "What is a hash chain?", RelayDeposit: 1000}
	err = askDiscovered(t.Context(), payer, &q, []*ident.AgentCard{svc.Identity().Card}, []*ident.AgentCard{&oldCard, upgraded.Identity().Card})
	if err != nil || q.Answer == "" || q.Paid == 0 {
		t.Fatal("paid question", q.Answer, q.Paid, err)
	}
	if probes.Load() != 1 || oldOpens.Load() != 0 || len(payees) != 2 || payees[0] != svc.Wallet.Addr || payees[1] != upgraded.Wallet.Addr {
		t.Fatalf("legacy probes=%d opens=%d channel payees=%v", probes.Load(), oldOpens.Load(), payees)
	}
}

func TestStartServesPayloadWithUnwritableHistory(t *testing.T) {
	renewalKeys(t, "degraded", "publisher")
	cfg := Config{Name: "degraded", Role: "web", DataDir: t.TempDir()}
	first := startRenewalNode(t, cfg)
	publisher := startRenewalNode(t, Config{Name: "publisher", Role: "web"})
	card := publisher.Identity().Card
	author := publisher.Identity().Session.ID()
	key := dht.NodeKey(author)
	raw, err := json.Marshal(map[string]any{"Key": key, "Card": card})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := first.DHT.Handle(nil, "dht.store", raw); err != nil {
		t.Fatal(err)
	}
	first.Close()
	versions := filepath.Join(cfg.DataDir, "dht", "versions")
	slot := filepath.Join(versions, key.String()+"."+author.String()+".card")
	if err := os.Remove(slot); err != nil {
		t.Fatal(err)
	}
	// A directory at the temp path fails even under elevated test accounts.
	if err := os.Mkdir(slot+".tmp", 0700); err != nil {
		t.Fatal(err)
	}
	n := startRenewalNode(t, cfg)
	id := n.Identity().Session.ID()
	c, err := netx.Dial(n.ln.Addr().String(), a7Session(t, 19), &id, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	rpc := netx.Client{C: c, Timeout: time.Second}
	var out struct{ Values []*ident.AgentCard }
	if err := rpc.Call("dht.find_value", map[string]any{"Key": key}, &out); err != nil || len(out.Values) != 1 || out.Values[0].Seq != card.Seq {
		t.Fatal("lookup in degraded mode", err, out)
	}
	if _, err := os.Stat(slot); !os.IsNotExist(err) {
		t.Fatal("fixture allowed a history write", err)
	}
	if err := os.Remove(slot + ".tmp"); err != nil {
		t.Fatal(err)
	}
	waitRenewal(t, time.Now().Add(10*time.Second), "background repair without another STORE", func() bool { st, err := os.Stat(slot); return err == nil && st.Size() == 56 })
	n.Close()
	v, err := evlog.Read(n.Cfg.LogPath, pqc.DefaultPolicy())
	if err != nil || len(v.Find("dht_version_unavailable")) != 1 {
		t.Fatal("missing degradation report", err)
	}
}

type pausedAudit struct{ *evlog.Log }

func (w pausedAudit) Append(kind string, data any) error {
	if kind == "relay_payment_rejected" || kind == "wire" {
		return evlog.ErrLowDisk
	}
	return w.Log.Append(kind, data)
}

func TestAuditReportsDropsWhenSpaceReturns(t *testing.T) {
	path := filepath.Join(t.TempDir(), "node.log")
	l := evlog.New(path, "node", a7Session(t, 52))
	n := &Node{queue: newAuditQueue(), auditDone: make(chan struct{}), auditStop: make(chan string, 1)}
	for range 1000 {
		n.observe("relay_payment_rejected", nil)
	}
	n.queue.submit("wire", "wire_other", nil) // full FIFO drops this one before disk I/O
	n.auditStop <- "fixture"
	n.runAudit(pausedAudit{l})
	v, err := evlog.Read(path, pqc.DefaultPolicy())
	if err != nil {
		t.Fatal(err)
	}
	events := v.Find("audit_observations_dropped")
	if len(events) != 1 {
		t.Fatalf("drop summaries: %d", len(events))
	}
	var d auditDrops
	if err := json.Unmarshal(events[0].Data, &d); err != nil {
		t.Fatal(err)
	}
	if d.Count != 1001 || d.Required != 1000 || d.LowDisk != auditCapacity || d.Other != 1 || d.ByType["relay_payment_rejected"] != 1000 || d.ByType["wire"] != 1 {
		t.Fatalf("incorrect signed drop report: %+v", d)
	}
}
