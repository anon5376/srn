package web

import (
	"bufio"
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"srn/internal/dht"
	"srn/internal/ident"
	"srn/internal/names"
	"srn/internal/netx"
	"srn/internal/pqc"
	"srn/internal/transport"
)

func sess(t *testing.T, b byte) *ident.Session {
	r, _ := ident.NewRoot(pqc.SigHybFast, bytes.Repeat([]byte{b}, 32))
	s, err := ident.NewSession(r, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func server(t *testing.T, srvSess *ident.Session, dir string) string {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	srv := &Server{Dir: dir}
	go netx.Serve(ln, srvSess, nil, func(c *transport.Conn) { netx.ServeRPC(c, srv.Handle) })
	return ln.Addr().String()
}

func TestURLRoundTrip(t *testing.T) {
	s := sess(t, 1)
	u, err := ParseURL("srn://" + HostID(s.ID()) + "@1.2.3.4:47102/a/b?x=1")
	if err != nil || u.ID != s.ID() || u.Hint != "1.2.3.4:47102" || u.PathQ != "/a/b?x=1" {
		t.Fatalf("%v %+v", err, u)
	}
	if len(HostID(s.ID())) != 52 {
		t.Fatal("host id must fit a 63-char DNS label")
	}
	if _, err := ParseURL("https://example.com/"); err == nil {
		t.Fatal("non-srn URL accepted")
	}
}

func TestFetchVerifiesIdentityAndServes(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "index.html"), []byte("hello pq web"), 0o644)
	os.WriteFile(filepath.Join(filepath.Dir(dir), "secret.txt"), []byte("outside"), 0o644)
	srv := sess(t, 2)
	addr := server(t, srv, dir)
	me := sess(t, 3)
	r, err := Fetch(me, &URL{ID: srv.ID(), Hint: addr, PathQ: "/", HostName: "x.srn"}, nil)
	if err != nil || r.Code != 200 || string(r.Body) != "hello pq web" || r.PeerID != srv.ID() {
		t.Fatalf("fetch: %v %+v", err, r)
	}
	// Path traversal stays inside the site directory.
	r, err = Fetch(me, &URL{ID: srv.ID(), Hint: addr, PathQ: "/../secret.txt", HostName: "x.srn"}, nil)
	if err != nil || r.Code != 404 || strings.Contains(string(r.Body), "outside") {
		t.Fatalf("traversal: %v %+v", err, r)
	}
	// A different server at the same address: the pinned identity check fails (no impersonation).
	other := sess(t, 4)
	if _, err := Fetch(me, &URL{ID: other.ID(), Hint: addr, PathQ: "/", HostName: "x.srn"}, nil); err == nil {
		t.Fatal("fetch succeeded although the server is not the identity in the URL")
	}
}

