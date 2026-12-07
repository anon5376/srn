package agent

import (
	"bytes"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"srn/internal/dht"
	"srn/internal/ident"
	"srn/internal/netx"
	"srn/internal/relay"
	"srn/internal/transport"
	"srn/internal/web"
)

func startWebRelay(t *testing.T, limits relay.WebLimits) *Node {
	t.Helper()
	params := filepath.Join(t.TempDir(), "params.json")
	if err := os.WriteFile(params, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	n := startRenewalNode(t, Config{Role: "relay", Name: "relay", DataDir: t.TempDir(), ParamsPath: params, FreeWeb: &limits})
	done := make(chan error, 1)
	go func() { done <- RunRelay(n) }()
	t.Cleanup(func() {
		n.StopNetwork()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	waitRenewal(t, time.Now().Add(time.Second), "relay handler", func() bool {
		n.mu.Lock()
		defer n.mu.Unlock()
		return n.relayHandler != nil
	})
	return n
}

func TestNATWebBridge(t *testing.T) {
	renewalKeys(t, "relay", "site")
	r := startWebRelay(t, relay.DefaultWebLimits())
	seed := r.Identity()
	dir := t.TempDir()
	page := "<p>" + strings.Repeat("home page ", 8000) + "</p>"
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte(page), 0600); err != nil {
		t.Fatal(err)
	}
	host := startRenewalNode(t, Config{Name: "site", Role: "web", WebDir: dir, NAT: true, AllowPrivateRelays: true, SeedID: seed.Session.ID().String(), SeedEndpoint: seed.Card.Endpoint})
	if host.ln != nil {
		t.Fatal("NAT site has an inbound listener")
	}
	if err := host.JoinNetwork(); err != nil {
		t.Fatal(err)
	}
	var stop atomic.Bool
	done := make(chan error, 1)
	go func() { done <- RunWeb(host, &stop) }()
	t.Cleanup(func() {
		stop.Store(true)
		host.StopNetwork()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	client, err := Connect(seed.Card.Endpoint, seed.Session.ID().String(), "", "")
	if err != nil {
		t.Fatal(err)
	}
	site := host.Identity().Session
	wantEP := "relay:" + seed.Session.ID().String() + "@" + seed.Card.Endpoint
	waitRenewal(t, time.Now().Add(8*time.Second), "NAT endpoint in the DHT", func() bool {
		ep, err := client.ResolveID(site.ID())
		return err == nil && ep == wantEP
	})
	fetch := func(allowPrivate bool) (int, http.Header, string) {
		t.Helper()
		p := &web.Proxy{Session: client.Session, Resolve: client.ResolveIDContext, AllowPrivate: allowPrivate}
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer ln.Close()
		go p.Serve(ln)
		c := http.Client{Timeout: 4 * time.Second}
		resp, err := c.Get("http://" + ln.Addr().String() + "/" + web.HostID(site.ID()) + "/")
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		return resp.StatusCode, resp.Header, string(body)
	}
	if code, _, body := fetch(false); code != 502 || !strings.Contains(body, "not a public Internet address") {
		t.Fatalf("private relay: %d %q", code, body)
	}
	// Consume more than the two original parked slots to exercise replenishment.
	for range 3 {
		waitRenewal(t, time.Now().Add(4*time.Second), "bridge response from the parked site", func() bool {
			code, h, body := fetch(true)
			if code == 502 && strings.Contains(body, "not parked") {
				return false
			}
			if code != 200 || body != page || h.Get(web.HdrVerifiedPeer) != web.HostID(site.ID()) {
				t.Fatalf("bridge: %d peer=%q body=%.120q", code, h.Get(web.HdrVerifiedPeer), body)
			}
			if _, err := web.VerifyContent(site.Cert, "/", 200, h.Get("Content-Type"), []byte(body), h.Get(web.HdrContentSig)); err != nil {
				t.Fatal(err)
			}
			return true
		})
	}
}

type webPeers struct {
	dial    func(*ident.Session) *transport.Conn
	card    func(*ident.Session) *ident.AgentCard
	park    func(*ident.Session, *ident.AgentCard) *transport.Conn
	open    func(ident.ID, string) *transport.Conn
	visitor *ident.Session
}

func newWebPeers(t *testing.T, l relay.WebLimits) webPeers {
	t.Helper()
	renewalKeys(t, "relay")
	r := startWebRelay(t, l)
	rid := r.Identity().Session.ID()
	ep := r.Identity().Card.Endpoint
	visitor := a7Session(t, 25)
	dial := func(s *ident.Session) *transport.Conn {
		t.Helper()
		c, err := netx.Dial(ep, s, &rid, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		return c
	}
	card := func(s *ident.Session) *ident.AgentCard {
		c := &ident.AgentCard{Cert: s.Cert.Encode(), Role: "web", Endpoint: "relay:" + rid.String() + "@" + ep, Expiry: uint64(time.Now().Add(time.Minute).Unix())}
		c.IDNonce = ident.SolveIDNonce(s.ID(), ident.IDPoWBits)
		if err := c.SignWith(s); err != nil {
			t.Fatal(err)
		}
		return c
	}
	park := func(s *ident.Session, c *ident.AgentCard) *transport.Conn {
		t.Helper()
		leg := dial(s)
		if err := (&netx.Client{C: leg, Timeout: time.Second}).Call("relay.listen", c, nil); err != nil {
			t.Fatal(err)
		}
		return leg
	}
	open := func(target ident.ID, want string) *transport.Conn {
		t.Helper()
		leg := dial(visitor)
		err := (&netx.Client{C: leg, Timeout: time.Second}).Call("relay.web", map[string]string{"target_id": target.String(), "target_endpoint": ep}, nil)
		if want == "" && err != nil || want != "" && (err == nil || err.Error() != want) {
			t.Fatalf("open: got %v, want %q", err, want)
		}
		return leg
	}
	return webPeers{dial, card, park, open, visitor}
}

func TestFreeWebAdmissionAndLimits(t *testing.T) {
	l := relay.DefaultWebLimits()
	l.PerSite, l.Total, l.Bytes, l.Rate, l.Idle = 1, 2, HandshakeBudget, 128<<10, 2*time.Second
	p := newWebPeers(t, l)
	first, second := a7Session(t, 26), a7Session(t, 27)
	unavailable := "relay: web site is not parked here"
	full := "relay: free web circuit limit reached"
	p.open(first.ID(), unavailable)
	p.park(first, nil) // ordinary parked peer, ineligible for free web circuits
	p.open(first.ID(), unavailable)
	tampered := p.card(first)
	tampered.Sig[0] ^= 1
	nonWeb := p.card(first)
	nonWeb.Role = "relay"
	if err := nonWeb.SignWith(first); err != nil {
		t.Fatal(err)
	}
	for _, c := range []*ident.AgentCard{p.card(second), tampered, nonWeb} {
		err := (&netx.Client{C: p.dial(first), Timeout: time.Second}).Call("relay.listen", c, nil)
		if err == nil || err.Error() != "relay: invalid parked web card" {
			t.Fatalf("accepted foreign or tampered web card: %v", err)
		}
	}
	siteLeg := p.park(first, p.card(first))
	visitorLeg := p.open(first.ID(), "")
	siteLeg.SetReadDeadline(time.Now().Add(time.Second))
	if rec, err := siteLeg.ReadRecord(); err != nil || string(rec) != "WEB" {
		t.Fatalf("wake: %q %v", rec, err)
	}
	p.open(first.ID(), full) // one site active, total still below two
	p.park(second, p.card(second))
	idleLeg := p.open(second.ID(), "")
	p.open(p.visitor.ID(), full) // no circuit for visitor, global cap is binding
	// Start both directions together: separate rate clocks deliver both
	// records in 375ms, while the shared clock needs at least 750ms.
	data := bytes.Repeat([]byte("x"), HandshakeBudget/2)
	start := time.Now()
	writes := make(chan error, 2)
	for _, c := range []*transport.Conn{siteLeg, visitorLeg} {
		go func() { writes <- c.WriteRecord(data) }()
	}
	for range 2 {
		if err := <-writes; err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []*transport.Conn{siteLeg, visitorLeg} {
		c.SetReadDeadline(time.Now().Add(time.Second))
		got, err := c.ReadRecord()
		if err != nil || !bytes.Equal(got, data) {
			t.Fatalf("forward: %d bytes, %v", len(got), err)
		}
	}
	if elapsed := time.Since(start); elapsed < 730*time.Millisecond {
		t.Fatalf("96 KiB at 128 KiB/s in %s", elapsed)
	}
	if err := visitorLeg.WriteRecord([]byte("!")); err != nil {
		t.Fatal(err)
	}
	expectClosed := func(c *transport.Conn, timeout time.Duration) {
		t.Helper()
		c.SetReadDeadline(time.Now().Add(timeout))
		if _, err := c.ReadRecord(); err == nil || os.IsTimeout(err) {
			t.Fatalf("expected relay to close the circuit: %v", err)
		}
	}
	expectClosed(siteLeg, time.Second)
	expectClosed(idleLeg, l.Idle+time.Second)
	// Both slots return after cap and idle shutdown.
	p.park(first, p.card(first))
	p.open(first.ID(), "")
}

func TestWebQuotePreservesBothParkedLegs(t *testing.T) {
	p := newWebPeers(t, relay.DefaultWebLimits())
	site := a7Session(t, 26)
	for range 2 {
		p.park(site, p.card(site))
	}
	rpc := &netx.Client{C: p.dial(p.visitor), Timeout: time.Second}
	for range 3 {
		if err := rpc.Call("relay.terms", termsQuery{Target: site.ID()}, nil); err == nil || err.Error() != "service unavailable" {
			t.Fatalf("web-only quote: %v", err)
		}
	}
	for range 2 {
		p.open(site.ID(), "")
	}
}

func TestWebConcurrentAdmission(t *testing.T) {
	l := relay.DefaultWebLimits()
	for _, limit := range []string{"slots", "site bytes", "global bytes"} {
		t.Run(limit, func(t *testing.T) {
			l := l
			switch limit {
			case "slots":
				l.PerSite = 1
			case "site bytes":
				l.SiteHourly = HandshakeBudget
			case "global bytes":
				l.GlobalHourly = HandshakeBudget
			}
			p := newWebPeers(t, l)
			site := a7Session(t, 26)
			p.open(site.ID(), "relay: web site is not parked here") // a failed wake refunds the reservation
			start := make(chan struct{})
			results := make(chan error, 4)
			for range cap(results) {
				p.park(site, p.card(site))
				rpc := &netx.Client{C: p.dial(p.visitor), Timeout: time.Second}
				go func() {
					<-start
					results <- rpc.Call("relay.web", map[string]string{"target_id": site.ID().String()}, nil)
				}()
			}
			close(start)
			admitted := 0
			for range cap(results) {
				if err := <-results; err == nil {
					admitted++
				} else if err.Error() != "relay: free web circuit limit reached" {
					t.Fatal(err)
				}
			}
			if admitted != 1 {
				t.Fatalf("admitted %d concurrent visitors with room for one", admitted)
			}
		})
	}
}

func TestWebHourlyAdmissionAndCutoff(t *testing.T) {
	l := relay.DefaultWebLimits()
	l.SiteHourly, l.GlobalHourly = 2*HandshakeBudget, 3*HandshakeBudget
	p := newWebPeers(t, l)
	first, second := a7Session(t, 26), a7Session(t, 27)
	type circuit struct{ peer, visitor *transport.Conn }
	connect := func(site *ident.Session) circuit {
		leg := p.park(site, p.card(site))
		c := p.open(site.ID(), "")
		leg.SetReadDeadline(time.Now().Add(time.Second))
		if rec, err := leg.ReadRecord(); err != nil || string(rec) != "WEB" {
			t.Fatalf("wake: %q %v", rec, err)
		}
		return circuit{leg, c}
	}
	send := func(src, dst *transport.Conn, record string, allow bool) {
		t.Helper()
		if err := src.WriteRecord([]byte(record)); err != nil {
			t.Fatal(err)
		}
		dst.SetReadDeadline(time.Now().Add(time.Second))
		got, err := dst.ReadRecord()
		if allow && (err != nil || string(got) != record) || !allow && (err == nil || os.IsTimeout(err)) {
			t.Fatalf("allow=%t received %q, %v", allow, got, err)
		}
	}
	a, b := connect(first), connect(first)
	c := connect(second)
	payload := strings.Repeat("a", HandshakeBudget/2)
	send(a.visitor, a.peer, payload, true)
	send(a.visitor, a.peer, payload, true)
	send(b.peer, b.visitor, payload, true)
	send(b.peer, b.visitor, payload, true)
	full := "relay: free web circuit limit reached"
	p.open(first.ID(), full)
	send(a.peer, a.visitor, "!", false) // site exhausted; global still has room
	send(c.peer, c.visitor, payload, true)
	send(c.peer, c.visitor, payload, true)
	p.open(p.visitor.ID(), full) // unrelated identity, only the global budget binds
	send(c.visitor, c.peer, "!", false)
}

func TestWebIdleRestartsOnReceipt(t *testing.T) {
	l := relay.DefaultWebLimits()
	l.Idle, l.Rate = 1500*time.Millisecond, 128<<10
	p := newWebPeers(t, l)
	site := a7Session(t, 26)
	leg := p.park(site, p.card(site))
	visitor := p.open(site.ID(), "")
	if rec, err := leg.ReadRecord(); err != nil || string(rec) != "WEB" {
		t.Fatalf("wake: %q %v", rec, err)
	}
	// Arrive before idle expires, but finish pacing after the original deadline.
	time.Sleep(1150 * time.Millisecond)
	data := bytes.Repeat([]byte("x"), 64<<10)
	if err := visitor.WriteRecord(data); err != nil {
		t.Fatal(err)
	}
	leg.SetReadDeadline(time.Now().Add(time.Second))
	if rec, err := leg.ReadRecord(); err != nil || !bytes.Equal(rec, data) {
		t.Fatalf("active circuit closed: %v", err)
	}
	leg.SetReadDeadline(time.Now().Add(l.Idle + time.Second))
	if _, err := leg.ReadRecord(); err == nil || os.IsTimeout(err) {
		t.Fatalf("idle circuit: %v", err)
	}
}

func TestNATWebRelaySelection(t *testing.T) {
	renewalKeys(t, "site", "relay", "legacy")
	legacy := startRenewalNode(t, Config{Name: "legacy", Role: "web"})
	site := startRenewalNode(t, Config{Name: "site", Role: "web", NAT: true})
	r := startWebRelay(t, relay.DefaultWebLimits())
	var legacyCalls atomic.Int32
	legacy.mu.Lock()
	legacy.relayHandler = func(_ *ident.Session, _ *transport.Conn, _ string, _ json.RawMessage) (any, error) {
		legacyCalls.Add(1)
		return "parked", nil
	}
	legacy.mu.Unlock()
	old := *legacy.Identity().Card
	old.Role = "relay"
	if err := old.SignWith(legacy.Identity().Session); err != nil {
		t.Fatal(err)
	}
	candidates := []*ident.AgentCard{&old, r.Identity().Card}
	var writes atomic.Int32
	site.obs = func(_, _ string, _ []byte) { writes.Add(1) }
	if leg, _, _, err := site.parkNAT(candidates); err == nil {
		leg.Close()
		t.Fatal("dialed a private relay")
	}
	if writes.Load() != 0 || legacyCalls.Load() != 0 {
		t.Fatal("host sent traffic to a private relay")
	}
	site.Cfg.AllowPrivateRelays = true
	pending := site.Identity().Card.Endpoint
	if leg, _, _, err := site.parkNAT(candidates[:1]); err == nil {
		leg.Close()
		t.Fatal("parked at legacy relay")
	}
	if legacyCalls.Load() != 1 || site.Identity().Card.Endpoint != pending {
		t.Fatal("unconfirmed endpoint or missing legacy handshake")
	}
	leg, chosen, rid, err := site.parkNAT(candidates)
	if err != nil {
		t.Fatal(err)
	}
	defer leg.Close()
	if legacyCalls.Load() != 2 || rid != r.Identity().Session.ID() || chosen.Endpoint != r.Identity().Card.Endpoint {
		t.Fatal("failed to select the compatible relay")
	}
}

// Capture the expiry of each accepted relay.listen card, before the first visitor
// can consume a leg. The real relay still owns validation, parking and teardown.
func watchWebParks(r *Node) <-chan uint64 {
	parks := make(chan uint64, 16)
	r.mu.Lock()
	handler := r.relayHandler
	r.relayHandler = func(s *ident.Session, c *transport.Conn, op string, body json.RawMessage) (any, error) {
		result, err := handler(s, c, op, body)
		if err == nil && op == "relay.listen" {
			card, err := netx.Decode[ident.AgentCard](body)
			if err == nil {
				parks <- card.Expiry
			}
		}
		return result, err
	}
	r.mu.Unlock()
	return parks
}

func TestNATWebReparksAfterExpiryAndRelayMove(t *testing.T) {
	renewalKeys(t, "seed", "relay", "site")
	seed := startRenewalNode(t, Config{Name: "seed", Role: "web"})
	advertise := func(r *Node) {
		r.DHT.AddContact(seed.Identity().Card)
		if r.DHT.Publish() == 0 {
			t.Fatal("relay card did not reach seed")
		}
	}
	r := startWebRelay(t, relay.DefaultWebLimits())
	parks := watchWebParks(r)
	advertise(r)
	host := startRenewalNode(t, Config{Name: "site", Role: "web", NAT: true, AllowPrivateRelays: true, cardLifetime: 4 * time.Second,
		SeedID: seed.Identity().Session.ID().String(), SeedEndpoint: seed.Identity().Card.Endpoint})
	if err := host.JoinNetwork(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- host.enableNAT(func(c *transport.Conn, _ ident.ID) { c.Close() }) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("initial parking timed out")
	}
	nextExpiry := func(ch <-chan uint64) uint64 {
		t.Helper()
		select {
		case exp := <-ch:
			return exp
		case <-time.After(7 * time.Second):
			t.Fatal("timed out waiting for web re-park")
			return 0
		}
	}
	first := nextExpiry(parks)
	nextExpiry(parks) // second initial leg
	if nextExpiry(parks) <= first {
		t.Fatal("replacement leg did not present a renewed card")
	}

	siteID := host.Identity().Session.ID()
	seedID := seed.Identity().Session.ID()
	conn, err := netx.Dial(seed.Identity().Card.Endpoint, a7Session(t, 27), &seedID, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	rpc := &netx.Client{C: conn, Timeout: time.Second}
	remote := func(endpoint string, after uint64) uint64 {
		t.Helper()
		var seq uint64
		waitRenewal(t, time.Now().Add(15*time.Second), "seed card for "+endpoint, func() bool {
			var rep struct{ Values []*ident.AgentCard }
			if err := rpc.Call("dht.find_value", map[string]any{"Key": dht.NodeKey(siteID)}, &rep); err != nil {
				t.Fatal(err)
			}
			for _, card := range rep.Values {
				if card.Endpoint == endpoint && card.Seq > after {
					seq = card.Seq
					return true
				}
			}
			return false
		})
		return seq
	}
	old := remote("relay:"+r.Identity().Session.ID().String()+"@"+r.Identity().Card.Endpoint, 0)
	r.StopNetwork()
	pending := remote("nat-pending", old)
	pending = remote("nat-pending", pending) // renewal during the outage

	replacement := startWebRelay(t, relay.DefaultWebLimits())
	advertise(replacement)
	remote("relay:"+replacement.Identity().Session.ID().String()+"@"+replacement.Identity().Card.Endpoint, pending)
}

func TestNATBackoffAfterShortParks(t *testing.T) {
	renewalKeys(t, "relay", "site")
	r := startWebRelay(t, relay.DefaultWebLimits())
	parks := make(chan time.Time, 8)
	r.mu.Lock()
	handler := r.relayHandler
	r.relayHandler = func(s *ident.Session, c *transport.Conn, op string, body json.RawMessage) (any, error) {
		if op != "relay.listen" {
			return handler(s, c, op, body)
		}
		return netx.Hijack{Reply: webParkedReply, Take: func(c *transport.Conn) {
			select {
			case parks <- time.Now():
			default:
			}
			c.Close()
		}}, nil
	}
	r.mu.Unlock()
	host := startRenewalNode(t, Config{Name: "site", Role: "web", NAT: true, AllowPrivateRelays: true})
	if err := host.DHT.AddContact(r.Identity().Card); err != nil {
		t.Fatal(err)
	}
	r.DHT.Publish()
	done := make(chan error, 1)
	go func() { done <- host.enableNAT(func(c *transport.Conn, _ ident.ID) { c.Close() }) }()
	defer func() { host.StopNetwork(); <-done }()
	timeout := time.After(25 * time.Second)
	var first time.Time
	for i := range 5 {
		select {
		case at := <-parks:
			if i == 0 {
				first = at
			}
			if i == 2 && at.Sub(first) < 750*time.Millisecond || i == 4 && at.Sub(first) < 2250*time.Millisecond {
				t.Fatalf("park %d after %s, retries did not back off", i+1, at.Sub(first))
			}
		case <-timeout:
			t.Fatal("timed out waiting for parking retry")
		}
	}
}
