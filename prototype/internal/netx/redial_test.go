package netx

import (
	"bytes"
	"encoding/json"
	"net"
	"sync"
	"testing"
	"time"

	"srn/internal/ident"
	"srn/internal/pqc"
	"srn/internal/transport"
)

func testSession(t *testing.T, b byte) *ident.Session {
	r, _ := ident.NewRoot(pqc.SigHybFast, bytes.Repeat([]byte{b}, 32))
	s, err := ident.NewSession(r, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// A long-lived client (relay, agent) whose session the server closed for idleness
// must recover on its next call when Redial is set (live testnet: a relay idle for
// more than IdleTimeout failed every circuit with "broken pipe").
func TestClientRedialAfterIdleTimeout(t *testing.T) {
	old := IdleTimeout
	IdleTimeout = 200 * time.Millisecond
	defer func() { IdleTimeout = old }()
	srv := testSession(t, 1)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	echo := func(_ *ident.SessionCert, op string, body json.RawMessage) (any, error) { return op, nil }
	// Server sessions read IdleTimeout; they must end before it is restored.
	var sessions sessionCount
	var clients []*Client
	defer func() {
		ln.Close()
		for _, c := range clients {
			c.C.Close()
		}
		sessions.waitZero()
	}()
	serve := func(c *transport.Conn) {
		sessions.add(1)
		defer sessions.add(-1)
		ServeRPC(c, echo)
	}
	go Serve(ln, srv, nil, serve)
	id := srv.ID()
	cli := testSession(t, 2)
	dial := func() (*transport.Conn, error) { return Dial(ln.Addr().String(), cli, &id, nil) }

	for _, redial := range []bool{false, true} {
		tc, err := dial()
		if err != nil {
			t.Fatal(err)
		}
		c := &Client{C: tc}
		clients = append(clients, c)
		if redial {
			c.Redial = dial
		}
		var out string
		if err := c.Call("ping", nil, &out); err != nil || out != "ping" {
			t.Fatalf("redial=%v first call: %v %q", redial, err, out)
		}
		time.Sleep(3 * IdleTimeout) // server drops the idle session
		err = c.Call("ping", nil, &out)
		if redial && (err != nil || out != "ping") {
			t.Fatalf("with Redial the call after an idle close must succeed: %v", err)
		}
		if !redial && err == nil {
			t.Fatal("control: without Redial the idle-closed session should fail")
		}
	}
}

// A7 Medium 2: a chain node that accepts a request and never answers must not
// hold a wallet call (or the calls queued behind it on the same client) past
// Client.Timeout, redial included.
func TestClientTimeoutBoundsSilentPeer(t *testing.T) {
	srv := testSession(t, 3)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	release := make(chan struct{})
	silent := func(_ *ident.SessionCert, op string, body json.RawMessage) (any, error) {
		<-release // never answers while the test runs
		return nil, nil
	}
	// Server sessions read the IdleTimeout global: they end before the test does.
	var sessions sessionCount
	defer func() { ln.Close(); close(release); sessions.waitZero() }()
	serve := func(c *transport.Conn) {
		sessions.add(1)
		defer sessions.add(-1)
		ServeRPC(c, silent)
	}
	go Serve(ln, srv, nil, serve)
	id := srv.ID()
	cli := testSession(t, 4)
	dial := func() (*transport.Conn, error) { return Dial(ln.Addr().String(), cli, &id, nil) }
	tc, err := dial()
	if err != nil {
		t.Fatal(err)
	}
	const timeout = 500 * time.Millisecond
	c := &Client{C: tc, Redial: dial, Timeout: timeout}
	start := time.Now()
	errs := make(chan error, 2)
	for i := 0; i < 2; i++ {
		go func() { errs <- c.Call("chain.account", nil, nil) }()
	}
	for i := 0; i < 2; i++ {
		select {
		case err := <-errs:
			if err == nil {
				t.Fatal("silent peer call succeeded")
			}
		case <-time.After(10 * timeout):
			t.Fatalf("call still pending after %v (timeout %v)", time.Since(start), timeout)
		}
	}
	if el := time.Since(start); el > 3*timeout {
		t.Fatalf("calls took %v, timeout %v", el, timeout)
	}
}

// sessionCount tracks live server sessions so a test can wait for them to end
// before it restores a package variable they read. A mutex, not a WaitGroup:
// a silent server never replies, so Add would have no happens-before edge to Wait.
type sessionCount struct {
	mu sync.Mutex
	n  int
}

func (s *sessionCount) add(d int) { s.mu.Lock(); s.n += d; s.mu.Unlock() }

func (s *sessionCount) waitZero() {
	for {
		s.mu.Lock()
		z := s.n == 0
		s.mu.Unlock()
		if z {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestRenewalExpiryBeforeRPCDispatch(t *testing.T) {
	peer := testSession(t, 41)
	root, err := ident.NewRoot(pqc.SigHybFast, bytes.Repeat([]byte{42}, 32))
	if err != nil {
		t.Fatal(err)
	}
	local, err := ident.NewSession(root, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	conn := make(chan *transport.Conn, 1)
	go func() { c, _ := transport.Server(b, local, transport.Options{}); conn <- c }()
	id := local.ID()
	c, err := transport.Client(a, peer, transport.Options{Expect: &id})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	server := <-conn
	if server == nil {
		t.Fatal("server handshake failed")
	}
	defer server.Close()
	time.Sleep(time.Until(server.Expires()))
	_, err = safeCall(func(*ident.SessionCert, string, json.RawMessage) (any, error) {
		t.Fatal("expired buffered request was dispatched")
		return nil, nil
	}, server, "test", nil)
	if err != ErrDropSession {
		t.Fatal(err)
	}
}