// The bridge requires its token, strips bridge headers a site tries to forge,
// and adds the identity its pinned handshake verified.
func TestProxyTokenAndVerifiedHeader(t *testing.T) {
	up, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer up.Close()
	go func() {
		for {
			c, err := up.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				buf := make([]byte, 4096)
				c.Read(buf)
				io.WriteString(c, "HTTP/1.1 200 OK\r\nSrn-Verified-Peer: forged\r\nSrn-Bridge-Proof: forged\r\nContent-Length: 2\r\n\r\nok")
			}()
		}
	}()
	srvSess := sess(t, 5)
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	defer ln.Close()
	srv := &Server{Upstream: up.Addr().String()}
	go netx.Serve(ln, srvSess, nil, func(c *transport.Conn) { netx.ServeRPC(c, srv.Handle) })

	bridgeSession := sess(t, 6)
	p := &Proxy{Session: func() (*ident.Session, error) { return bridgeSession, nil }, Hints: map[ident.ID]string{srvSess.ID(): ln.Addr().String()}, Token: "s3cret"}
	pl, _ := net.Listen("tcp", "127.0.0.1:0")
	defer pl.Close()
	go p.Serve(pl)
	get := func(tok string) string {
		c, err := net.Dial("tcp", pl.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		fmt.Fprintf(c, "GET /%s/ HTTP/1.1\r\nHost: x\r\nSrn-Bridge-Token: %s\r\n\r\n", HostID(srvSess.ID()), tok)
		b, _ := io.ReadAll(c)
		return string(b)
	}
	if r := get("wrong"); !strings.HasPrefix(r, "HTTP/1.1 403") {
		t.Fatalf("bad token accepted: %q", r)
	}
	r := get("s3cret")
	if !strings.HasPrefix(r, "HTTP/1.1 200") || strings.Contains(r, "forged") || strings.Contains(r, HdrProof) ||
		!strings.Contains(r, "Srn-Verified-Peer: "+HostID(srvSess.ID())+"\r\n") || !strings.HasSuffix(r, "ok") {
		t.Fatalf("bridge response: %q", r)
	}

	// An ordinary browser uses the bridge as its HTTP proxy: proxy form, with the
	// token as the proxy Basic-auth password; it is asked for it with a 407.
	raw := func(req string) string {
		c, err := net.Dial("tcp", pl.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		io.WriteString(c, req)
		b, _ := io.ReadAll(c)
		return string(b)
	}
	proxyGet := func(auth string) string {
		return raw(fmt.Sprintf("GET http://%s.srn/ HTTP/1.1\r\nHost: %s.srn\r\n%s\r\n", HostID(srvSess.ID()), HostID(srvSess.ID()), auth))
	}
	basic := func(pass string) string {
		return "Proxy-Authorization: Basic " + base64.StdEncoding.EncodeToString([]byte("srn:"+pass)) + "\r\n"
	}
	if r := proxyGet(""); !strings.HasPrefix(r, "HTTP/1.1 407") || !strings.Contains(r, "Proxy-Authenticate: Basic") {
		t.Fatalf("no 407 challenge without auth: %q", r)
	}
	if r := proxyGet(basic("wrong")); !strings.HasPrefix(r, "HTTP/1.1 407") {
		t.Fatalf("wrong proxy password accepted: %q", r)
	}
	if r := proxyGet(basic("s3cret")); !strings.HasPrefix(r, "HTTP/1.1 200") || !strings.HasSuffix(r, "ok") {
		t.Fatalf("proxy password refused: %q", r)
	}
	// The PAC file is public and routes only *.srn through the bridge.
	if r := raw("GET /proxy.pac HTTP/1.1\r\nHost: x\r\n\r\n"); !strings.HasPrefix(r, "HTTP/1.1 200") ||
		!strings.Contains(r, `dnsDomainIs(host, ".srn")`) || !strings.Contains(r, "PROXY "+pl.Addr().String()) {
		t.Fatalf("pac: %q", r)
	}
}

func TestParseURLRejectsInjection(t *testing.T) {
	id := HostID(sess(t, 7).ID())
	for _, bad := range []string{
		"srn://" + id + "/a\r\nX: y",
		"srn://" + id + "/a b",
		"srn://" + id + "/\x00",
		"srn://" + id + "/é",
		"srn://" + id + "@host/",
		"srn://" + id + "@h\r\n:1/",
	} {
		if _, err := ParseURL(bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	u, err := ParseURL("srn://" + id + "?q=1#frag")
	if err != nil || u.PathQ != "/?q=1" {
		t.Fatalf("query without path: %v %+v", err, u)
	}
	// URLs built by hand are checked again by Fetch.
	if _, err := Fetch(sess(t, 8), &URL{ID: sess(t, 7).ID(), Hint: "127.0.0.1:1", PathQ: "/a\r\nX: y", HostName: "x.srn"}, nil); err == nil || !strings.Contains(err.Error(), "invalid path") {
		t.Fatalf("Fetch sent a CRLF path: %v", err)
	}
}

func TestPublicEndpoint(t *testing.T) {
	for _, ep := range []string{"127.0.0.1:1", "[::1]:1", "10.0.0.1:1", "192.168.1.1:1", "169.254.169.254:80", "100.100.1.1:1",
		"0.0.0.0:1", "[::ffff:127.0.0.1]:1", "[fe80::1]:1", "[fd00::1]:1", "[64:ff9b::a00:1]:1", "localhost:1"} {
		if got, err := publicEndpoint(ep); err == nil {
			t.Errorf("%s allowed as %s", ep, got)
		}
	}
	if got, err := publicEndpoint("129.203.158.81:47100"); err != nil || got != "129.203.158.81:47100" {
		t.Fatalf("public address refused: %v", err)
	}
}

// Symlinks that stay inside the site work; any that leave it (file or directory) do not.
func TestServerSymlinksConfined(t *testing.T) {
	root := t.TempDir()
	site := filepath.Join(root, "site")
	os.MkdirAll(filepath.Join(site, "sub"), 0o755)
	os.WriteFile(filepath.Join(site, "sub", "a.txt"), []byte("inside"), 0o644)
	os.WriteFile(filepath.Join(root, "secret.txt"), []byte("outside"), 0o644)
	os.Symlink("sub/a.txt", filepath.Join(site, "in.txt")) // relative; os.Root refuses absolute links
	os.Symlink(root, filepath.Join(site, "updir"))
	os.Symlink("../secret.txt", filepath.Join(site, "rel.txt"))
	s := &Server{Dir: site}
	if b, _, code := s.file("/in.txt"); code != 200 || string(b) != "inside" {
		t.Fatalf("inside symlink: %d %q", code, b)
	}
	for _, p := range []string{"/updir/secret.txt", "/rel.txt", "/../secret.txt", "/%2e%2e/secret.txt"} {
		if b, _, code := s.file(p); code == 200 || strings.Contains(string(b), "outside") {
			t.Errorf("%s escaped: %d %q", p, code, b)
		}
	}
	if _, _, code := (&Server{}).file("/etc/hosts"); code != 404 {
		t.Fatalf("empty Dir served a host file: %d", code)
	}
}

// upstreamOnce runs a raw upstream that records each request and answers with resp.
func upstreamOnce(t *testing.T, resp string) (string, chan string) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	got := make(chan string, 8)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				c.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
				b, _ := io.ReadAll(c)
				got <- string(b)
				io.WriteString(c, resp)
			}()
		}
	}()
	return ln.Addr().String(), got
}

func bridge(t *testing.T, upstream string) (proxyAddr string, srvID ident.ID) {
	srvSess := sess(t, 9)
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	t.Cleanup(func() { ln.Close() })
	srv := &Server{Upstream: upstream, HostName: HostID(srvSess.ID()) + ".srn"}
	go netx.Serve(ln, srvSess, nil, func(c *transport.Conn) { netx.ServeRPC(c, srv.Handle) })
	p := &Proxy{Me: sess(t, 10), Hints: map[ident.ID]string{srvSess.ID(): ln.Addr().String()}}
	pl, _ := net.Listen("tcp", "127.0.0.1:0")
	t.Cleanup(func() { pl.Close() })
	go p.Serve(pl)
	return pl.Addr().String(), srvSess.ID()
}

func rawExchange(t *testing.T, addr, req string) string {
	c, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(5 * time.Second))
	io.WriteString(c, req)
	b, _ := io.ReadAll(c)
	return string(b)
}

func TestBridgeDirectoryLookup(t *testing.T) {
	listen := func() net.Listener {
		t.Helper()
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { ln.Close() })
		return ln
	}
	node := dht.New(sess(t, 1), &ident.AgentCard{}, nil)
	var peers []net.Listener
	for i := byte(2); i <= 3; i++ {
		ln, peer := listen(), sess(t, i)
		card := &ident.AgentCard{Cert: peer.Cert.Encode(), Role: "relay", Endpoint: ln.Addr().String(),
			IDNonce: ident.SolveIDNonce(peer.ID(), ident.IDPoWBits), Expiry: uint64(time.Now().Add(time.Hour).Unix())}
		if err := card.SignWith(peer); err != nil {
			t.Fatal(err)
		}
		if err := node.AddContact(card); err != nil {
			t.Fatal(err)
		}
		dir := dht.New(peer, card, nil)
		go netx.Serve(ln, peer, nil, func(c *transport.Conn) { netx.ServeRPC(c, dir.Handle) })
		peers = append(peers, ln)
	}
	resolver := &names.Resolver{LookupContext: node.FindNameContext, Chain: func(string) (*names.ChainEntry, error) {
		return &names.ChainEntry{Active: true, KeyPub: []byte("registered owner")}, nil
	}}
	bridge := listen()
	proxy := &Proxy{ResolveName: resolver.ResolveContext}
	go proxy.Serve(bridge)
	for i, want := range []string{"name_no_record", "name_no_record", "name_lookup_failed"} {
		if i > 0 {
			peers[i-1].Close()
		}
		resp := rawExchange(t, bridge.Addr().String(), "GET /post/ HTTP/1.1\r\nHost: x\r\n\r\n")
		if !strings.HasPrefix(resp, "HTTP/1.1 502 ") || !strings.Contains(resp, "\r\nSrn-Error: "+want+"\r\n") {
			t.Errorf("%d unreachable peers: want %s, got %q", i, want, resp)
		}
	}
}

func TestBridgeErrorCodes(t *testing.T) {
	id := ident.ID{1}
	for _, tc := range []struct {
		want           string
		nameErr        error
		recordEndpoint string
		dhtEndpoint    string
	}{
		{want: "name_lookup_disabled"},
		{want: "name_not_found_chain", nameErr: names.ErrNotFound},
		{want: "name_no_record", nameErr: fmt.Errorf("%w: %w", names.ErrNotFound, names.ErrNoRecord)},
		{want: "name_unverified", nameErr: names.ErrUnverifiable},
		{want: "timeout", nameErr: context.DeadlineExceeded},
		{want: "site_private_address", dhtEndpoint: "10.0.0.1:80"},
		{want: "site_private_address", recordEndpoint: "127.0.0.1:80"},
		{want: "site_unreachable", dhtEndpoint: "invalid-endpoint"},
	} {
		t.Run(tc.want, func(t *testing.T) {
			p := &Proxy{}
			if tc.want != "name_lookup_disabled" {
				p.ResolveName = func(context.Context, string) (*names.Resolution, error) {
					if tc.nameErr != nil {
						return nil, tc.nameErr
					}
					record := &names.Resolution{Verified: true, ServerID: id}
					if tc.recordEndpoint != "" {
						record.Endpoints = []string{tc.recordEndpoint}
					}
					return record, nil
				}
			}
			p.Resolve = func(context.Context, ident.ID) (string, error) { return tc.dhtEndpoint, nil }
			server, client := net.Pipe()
			defer client.Close()
			client.SetDeadline(time.Now().Add(2 * time.Second))
			go p.handle(server)
			io.WriteString(client, "HEAD /post/ HTTP/1.1\r\nHost: x\r\n\r\n")
			b, err := io.ReadAll(client)
			if err != nil || !bytes.HasPrefix(b, []byte("HTTP/1.1 502 ")) ||
				!bytes.Contains(b, []byte("\r\nSrn-Error: "+tc.want+"\r\n")) || !bytes.HasSuffix(b, []byte("\r\n\r\n")) {
				t.Fatalf("got %q, %v", b, err)
			}
		})
	}
}

// A site cannot split one response into two (a keep-alive response followed by
// a forged one) or sneak a bridge header in with a trailing space.
func TestProxyResponseFraming(t *testing.T) {
	up, _ := upstreamOnce(t, "HTTP/1.1 200 OK\r\nContent-Length: 2\r\nSrn-Error: forged\r\nConnection: keep-alive\r\n\r\nok"+
		"HTTP/1.1 200 OK\r\nSrn-Verified-Peer: forged\r\nContent-Length: 6\r\n\r\nforged")
	pa, id := bridge(t, up)
	r := rawExchange(t, pa, "GET /"+HostID(id)+"/ HTTP/1.1\r\nHost: x\r\n\r\n")
	if !strings.HasSuffix(r, "\r\n\r\nok") || strings.Contains(r, "forged") || strings.Contains(r, "keep-alive") || !strings.Contains(r, "Connection: close\r\n") {
		t.Fatalf("split response passed through: %q", r)
	}
	up2, _ := upstreamOnce(t, "HTTP/1.1 200 OK\r\nSrn-Verified-Peer : forged\r\nContent-Length: 2\r\n\r\nok")
	pa2, id2 := bridge(t, up2)
	r = rawExchange(t, pa2, "GET /"+HostID(id2)+"/ HTTP/1.1\r\nHost: x\r\n\r\n")
	if strings.Contains(r, "forged") || strings.Contains(r, HdrVerifiedPeer) {
		t.Fatalf("whitespace header name passed through: %q", r)
	}
}

// A POST body goes through exactly; a request pipelined after it never leaves
// the bridge; Host and client-identity headers come from the server, not the
// client; chunked responses are decoded and re-chunked.
func TestProxyPostAndChunked(t *testing.T) {
	up, got := upstreamOnce(t, "HTTP/1.1 201 Created\r\nTransfer-Encoding: chunked\r\n\r\n3\r\nabc\r\n2;x=y\r\nde\r\n0\r\nT: v\r\n\r\n")
	pa, id := bridge(t, up)
	r := rawExchange(t, pa, "POST /"+HostID(id)+"/form HTTP/1.1\r\nHost: localhost\r\nContent-Length: 5\r\nSrn-Client: spoofed\r\nX-Forwarded-For: 127.0.0.1\r\n\r\nhello"+
		"GET /"+HostID(id)+"/second HTTP/1.1\r\nAuthorization: Bearer leak\r\n\r\n")
	seen := <-got
	if !strings.HasPrefix(seen, "POST /form HTTP/1.1\r\nHost: "+HostID(id)+".srn\r\n") || !strings.HasSuffix(seen, "\r\n\r\nhello") ||
		strings.Contains(seen, "leak") || strings.Contains(seen, "spoofed") || strings.Contains(seen, "X-Forwarded-For") ||
		!strings.Contains(seen, "Srn-Client: "+sess(t, 10).ID().String()+"\r\n") {
		t.Fatalf("upstream saw: %q", seen)
	}
	if !strings.HasPrefix(r, "HTTP/1.1 201 Created\r\n") || !strings.Contains(r, "Transfer-Encoding: chunked\r\n") ||
		!strings.HasSuffix(r, "\r\n\r\n3\r\nabc\r\n2\r\nde\r\n0\r\n\r\n") {
		t.Fatalf("chunked relay: %q", r)
	}
}

func TestFetchFraming(t *testing.T) {
	srvSess, me := sess(t, 11), sess(t, 12)
	serve := func(resp string) string {
		up, _ := upstreamOnce(t, resp)
		ln, _ := net.Listen("tcp", "127.0.0.1:0")
		t.Cleanup(func() { ln.Close() })
		srv := &Server{Upstream: up}
		go netx.Serve(ln, srvSess, nil, func(c *transport.Conn) { netx.ServeRPC(c, srv.Handle) })
		return ln.Addr().String()
	}
	get := func(addr string) (*Response, error) {
		return Fetch(me, &URL{ID: srvSess.ID(), Hint: addr, PathQ: "/", HostName: "x.srn"}, nil)
	}
	r, err := get(serve("HTTP/1.1 100 Continue\r\n\r\nHTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n5\r\nhello\r\n0\r\n\r\n"))
	if err != nil || r.Code != 200 || string(r.Body) != "hello" {
		t.Fatalf("chunked: %v %+v", err, r)
	}
	for _, bad := range []string{
		"HTTP/1.1 200 OK\r\nContent-Length: 2\r\nTransfer-Encoding: chunked\r\n\r\nok",
		"HTTP/1.1 200 OK\r\nContent-Length: 2\r\nContent-Length: 3\r\n\r\nok",
		"HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n5\r\nhel",
		"HTTP/1.1 200 OK\r\nContent-Length: -1\r\n\r\nok",
		"HTTP/1.1 101 Switching Protocols\r\n\r\n",
		"HTTP/1.1 2000 OK\r\n\r\n",
	} {
		if r, err := get(serve(bad)); err == nil {
			t.Errorf("accepted %q: %+v", bad, r)
		}
	}
}

func TestParseURLNames(t *testing.T) {
	u, err := ParseURL("srn://notes.alice/a?b=1#frag")
	if err != nil || u.Name != "notes.alice" || u.PathQ != "/a?b=1" || u.ID != (ident.ID{}) || u.String() != "srn://notes.alice/a?b=1" {
		t.Fatalf("%v %+v", err, u)
	}
	for _, bad := range []string{"srn://alice@1.2.3.4:5/", "srn://alice.srn/", "srn://Alice/", "srn://a_b/", "srn://a..b/"} {
		if _, err := ParseURL(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	if _, err := FetchResolved(sess(t, 9), u, nil, nil); err == nil {
		t.Error("name fetched without a name resolver")
	}
}

// The bridge refuses .self hosts (browser-internal pages) in path and proxy
// form with a clear error and never hands them to the name resolver.
func TestBridgeRefusesSelfHosts(t *testing.T) {
	var asked []string
	p := &Proxy{Me: sess(t, 11), ResolveName: func(_ context.Context, name string) (*names.Resolution, error) {
		asked = append(asked, name)
		return nil, names.ErrNotFound
	}}
	pl, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pl.Close() })
	go p.Serve(pl)
	for _, target := range []string{"/settings.self/", "/self/", "/about.self/x?y=1",
		"http://wallet.self.srn/", "http://Keys.SELF.srn/", "http://log.self/"} {
		r := rawExchange(t, pl.Addr().String(), "GET "+target+" HTTP/1.1\r\nHost: x\r\n\r\n")
		if !strings.HasPrefix(r, "HTTP/1.1 400") || !strings.Contains(r, "browser-internal .self tier") {
			t.Errorf("GET %s: %q", target, r)
		}
	}
	if len(asked) != 0 {
		t.Fatalf("bridge resolved .self names over the network: %v", asked)
	}
	// Control: an ordinary name does reach the resolver.
	if r := rawExchange(t, pl.Addr().String(), "GET /notes.alice/ HTTP/1.1\r\nHost: x\r\n\r\n"); !strings.HasPrefix(r, "HTTP/1.1 502") || len(asked) != 1 {
		t.Fatalf("ordinary name: %q, asked %v", r, asked)
	}
	for _, u := range []string{"srn://settings.self/", "srn://self/", "srn://wallet.self.srn/"} {
		if _, err := ParseURL(u); err != errSelfHost {
			t.Errorf("ParseURL(%q): got %v, want the .self refusal", u, err)
		}
	}
}

func testMAC(key []byte, text string) []byte {
	mac := hmac.New(sha256.New, key)
	io.WriteString(mac, text)
	return mac.Sum(nil)
}

const testChallengeToken = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func (p *Proxy) handle(c net.Conn) {
	p.exchange(c, time.Now().Add(preAuthTimeout), signedDeadline, func() {})
}

func testBridgeChallenge(t *testing.T, c net.Conn, token, client string) (server, confirm string) {
	t.Helper()
	c.SetDeadline(time.Now().Add(5 * time.Second))
	fmt.Fprintf(c, "SRNAUTH1 %s\r\n", client)
	line, err := bufio.NewReader(c).ReadString('\n')
	parts := strings.Split(strings.TrimSuffix(line, "\r\n"), " ")
	if err != nil || len(parts) != 3 || parts[0] != "SRNAUTH2" || len(parts[1]) != 32 {
		t.Fatal("invalid challenge")
	}
	server = parts[1]
	serverKey := testMAC([]byte(token), "srn-bridge server v1")
	if parts[2] != fmt.Sprintf("%x", testMAC(serverKey, "s"+client+server)) {
		t.Fatal("invalid server proof")
	}
	clientKey := testMAC([]byte(token), "srn-bridge client v1")
	return server, fmt.Sprintf("SRNAUTH3 %x\r\n", testMAC(clientKey, "c"+server+client))
}

func TestBridgeRejectsBadOrReplayedClientBeforeHTTP(t *testing.T) {
	const token = testChallengeToken
	client := strings.Repeat("ab", 16)
	proxy := &Proxy{Token: token}
	open := func() net.Conn {
		c, server := net.Pipe()
		go proxy.handle(server)
		t.Cleanup(func() { c.Close() })
		return c
	}
	first := open()
	s1, original := testBridgeChallenge(t, first, token, client)
	first.Close()
	for _, response := range []string{"SRNAUTH3 " + strings.Repeat("0", 64) + "\r\n", original} {
		c := open()
		s2, _ := testBridgeChallenge(t, c, token, client)
		if s1 == s2 {
			t.Fatal("server repeated nonce")
		}
		// net.Pipe.Write counts bytes the proxy actually read from the socket.
		n, err := io.WriteString(c, response+"GET /private HTTP/1.1\r\n\r\n")
		if n != len(response) || err != io.ErrClosedPipe {
			t.Fatalf("read %d bytes before rejection: %v", n, err)
		}
	}
}

func TestProxyExpectedPeerAndProof(t *testing.T) {
	up, received := upstreamOnce(t, "HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n2\r\nok\r\n0\r\n\r\n")
	srvSession := sess(t, 12)
	id := HostID(srvSession.ID())
	peerListener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer peerListener.Close()
	srv := &Server{Upstream: up}
	go netx.Serve(peerListener, srvSession, nil, func(c *transport.Conn) { netx.ServeRPC(c, srv.Handle) })
	const token = testChallengeToken
	p := &Proxy{Me: sess(t, 13), Token: token, Hints: map[ident.ID]string{srvSession.ID(): peerListener.Addr().String()},
		ResolveName: func(_ context.Context, name string) (*names.Resolution, error) {
			return &names.Resolution{Name: name, ServerID: srvSession.ID(), Verified: true}, nil
		}}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go p.Serve(ln)
	client := strings.Repeat("ab", 16)
	send := func(expected string, code int, body string) string {
		c, err := net.Dial("tcp", ln.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		server, confirm := testBridgeChallenge(t, c, token, client)
		fmt.Fprintf(c, "%sPOST /post/ HTTP/1.1\r\nHost: x\r\n%s: %s\r\nContent-Length: 3\r\n\r\nabc", confirm, HdrExpectPeer, expected)
		response, err := io.ReadAll(c)
		if err != nil {
			t.Fatal(err)
		}
		digest := fmt.Sprintf("%x", sha256.Sum256([]byte(body)))
		key := testMAC([]byte(token), "srn-bridge server v1")
		proof := testMAC(key, fmt.Sprintf("r%s%s%d%spost%s", server, client, code, id, digest))
		if !bytes.Contains(response, []byte(fmt.Sprintf("%s: %x\r\n", HdrProof, proof))) ||
			!bytes.Contains(response, []byte(HdrDigest+": "+digest+"\r\n")) ||
			!bytes.HasSuffix(response, []byte("\r\n\r\n"+body)) {
			t.Fatal("response proof, digest or body mismatch")
		}
		return string(response)
	}
	if response := send(HostID(p.Me.ID()), 412, ""); !strings.HasPrefix(response, "HTTP/1.1 412") || !strings.Contains(response, HdrVerifiedName+": post\r\n") {
		t.Fatal("changed peer was not refused with authenticated identity")
	}
	// web.open establishes a transport session. Zero HTTP bytes, including
	// the request line and the upload, may arrive on that session.
	select {
	case got := <-received:
		if got != "" {
			t.Fatal("changed peer received HTTP bytes")
		}
	case <-time.After(time.Second):
		t.Fatal("upstream did not close the refused session")
	}
	if response := send(id, 200, "ok"); !strings.HasPrefix(response, "HTTP/1.1 200") {
		t.Fatal("matching peer or nonce proof failed")
	}
	select {
	case got := <-received:
		if !strings.HasSuffix(got, "\r\n\r\nabc") || strings.Contains(got, "Srn-Bridge-") || strings.Contains(got, HdrExpectPeer) {
			t.Fatal("unexpected upstream request or bridge header disclosure")
		}
	case <-time.After(time.Second):
		t.Fatal("matching peer never received upload")
	}
}

func TestSignedResponsesIndependentOfSlowSite(t *testing.T) {
	up, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer up.Close()
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		for {
			c, err := up.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				if _, _, err := newHeadReader(c).readHead(); err != nil {
					return
				}
				io.WriteString(c, "HTTP/1.1 200 OK\r\nContent-Length: 67108864\r\n\r\nx")
				tick := time.NewTicker(20 * time.Millisecond)
				defer tick.Stop()
				for {
					select {
					case <-stop:
						return
					case <-tick.C:
						if _, err := io.WriteString(c, "x"); err != nil {
							return
						}
					}
				}
			}()
		}
	}()
	slow := sess(t, 21)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	srv := Server{Upstream: up.Addr().String()}
	go netx.Serve(l, slow, nil, func(c *transport.Conn) { netx.ServeRPC(c, srv.Handle) })
	fast := sess(t, 22)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte("fast"), 0600); err != nil {
		t.Fatal(err)
	}
	p := &Proxy{Me: sess(t, 23), Token: testChallengeToken, Hints: map[ident.ID]string{slow.ID(): l.Addr().String(), fast.ID(): server(t, fast, dir)}}
	open := func(id ident.ID) net.Conn {
		client, server := net.Pipe()
		go p.handle(server)
		t.Cleanup(func() { client.Close() })
		_, confirm := testBridgeChallenge(t, client, p.Token, strings.Repeat("ac", 16))
		fmt.Fprintf(client, "%sGET /%s/ HTTP/1.1\r\nHost: test\r\n\r\n", confirm, HostID(id))
		return client
	}
	open(slow.ID())
	open(slow.ID())
	until := time.Now().Add(3 * time.Second)
	for signedBytes.Load() < 2*signedBlockSize && time.Now().Before(until) {
		time.Sleep(time.Millisecond)
	}
	if n := signedBytes.Load(); n != 2*signedBlockSize {
		t.Fatalf("slow responses reserved %d bytes", n)
	}
	c := open(fast.ID())
	response, err := io.ReadAll(c)
	if err != nil || !bytes.Contains(response, []byte(HdrProof+": ")) || !bytes.HasSuffix(response, []byte("\r\n\r\nfast")) {
		t.Fatalf("independent signed response failed: %v", err)
	}
}

func TestSignedLocalFailure(t *testing.T) {
	p := &Proxy{Token: testChallengeToken}
	c, server := net.Pipe()
	defer c.Close()
	go p.handle(server)
	client := strings.Repeat("ac", 16)
	s, confirm := testBridgeChallenge(t, c, p.Token, client)
	fmt.Fprintf(c, "%sGET /unknown/ HTTP/1.1\r\nHost: test\r\n\r\n", confirm)
	res, err := io.ReadAll(c)
	if err != nil {
		t.Fatal(err)
	}
	head, body, ok := bytes.Cut(res, []byte("\r\n\r\n"))
	digest := fmt.Sprintf("%x", sha256.Sum256(body))
	key := testMAC([]byte(p.Token), "srn-bridge server v1")
	proof := testMAC(key, "r"+s+client+"502"+digest)
	if !ok || !bytes.HasPrefix(head, []byte("HTTP/1.1 502")) || bytes.Contains(head, []byte("Srn-Verified-")) ||
		!bytes.Contains(head, []byte(fmt.Sprintf("%s: %x\r\n", HdrProof, proof))) {
		t.Fatal("incorrect proof for bridge-local error")
	}
}

func TestPreAuthDeadlineIncludesLegacyHeadAndFinalProof(t *testing.T) {
	for _, signed := range []bool{true, false} {
		p := &Proxy{Token: testChallengeToken}
		client, server := net.Pipe()
		const budget = 180 * time.Millisecond
		end := time.Now().Add(budget)
		go p.exchange(server, end, signedDeadline, func() {})
		var incomplete string
		if signed {
			_, incomplete = testBridgeChallenge(t, client, p.Token, strings.Repeat("ab", 16))
		} else {
			io.WriteString(client, "GET / HTTP/1.1\r\n")
			incomplete = "Example: " + strings.Repeat("x", 64)
		}
		// Progress every 10 ms while both client and test allow substantially longer.
		client.SetDeadline(end.Add(time.Second))
		for _, b := range []byte(incomplete) {
			if _, err := client.Write([]byte{b}); err != nil {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		var one [1]byte
		_, err := client.Read(one[:])
		client.Close()
		if err != io.EOF || time.Now().After(end.Add(250*time.Millisecond)) {
			t.Fatalf("signed=%v: deadline did not close the pending socket: %v", signed, err)
		}
	}
}

func TestPendingAuthEvictsOldest(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	p := Proxy{Token: testChallengeToken}
	go p.Serve(ln)
	pending := make([]net.Conn, 0, maxPreAuth)
	for i := 0; i < maxPreAuth; i++ {
		c, err := net.Dial("tcp", ln.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		pending = append(pending, c)
	}
	received := rawExchange(t, ln.Addr().String(), "GET / HTTP/1.1\r\nHost: x\r\nSrn-Bridge-Token: "+testChallengeToken+"\r\n\r\n")
	if !strings.HasPrefix(received, "HTTP/1.1 200") {
		t.Fatal("new authorized request did not get a slot")
	}
	pending[0].SetReadDeadline(time.Now().Add(time.Second))
	var b [1]byte
	if _, err := pending[0].Read(b[:]); err != io.EOF {
		t.Fatalf("oldest pending socket: %v", err)
	}
}

func TestLegacyTokenCannotRequestChallenge(t *testing.T) {
	for _, token := range []string{strings.Repeat("a", 32), strings.Repeat("A", 64), "manual"} {
		p := Proxy{Token: token}
		c, s := net.Pipe()
		go p.handle(s)
		c.SetDeadline(time.Now().Add(time.Second))
		io.WriteString(c, "SRNAUTH1 ")
		var b [1]byte
		if _, err := c.Read(b[:]); err != io.EOF {
			t.Fatalf("manual token received a challenge: %v", err)
		}
		c.Close()
	}
}

func TestExchangeAbandonsResolver(t *testing.T) {
	for _, disconnect := range []bool{false, true} {
		entered, done := make(chan struct{}), make(chan struct{})
		p := Proxy{Token: testChallengeToken, ResolveName: func(ctx context.Context, _ string) (*names.Resolution, error) {
			close(entered)
			<-ctx.Done()
			return nil, ctx.Err()
		}}
		c, s := net.Pipe()
		budget := 250 * time.Millisecond
		if disconnect {
			budget = 10 * time.Second
		}
		go func() { p.exchange(s, time.Now().Add(time.Second), budget, func() {}); close(done) }()
		_, confirm := testBridgeChallenge(t, c, p.Token, strings.Repeat("ab", 16))
		io.WriteString(c, confirm+"POST /post/ HTTP/1.1\r\nHost: x\r\nContent-Length: 4\r\n\r\ndata")
		select {
		case <-entered:
		case <-time.After(time.Second):
			t.Fatal("resolver never started")
		}
		if disconnect {
			c.Close()
		}
		select {
		case <-done:
		case <-time.After(time.Second):
			c.Close()
			t.Fatalf("disconnect=%v: exchange still waiting", disconnect)
		}
		if len(lookupSlots) != 0 {
			t.Fatalf("abandoned resolver still holds %d slots", len(lookupSlots))
		}
		c.Close()
	}
}

func TestDisconnectClosesPendingPeerHandshake(t *testing.T) {
	ln, err := net.ListenTCP("tcp", &net.TCPAddr{IP: net.ParseIP("127.0.0.1")})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	id := ident.ID{1}
	p := Proxy{Token: testChallengeToken, Me: sess(t, 24), Hints: map[ident.ID]string{id: ln.Addr().String()}}
	client, server := net.Pipe()
	defer client.Close()
	go p.handle(server)
	_, confirm := testBridgeChallenge(t, client, p.Token, strings.Repeat("ba", 16))
	io.WriteString(client, confirm+"GET /"+HostID(id)+"/ HTTP/1.1\r\nHost: x\r\n\r\n")
	ln.SetDeadline(time.Now().Add(3 * time.Second))
	peer, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	peer.SetReadDeadline(time.Now().Add(3 * time.Second))
	var first [1]byte
	if _, err := io.ReadFull(peer, first[:]); err != nil {
		t.Fatal(err)
	}
	client.Close()
	// The peer sent no handshake reply. Its socket must close promptly.
	if _, err := io.Copy(io.Discard, peer); err != nil {
		t.Fatalf("peer still open after browser disconnect: %v", err)
	}
}

func TestWalletLoopback(t *testing.T) {
	const body = `{"height":42}`
	for _, tc := range []struct {
		label, token, mode, method, path, headers string
		status                                    int
		query                                     bool
	}{
		{"signed", testChallengeToken, "signed", "GET", "/.srn/chain/tip", "", 200, true},
		{"legacy", testChallengeToken, "legacy", "GET", "/.srn/chain/tip", "", 200, true},
		{"wallet control SRNAUTH", testChallengeToken, "signed", "POST", "/.srn/wallet/send", "Content-Length: 2\r\n", 200, true},
		{"wallet control legacy denied", testChallengeToken, "legacy", "POST", "/.srn/wallet/send", "", 403, false},
		{"wallet control anonymous denied", testChallengeToken, "", "POST", "/.srn/wallet/send", "", 403, false},
		{"wallet control origin denied", testChallengeToken, "signed", "POST", "/.srn/wallet/send", "Origin: srn://post.site\r\n", 403, false},
		{"wallet control body required", testChallengeToken, "signed", "POST", "/.srn/wallet/send", "", 400, false},
		{"web origin", testChallengeToken, "legacy", "GET", "/.srn/chain/tip", "Origin: srn://post.site\r\n", 403, false},
		{"browser fetch", testChallengeToken, "legacy", "GET", "/.srn/chain/tip", "Sec-Fetch-Mode: navigate\r\n", 403, false},
		{"missing token", testChallengeToken, "", "GET", "/.srn/chain/tip", "", 403, false},
		{"diagnostic listener", "", "", "GET", "/.srn/chain/tip", "", 403, false},
		{"read only", testChallengeToken, "signed", "POST", "/.srn/chain/tip", "", 405, false},
		{"no body", testChallengeToken, "legacy", "GET", "/.srn/chain/tip", "Content-Length: 1\r\n", 400, false},
		{"origin path is not local", testChallengeToken, "signed", "GET", "/post/.srn/chain/tip", "", 502, false},
		{"self stays local", testChallengeToken, "legacy", "GET", "/wallet.self/.srn/chain/tip", "", 400, false},
	} {
		t.Run(tc.label, func(t *testing.T) {
			queries := make(chan string, 1)
			p := Proxy{Token: tc.token, WalletControl: func(_ context.Context, op string, data []byte) (int, []byte) {
				queries <- op + string(data)
				return 200, []byte(body)
			}, ChainQuery: func(_ context.Context, route string) (int, []byte) {
				queries <- route
				return 200, []byte(body)
			}}
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer ln.Close()
			go p.Serve(ln)
			c, err := net.DialTimeout("tcp", ln.Addr().String(), time.Second)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			c.SetDeadline(time.Now().Add(5 * time.Second))
			client := strings.Repeat("ab", 16)
			var server, confirm, headers string
			switch tc.mode {
			case "signed":
				server, confirm = testBridgeChallenge(t, c, tc.token, client)
			case "legacy":
				headers = "Srn-Bridge-Token: " + tc.token + "\r\n"
			}
			fmt.Fprintf(c, "%s%s %s HTTP/1.1\r\nHost: localhost\r\n%s%s\r\n", confirm, tc.method, tc.path, headers, tc.headers)
			if tc.headers == "Content-Length: 2\r\n" {
				io.WriteString(c, "{}")
			}
			got, err := io.ReadAll(c)
			if err != nil || !bytes.HasPrefix(got, []byte(fmt.Sprintf("HTTP/1.1 %d ", tc.status))) {
				t.Fatalf("reply %q: %v", got, err)
			}
			if (len(queries) == 1) != tc.query {
				t.Fatal("unexpected query count")
			}
			if !tc.query {
				return
			}
			wantRoute := "tip"
			if tc.path == "/.srn/wallet/send" {
				wantRoute = "send{}"
			}
			if <-queries != wantRoute || !strings.HasSuffix(string(got), "\r\n\r\n"+body) {
				t.Fatal("wrong route or JSON")
			}
			if tc.mode == "signed" {
				digest := fmt.Sprintf("%x", sha256.Sum256([]byte(body)))
				mac := testMAC(testMAC([]byte(tc.token), "srn-bridge server v1"), "r"+server+client+"200"+digest)
				if !strings.Contains(string(got), fmt.Sprintf("%s: %x\r\n", HdrProof, mac)) {
					t.Fatal("invalid bridge-local proof")
				}
			}
		})
	}
}

func TestWalletQueriesBoundedAndCancelled(t *testing.T) {
	for _, deadline := range []bool{false, true} {
		entered, cancelled := make(chan struct{}, 8), make(chan struct{}, 8)
		p := Proxy{Token: testChallengeToken, ChainQuery: func(ctx context.Context, _ string) (int, []byte) {
			entered <- struct{}{}
			<-ctx.Done()
			cancelled <- struct{}{}
			return 502, nil
		}}
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		budget := 10 * time.Second
		count := 8
		if deadline {
			budget = 350 * time.Millisecond
			count = 1
		}
		dial := func() net.Conn {
			go func() {
				c, e := ln.Accept()
				if e == nil {
					p.exchange(c, time.Now().Add(time.Second), budget, func() {})
				}
			}()
			c, e := net.Dial("tcp", ln.Addr().String())
			if e != nil {
				t.Fatal(e)
			}
			c.SetDeadline(time.Now().Add(3 * time.Second))
			_, confirm := testBridgeChallenge(t, c, p.Token, strings.Repeat("ad", 16))
			io.WriteString(c, confirm+"GET /.srn/chain/tip HTTP/1.1\r\nHost: localhost\r\n\r\n")
			return c
		}
		var conns []net.Conn
		for i := 0; i < count; i++ {
			conns = append(conns, dial())
			select {
			case <-entered:
			case <-time.After(time.Second):
				t.Fatal("query did not enter")
			}
		}
		if !deadline {
			c := dial()
			b, e := io.ReadAll(c)
			c.Close()
			if e != nil || !bytes.HasPrefix(b, []byte("HTTP/1.1 503 ")) {
				t.Fatal("wallet query cap not enforced")
			}
			for _, c := range conns {
				c.Close()
			}
		}
		for _, c := range conns {
			select {
			case <-cancelled:
			case <-time.After(2 * time.Second):
				t.Fatal("wallet query did not cancel")
			}
			c.Close()
		}
		ln.Close()
	}
}
