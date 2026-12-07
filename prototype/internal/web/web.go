// Package web is HTTP over SRN/0.1: the post-quantum, CA-free replacement for
// HTTPS. A srn:// URL names a server by its root identity:
//
//	srn://<52-char base32 id>[@host:port]/path?query
//
// The client resolves the id through the DHT (or uses the @host:port hint),
// runs the SRN/0.1 handshake pinned to that id (ML-KEM-1024 + ML-DSA-65 under a
// hybrid ML-DSA/SLH-DSA root, ProVerif-checked), sends "web.open", and then
// speaks plain HTTP/1.1 inside the encrypted session. The server either serves
// a directory or forwards the stream to an upstream web app (like a TLS
// terminator). HTTP is parsed strictly and re-framed at every hop
// (http1.go). No TLS, X.509 or classical public-key code is linked: HTTP is
// parsed with net/textproto, never net/http (which pulls in crypto/tls).
package web

import (
	"bufio"
	"bytes"
	"container/list"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"mime"
	"net"
	"net/textproto"
	"net/url"
	"os"
	"path"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"srn/internal/ident"
	"srn/internal/names"
	"srn/internal/netx"
	"srn/internal/transport"
)

var b32 = base32.StdEncoding.WithPadding(base32.NoPadding)

// HostID renders an identity as a 52-char DNS-safe label (base32, lowercase).
func HostID(id ident.ID) string { return strings.ToLower(b32.EncodeToString(id[:])) }

// ParseHostID parses a 52-char base32 label (case-insensitive) or 64-char hex id.
func ParseHostID(s string) (ident.ID, error) {
	var id ident.ID
	s = strings.TrimSuffix(strings.ToLower(s), ".srn")
	if len(s) == 64 {
		return ident.ParseID(s)
	}
	b, err := b32.DecodeString(strings.ToUpper(s))
	if err != nil || len(b) != 32 {
		return id, errors.New("web: not an SRN identity")
	}
	copy(id[:], b)
	return id, nil
}

// URL is a parsed srn:// address: a raw server id, or an SRN name
// (srn://notes.alice/path, prototype/NAMES-CONTRACT.md).
type URL struct {
	ID       ident.ID // zero until a Name is resolved
	Name     string   // SRN name, or "" for a raw-id URL
	Hint     string   // optional host:port (raw-id URLs only)
	PathQ    string   // path + query, at least "/"
	HostName string   // <hostid>.srn (the HTTP Host header; set after resolving a name)
}

// ParseURL parses srn://<id>[@host:port][/path][?query][#fragment]. The
// fragment is dropped (it is never sent). Spaces, control characters (CR, LF)
// and raw non-ASCII are rejected: they must be percent-encoded, so a URL can
// never add a header or a second request to the HTTP stream.
func ParseURL(s string) (*URL, error) {
	if !strings.HasPrefix(s, "srn://") {
		return nil, errors.New("web: URL must start with srn://")
	}
	rest := strings.TrimPrefix(s, "srn://")
	rest, _, _ = strings.Cut(rest, "#")
	if !visibleASCII(rest) {
		return nil, errors.New("web: URL contains spaces, control or non-ASCII characters (percent-encode them)")
	}
	auth, pq := rest, "/"
	if i := strings.IndexAny(rest, "/?"); i >= 0 {
		auth, pq = rest[:i], rest[i:]
		if pq[0] == '?' {
			pq = "/" + pq
		}
	}
	idPart, hint, hasHint := strings.Cut(auth, "@")
	if selfHost(idPart) {
		return nil, errSelfHost
	}
	id, err := ParseHostID(idPart)
	if err != nil {
		if names.Valid(idPart) != nil {
			return nil, errors.New("web: host is neither an SRN identity nor an SRN name")
		}
		if hasHint {
			return nil, errors.New("web: a host hint is only allowed with a raw server id")
		}
		return &URL{Name: idPart, PathQ: pq}, nil
	}
	if hasHint {
		if h, p, err := net.SplitHostPort(hint); err != nil || h == "" || p == "" || !validHostHeader(hint) {
			return nil, errors.New("web: host hint must be host:port")
		}
	}
	return &URL{ID: id, Hint: hint, PathQ: pq, HostName: HostID(id) + ".srn"}, nil
}

func (u *URL) String() string {
	if u.Name != "" {
		return "srn://" + u.Name + u.PathQ
	}
	h := HostID(u.ID)
	if u.Hint != "" {
		h += "@" + u.Hint
	}
	return "srn://" + h + u.PathQ
}

// errSelfHost refuses srn://*.self: browser-internal pages that the browser
// answers itself (names.SelfTier); they are never resolved or fetched over
// the network.
var errSelfHost = errors.New("web: srn://*.self is browser-internal (settings.self, about.self, wallet.self, keys.self, log.self); the browser answers it itself, it is never resolved or fetched over the network")

// selfHost reports a bridge request host in the reserved .self tier, with or
// without the proxy-form ".srn" suffix.
func selfHost(host string) bool {
	return names.IsSelf(host) || names.IsSelf(strings.TrimSuffix(strings.ToLower(host), ".srn"))
}

// Resolver finds the endpoint of an identity (DHT lookup in practice).
type Resolver func(ident.ID) (string, error)

// NameResolver resolves an SRN name to a verified server binding
// (names.Resolver.Resolve in practice).
type NameResolver func(name string) (*names.Resolution, error)

// Open dials the server, verifies its identity and switches the session to raw HTTP.
func Open(me *ident.Session, id ident.ID, endpoint string, obs netx.WireObserver) (*transport.Conn, error) {
	return openContext(context.Background(), me, id, endpoint, obs)
}

func openContext(ctx context.Context, me *ident.Session, id ident.ID, endpoint string, obs netx.WireObserver) (*transport.Conn, error) {
	var tc *transport.Conn
	var err error
	if strings.HasPrefix(endpoint, "relay:") {
		tc, err = dialWebRelay(ctx, me, id, endpoint, obs)
	} else {
		tc, err = netx.DialContext(ctx, endpoint, me, &id, obs, netx.DialBudget)
	}
	if err != nil {
		return nil, err
	}
	if err := (&netx.Client{C: tc}).CallTimeout("web.open", nil, nil, 20*time.Second); err != nil {
		tc.Close()
		return nil, err
	}
	return tc, nil
}

// Response is a fetched HTTP response.
type Response struct {
	Status string
	Code   int
	Header textproto.MIMEHeader
	Body   []byte
	PeerID ident.ID
	// PeerCert is the session certificate the handshake authenticated; it
	// verifies the response's Srn-Content-Sig (VerifyResponse).
	PeerCert *ident.SessionCert
	Target   string // the request target sent (path and query)
	Session  string
	// VerifiedName is the requested name when it resolved verifiably and the
	// handshake authenticated exactly the server id its record names.
	VerifiedName string
}

// Fetch performs one GET over SRN/0.1. A body shorter than its Content-Length,
// a malformed length or chunk, or a server silent for 30 s is an error.
func Fetch(me *ident.Session, u *URL, resolve Resolver) (*Response, error) {
	return FetchResolved(me, u, resolve, nil)
}

// FetchResolved is Fetch for raw-id and name URLs. A name is resolved with
// resolveName; its record's endpoint hints are tried first, then the DHT.
func FetchResolved(me *ident.Session, u *URL, resolve Resolver, resolveName NameResolver) (*Response, error) {
	return FetchWith(me, u, resolve, resolveName, FetchOptions{})
}

// ErrBodyTooLarge: a response body over the fetch's MaxBody (or 64 MiB).
var ErrBodyTooLarge = errors.New("web: body too large")

// FetchOptions adjusts a fetch.
type FetchOptions struct {
	// Accept is sent as the Accept header when set, e.g. "text/markdown" to
	// ask for the agent form of a page.
	Accept string
	// PublicOnly refuses endpoints (record hints, DHT entries, URL hints) on
	// loopback, private or link-local addresses, as the bridge does: a crawler
	// fetching sites it did not choose must not be pointed at its own LAN.
	PublicOnly bool
	// MaxBody caps the response body (default and upper bound: 64 MiB).
	MaxBody int64
	// Timeout bounds the whole fetch after the handshake (0: only the
	// 30 s per-read idle limit applies).
	Timeout time.Duration
}

// FetchWith is FetchResolved with options.
func FetchWith(me *ident.Session, u *URL, resolve Resolver, resolveName NameResolver, o FetchOptions) (*Response, error) {
	return FetchWithContext(context.Background(), me, u, resolve, resolveName, o)
}

func FetchWithContext(ctx context.Context, me *ident.Session, u *URL, resolve Resolver, resolveName NameResolver, o FetchOptions) (*Response, error) {
	if o.Accept != "" && !visibleHeaderValue(o.Accept) {
		return nil, errors.New("web: invalid Accept value")
	}
	var res *names.Resolution
	if u.Name != "" {
		if resolveName == nil {
			return nil, errors.New("web: no name resolver (give a seed that runs a chain node)")
		}
		var err error
		if res, err = resolveName(u.Name); err != nil {
			return nil, err
		}
		cp := *u
		cp.ID, cp.HostName = res.ServerID, HostID(res.ServerID)+".srn"
		u = &cp
	}
	if !validTarget(u.PathQ) || !validHostHeader(u.HostName) {
		return nil, errors.New("web: invalid path or host name (control characters, spaces or non-ASCII)")
	}
	// dial tries endpoints in order (the public ones only, with PublicOnly).
	dial := func(eps []string) (*transport.Conn, error) {
		if o.PublicOnly {
			var pub []string
			for _, ep := range eps {
				if p, err := publicWebEndpoint(ctx, ep); err == nil {
					pub = append(pub, p)
				}
			}
			if eps = pub; len(eps) == 0 {
				return nil, errors.New("web: no public endpoint for this server")
			}
		}
		err := errors.New("web: no endpoint")
		for _, ep := range eps {
			tc, e := openContext(ctx, me, u.ID, ep, nil)
			if e == nil {
				return tc, nil
			}
			err = e
		}
		return nil, err
	}
	var tc *transport.Conn
	err := errors.New("web: no endpoint for this server (no host hint, record endpoint or DHT entry)")
	if u.Hint != "" {
		tc, err = dial([]string{u.Hint})
	} else {
		if res != nil && len(res.Endpoints) > 0 {
			tc, err = dial(res.Endpoints)
		}
		// The DHT only when the record's hints are missing or fail: a
		// lookup costs seconds, and a crawl fetches many pages per site.
		if tc == nil && resolve != nil {
			if ep, rerr := resolve(u.ID); rerr == nil {
				tc, err = dial([]string{ep})
			}
		}
	}
	if tc == nil {
		return nil, err
	}
	defer tc.Close()
	if o.Timeout > 0 { // closing the session ends any read or write in progress
		t := time.AfterFunc(o.Timeout, func() { tc.Close() })
		defer t.Stop()
	}
	limit := int64(maxBody)
	if o.MaxBody > 0 && o.MaxBody < limit {
		limit = o.MaxBody
	}
	w := newIdleWriter(tc, remoteIdle)
	defer w.Stop()
	accept := ""
	if o.Accept != "" {
		accept = "Accept: " + o.Accept + "\r\n"
	}
	req := fmt.Sprintf("GET %s HTTP/1.1\r\nHost: %s\r\nUser-Agent: srn-fetch/0.1\r\n%sConnection: close\r\n\r\n", u.PathQ, u.HostName, accept)
	if _, err := io.WriteString(w, req); err != nil {
		return nil, err
	}
	r := newHeadReader(idleReader{tc, remoteIdle})
	line, code, h, err := r.readResponse()
	if err != nil {
		return nil, err
	}
	f, err := responseFraming("GET", code, h)
	if err != nil {
		return nil, err
	}
	var body bytes.Buffer
	err = readBoundedBody(&body, r.br, f, limit)
	if err != nil {
		return nil, err
	}
	resp := &Response{Status: line, Code: code, Header: h, Body: body.Bytes(), PeerID: tc.Peer.ID(), PeerCert: tc.Peer, Target: u.PathQ, Session: fmt.Sprintf("%x", tc.SID[:8])}
	if res != nil && res.Verified && tc.Peer.ID() == res.ServerID && res.Fresh(time.Now()) == nil {
		resp.VerifiedName = res.Name
	}
	return resp, nil
}

func readBoundedBody(body io.Writer, br *bufio.Reader, f framing, limit int64) error {
	var err error
	switch {
	case !f.body:
	case f.chunked:
		_, err = copyChunked(body, br, limit)
	case f.length > limit:
		err = ErrBodyTooLarge
	case f.length >= 0:
		_, err = io.CopyN(body, br, f.length)
		err = unexpected(err)
	default:
		var n int64
		n, err = io.Copy(body, io.LimitReader(br, limit+1))
		if err == nil && n > limit {
			err = ErrBodyTooLarge
		}
	}
	return err
}

// ---------------- server ----------------

// Server handles "web.open": the session becomes an HTTP stream. Exactly one
// of Dir, Upstream and App must be set.
type Server struct {
	Dir      string // serve files from here (confined to it, symlinks included), or
	Upstream string // forward each request to this TCP address (e.g. 127.0.0.1:8080), or
	App      App    // answer each GET/HEAD in process (srn search -serve)
	// HostName is the Host header sent upstream (normally <hostid>.srn); empty
	// means the Upstream address. A client never chooses it.
	HostName string
	// Sess, when set, signs every response (Srn-Content-Sig, contentsig.go)
	// and serves its certificate at CertPath. It must be the session the
	// server's SRN handshake presents, so clients can check the signature
	// against the certificate they just authenticated.
	Sess *ident.Session
	Log  func(string, any)

	manMu  sync.Mutex
	manAt  time.Time
	manDoc []byte
}

// Request is one parsed request handed to an App.
type Request struct {
	Method string // GET or HEAD
	Target string // origin-form path and query, as received
	Header textproto.MIMEHeader
	Client ident.ID // authenticated by the SRN handshake
}

// Reply is an App's answer. The Server frames and signs it.
type Reply struct {
	Code        int
	ContentType string
	Body        []byte
	Vary        bool // the body depends on the Accept header
	NoIndex     bool // send X-Robots-Tag: noindex
}

// App answers requests in process.
type App func(*Request) *Reply

func (s *Server) Handle(peer *ident.SessionCert, op string, _ json.RawMessage) (any, error) {
	if op != "web.open" {
		return nil, errors.New("web: unknown op")
	}
	if n := btoi(s.Dir != "") + btoi(s.Upstream != "") + btoi(s.App != nil); n != 1 {
		return nil, errors.New("web: configure exactly one of a site directory, an upstream or an app")
	}
	return netx.Hijack{Reply: "ok", Take: func(c *transport.Conn) { go s.serve(c, peer) }}, nil
}

func (s *Server) log(ev string, m map[string]any) {
	if s.Log != nil {
		s.Log(ev, m)
	}
}

func (s *Server) serve(c *transport.Conn, peer *ident.SessionCert) {
	defer c.Close()
	w := newIdleWriter(c, remoteIdle)
	defer w.Stop()
	var up net.Conn
	if s.Upstream != "" {
		// Dialed per session; each session carries one request upstream.
		var err error
		if up, err = net.DialTimeout("tcp", s.Upstream, 5*time.Second); err != nil {
			s.log("web_upstream_error", map[string]any{"error": err.Error(), "client": peer.ID().String()})
			s.writeResp(w, "", 502, "text/plain", []byte("upstream unavailable\n"), false, true, c, "")
			return
		}
		defer up.Close()
	} else if s.Dir == "" && s.App == nil {
		return
	}
	r := newHeadReader(idleReader{c, remoteIdle})
	for i := 0; i < 100; i++ { // keep-alive, bounded
		line, h, err := r.readHead()
		if err != nil {
			if errors.Is(err, errMalformed) || errors.As(err, new(textproto.ProtocolError)) {
				s.writeResp(w, "", 400, "text/plain", []byte("bad request\n"), false, true, c, "")
			}
			return
		}
		method, target, proto, ok := parseRequestLine(line)
		if !ok || !validTarget(target) {
			s.writeResp(w, "", 400, "text/plain", []byte("bad request\n"), false, true, c, "")
			return
		}
		mode := "dir"
		if up != nil {
			mode = "upstream"
		} else if s.App != nil {
			mode = "app"
		}
		s.log("web_request", map[string]any{"method": method, "path": target, "client": peer.ID().String(), "mode": mode})
		n, code, err := requestBodyLen(h)
		if err != nil {
			s.writeResp(w, target, code, "text/plain", []byte(err.Error()+"\n"), method == "HEAD", true, c, "")
			return
		}
		if up != nil && !(s.Sess != nil && requestPath(target) == CertPath) {
			s.forward(w, r, up, peer, method, target, h, n, c)
			return
		}
		if method != "GET" && method != "HEAD" {
			s.writeResp(w, target, 405, "text/plain", []byte("method not allowed\n"), method == "HEAD", true, c, "")
			return
		}
		if n > 0 { // a GET body would otherwise be read as the next request
			s.writeResp(w, target, 400, "text/plain", []byte("request body not allowed\n"), method == "HEAD", true, c, "")
			return
		}
		conn := strings.ToLower(strings.Join(h["Connection"], ","))
		closeAfter := strings.Contains(conn, "close") || (proto == "HTTP/1.0" && !strings.Contains(conn, "keep-alive")) || up != nil
		rp := s.local(&Request{Method: method, Target: target, Header: h, Client: peer.ID()})
		extra := ""
		if rp.Vary {
			extra = "Vary: Accept\r\n"
		}
		if rp.NoIndex {
			extra += "X-Robots-Tag: noindex\r\n"
		}
		s.writeResp(w, target, rp.Code, rp.ContentType, rp.Body, method == "HEAD", closeAfter, c, extra)
		if closeAfter {
			return
		}
	}
}

// forward sends one parsed request upstream and relays its parsed response.
// Client-supplied forwarding and Srn-* headers are dropped; the authenticated
// client id is added as Srn-Client.
func (s *Server) forward(w io.Writer, r *headReader, up net.Conn, peer *ident.SessionCert, method, target string, h textproto.MIMEHeader, n int64, c *transport.Conn) {
	if method == "CONNECT" {
		s.writeResp(w, target, 405, "text/plain", []byte("method not allowed\n"), false, true, c, "")
		return
	}
	if e := h.Get("Expect"); e != "" {
		if !strings.EqualFold(e, "100-continue") {
			s.writeResp(w, target, 417, "text/plain", []byte("expectation failed\n"), method == "HEAD", true, c, "")
			return
		}
		io.WriteString(w, "HTTP/1.1 100 Continue\r\n\r\n")
	}
	host := s.HostName
	if host == "" {
		host = s.Upstream
	}
	hop := hopByHop(h)
	var b strings.Builder
	fmt.Fprintf(&b, "%s %s HTTP/1.1\r\nHost: %s\r\n", method, target, host)
	writeHeaders(&b, h, func(k string) bool {
		return hop(k) || k == "Host" || k == "Expect" || k == "Forwarded" || k == "X-Real-Ip" ||
			strings.HasPrefix(k, "X-Forwarded-") || strings.HasPrefix(k, "Srn-")
	})
	if _, has := h["Content-Length"]; has || n > 0 {
		fmt.Fprintf(&b, "Content-Length: %d\r\n", n)
	}
	fmt.Fprintf(&b, "Srn-Client: %s\r\nX-Forwarded-Proto: srn\r\nConnection: close\r\n\r\n", peer.ID().String())
	uw := newIdleWriter(up, remoteIdle)
	defer uw.Stop()
	if _, err := io.WriteString(uw, b.String()); err != nil {
		return
	}
	if n > 0 {
		go io.CopyN(uw, r.br, n) // exactly the declared body, nothing after it
	}
	ur := newHeadReader(idleReader{up, remoteIdle})
	status, code, rh, err := ur.readResponse()
	var f framing
	if err == nil {
		f, err = responseFraming(method, code, rh)
	}
	if err != nil {
		// Close without a response: a client never receives half-parsed bytes.
		s.log("web_upstream_error", map[string]any{"error": err.Error(), "client": peer.ID().String()})
		return
	}
	if err := s.relaySigned(w, ur.br, method, status, code, rh, f, target); err != nil {
		s.log("web_upstream_error", map[string]any{"error": err.Error(), "client": peer.ID().String()})
	}
}

// file reads a regular file under Dir through os.Root, which refuses any path
// or symlink that resolves outside Dir.
func (s *Server) file(target string) ([]byte, string, int) {
	b, ct, code, _ := s.fileRel(target)
	return b, ct, code
}

// fileRel is file that also returns the path it served, relative to Dir.
func (s *Server) fileRel(target string) ([]byte, string, int, string) {
	notFound := func() ([]byte, string, int, string) {
		return []byte("not found\n"), "text/plain; charset=utf-8", 404, ""
	}
	if s.Dir == "" {
		return notFound()
	}
	u, err := url.ParseRequestURI(target)
	if err != nil {
		return []byte("bad request\n"), "text/plain", 400, ""
	}
	root, err := os.OpenRoot(s.Dir)
	if err != nil {
		return notFound()
	}
	defer root.Close()
	rel := strings.TrimPrefix(path.Clean("/"+u.Path), "/")
	if rel == "" {
		rel = "."
	}
	if st, err := root.Stat(rel); err == nil && st.IsDir() {
		rel = path.Join(rel, "index.html")
	}
	b, ok := readRootFile(root, rel)
	if !ok {
		return notFound()
	}
	return b, contentTypeOf(rel), 200, rel
}

// readRootFile reads one regular file of at most maxBody bytes under root.
func readRootFile(root *os.Root, rel string) ([]byte, bool) {
	f, err := root.Open(rel)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Size() > maxBody {
		return nil, false
	}
	b, err := io.ReadAll(io.LimitReader(f, maxBody))
	return b, err == nil
}

// contentTypeOf names a file's type by extension. Markdown and plain text are
// fixed here (the system MIME table may not know .md).
func contentTypeOf(rel string) string {
	switch strings.ToLower(path.Ext(rel)) {
	case ".md", ".markdown":
		return ctMarkdown
	case ".txt":
		return ctText
	}
	ct := mime.TypeByExtension(path.Ext(rel))
	if ct == "" {
		ct = "application/octet-stream"
	}
	return ct
}

var statusText = map[int]string{200: "OK", 400: "Bad Request", 403: "Forbidden", 404: "Not Found", 405: "Method Not Allowed",
	406: "Not Acceptable", 409: "Conflict", 503: "Service Unavailable", 417: "Expectation Failed", 500: "Internal Server Error", 501: "Not Implemented", 502: "Bad Gateway"}

// writeResp writes one complete response. extra holds complete "K: v\r\n"
// lines. With a session, the response is signed over target, code, ctype and
// the full body (also for HEAD, where the body is not sent).
func (s *Server) writeResp(w io.Writer, target string, code int, ctype string, body []byte, head, closeConn bool, c *transport.Conn, extra string) {
	conn := "keep-alive"
	if closeConn {
		conn = "close"
	}
	extra += s.sigHeaders(target, code, ctype, body)
	hdr := fmt.Sprintf("HTTP/1.1 %d %s\r\nContent-Type: %s\r\nContent-Length: %d\r\nConnection: %s\r\nSrn-Transport: SRN/0.1 ML-KEM-1024 ML-DSA-65 AES-256-GCM\r\nSrn-Session: %x\r\nSrn-Client: %s\r\n%s\r\n",
		code, statusText[code], ctype, len(body), conn, c.SID[:8], c.Peer.ID().String()[:16], extra)
	io.WriteString(w, hdr)
	if !head {
		w.Write(body)
	}
}

// ---------------- local browser bridge ----------------

// Proxy lets an ordinary browser open srn:// sites. It listens on localhost and
// accepts two forms, both carried over SRN/0.1 from this machine onward:
//
//	proxy form: browser configured with HTTP proxy 127.0.0.1:PORT, URL http://<hostid>.srn/path
//	path form:  http://127.0.0.1:PORT/<hostid>/path  (no browser configuration needed)
//
// Each browser connection carries exactly one request: the request body is
// forwarded only up to its Content-Length, and the response is re-framed
// and closed. The signed path monitors the socket for disconnect.
type Proxy struct {
	Me      *ident.Session
	Session func() (*ident.Session, error)
	Resolve func(context.Context, ident.ID) (string, error)
	// ResolveName resolves SRN names (path form /<name>/..., proxy form
	// http://<name>.srn/...). Nil: name requests get 502 "name not found".
	ResolveName func(context.Context, string) (*names.Resolution, error)
	Hints       map[ident.ID]string // optional static endpoints (trusted: may be private)
	Log         func(string, any)
	// Token authenticates SRNAUTH1 connections and legacy HTTP clients.
	Token string
	// ChainQuery serves only the local wallet namespace, after bridge authentication.
	walletActive  atomic.Int32
	ChainQuery    func(context.Context, string) (int, []byte)
	WalletControl func(context.Context, string, []byte) (int, []byte)
	// AllowPrivate lets DHT-resolved endpoints be loopback, private or
	// link-local addresses (local testnets). Off by default: a site could
	// otherwise point the bridge at services on this machine or LAN.
	AllowPrivate bool

	mu    sync.Mutex
	cache map[ident.ID]cachedEP // DHT resolutions; a stale entry can only fail the pinned handshake
}

type cachedEP struct {
	ep  string
	exp time.Time
}

// Headers the bridge adds after a successful pinned handshake. Copies sent by
// the server are removed first, so a site cannot forge them.
const (
	HdrVerifiedPeer = "Srn-Verified-Peer"  // host id the handshake authenticated
	HdrVerifiedName = "Srn-Verified-Name"  // name whose verified record names that host id
	HdrSession      = "Srn-Bridge-Session" // SRN session id prefix
	HdrToken        = "Srn-Bridge-Token"
	HdrDigest       = "Srn-Bridge-Digest"
	HdrProof        = "Srn-Bridge-Proof"
	HdrError        = "Srn-Error"
	HdrExpectPeer   = "Srn-Expect-Peer"
)

// resolve returns the endpoint and whether it came from a static hint.
func (p *Proxy) resolve(ctx context.Context, id ident.ID) (string, bool) {
	if ep := p.Hints[id]; ep != "" {
		return ep, true
	}
	p.mu.Lock()
	if c, ok := p.cache[id]; ok && time.Now().Before(c.exp) {
		p.mu.Unlock()
		return c.ep, false
	}
	p.mu.Unlock()
	if p.Resolve == nil {
		return "", false
	}
	ep, err := awaitLookup(ctx, id, p.Resolve)
	if err != nil || ep == "" {
		return "", false
	}
	p.mu.Lock()
	if p.cache == nil {
		p.cache = map[ident.ID]cachedEP{}
	}
	if len(p.cache) > 4096 {
		clear(p.cache)
	}
	p.cache[id] = cachedEP{ep, time.Now().Add(5 * time.Minute)}
	p.mu.Unlock()
	return ep, false
}

func (p *Proxy) forget(id ident.ID) {
	p.mu.Lock()
	delete(p.cache, id)
	p.mu.Unlock()
}

func (p *Proxy) log(ev string, m map[string]any) {
	if p.Log != nil {
		p.Log(ev, m)
	}
}

const preAuthTimeout = 10 * time.Second
const maxPreAuth = 64

// ChallengeToken reports whether the text has the launcher token format.
func ChallengeToken(token string) bool {
	return len(token) == 64 && strings.Trim(token, "0123456789abcdef") == ""
}

func (p *Proxy) Serve(ln net.Listener) error {
	var mu sync.Mutex
	var pending list.List
	for {
		c, err := ln.Accept()
		if err != nil {
			return err
		}
		deadline := time.Now().Add(preAuthTimeout)
		mu.Lock()
		if pending.Len() == maxPreAuth {
			oldest := pending.Remove(pending.Front()).(net.Conn)
			oldest.Close()
		}
		entry := pending.PushBack(c)
		mu.Unlock()
		release := sync.OnceFunc(func() {
			mu.Lock()
			defer mu.Unlock()
			pending.Remove(entry)
		})
		go p.exchange(c, deadline, signedDeadline, release)
	}
}

type bridgeWriter struct {
	io.Writer
	auth *bridgeAuth
	head bool
}

func (w bridgeWriter) reply(code int, msg string) { w.local(code, "text/plain", msg) }

func (w bridgeWriter) local(code int, contentType, msg string) {
	errorCode := ""
	if code >= 400 {
		errorCode = "request_failed"
	}
	w.writeLocal(code, contentType, msg, errorCode)
}

func (w bridgeWriter) problem(code int, errorCode, msg string) {
	w.writeLocal(code, "text/plain", msg, errorCode)
}

func (w bridgeWriter) writeLocal(code int, contentType, msg, errorCode string) {
	extra := ""
	if errorCode != "" {
		extra = HdrError + ": " + errorCode + "\r\n"
	}
	length := len(msg)
	if w.head {
		msg = ""
	}
	digest := sha256.Sum256([]byte(msg))
	fmt.Fprintf(w, "HTTP/1.1 %d %s\r\n%sContent-Type: %s\r\nContent-Length: %d\r\nConnection: close\r\n\r\n%s",
		code, statusText[code], extra+w.auth.proofHeaders(code, "", "", digest[:]), contentType, length, msg)
}

func (p *Proxy) exchange(c net.Conn, preAuthEnd time.Time, budget time.Duration, authenticated func()) {
	defer c.Close()
	defer authenticated()
	if err := c.SetDeadline(preAuthEnd); err != nil {
		return
	}
	out := newIdleWriter(c, bridgeIdle)
	defer out.Stop()
	r := newHeadReader(c)
	auth, err := p.authenticateBridge(r, out)
	if err != nil {
		return
	}
	cw := bridgeWriter{Writer: out, auth: auth}
	ctx := context.Background()
	var cancel context.CancelFunc
	if auth != nil {
		authenticated()
		ctx, cancel = context.WithTimeout(ctx, budget)
		defer cancel()
		end, _ := ctx.Deadline()
		if err := c.SetDeadline(end); err != nil {
			return
		}
		stop := context.AfterFunc(ctx, func() { c.Close() })
		defer stop()
	}
	line, h, err := r.readHead()
	if err != nil {
		if errors.Is(err, errMalformed) || errors.As(err, new(textproto.ProtocolError)) {
			cw.reply(400, "bad request\n")
		}
		return
	}
	method, target, proto, ok := parseRequestLine(line)
	if !ok {
		cw.reply(400, "bad request\n")
		return
	}
	cw.head = method == "HEAD"
	if method == "GET" && target == "/proxy.pac" { // public: says only "send *.srn here"
		pac := "function FindProxyForURL(url, host) {\n  if (dnsDomainIs(host, \".srn\")) return \"PROXY " + c.LocalAddr().String() + "\";\n  return \"DIRECT\";\n}\n"
		cw.local(200, "application/x-ns-proxy-autoconfig", pac)
		return
	}
	if p.Token != "" && auth == nil && !p.authorized(h) {
		if strings.HasPrefix(target, "http://") { // proxy form: let the browser ask for the password
			io.WriteString(cw, "HTTP/1.1 407 Proxy Authentication Required\r\nSrn-Error: authentication_required\r\nProxy-Authenticate: Basic realm=\"SRN bridge (password = bridge token)\"\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
			return
		}
		io.WriteString(cw, "HTTP/1.1 403 Forbidden\r\nSrn-Error: authentication_required\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
		return
	}
	if auth == nil {
		authenticated()
		if err := c.SetDeadline(time.Time{}); err != nil {
			return
		}
		r.lr.R = idleReader{c, bridgeIdle}
	}
	if method == "CONNECT" { // no tunnels: only http://<id>.srn/ requests
		cw.reply(405, "SRN bridge: CONNECT is not supported\n")
		return
	}
	n, code, err := requestBodyLen(h)
	if err != nil {
		cw.reply(code, err.Error()+"\n")
		return
	}
	route, read := strings.CutPrefix(target, "/.srn/chain/")
	control, write := strings.CutPrefix(target, "/.srn/wallet/")
	if read || write {
		if p.walletActive.Add(1) > 8 {
			p.walletActive.Add(-1)
			cw.local(503, "application/json", `{"error":"Wallet busy. Try again."}`)
			return
		}
		defer p.walletActive.Add(-1)
		// Read exactly the declared body before this watcher takes ownership of the reader.
		watch := func() context.Context {
			qctx, stop := context.WithTimeout(ctx, budget)
			c.SetDeadline(time.Now().Add(budget))
			go func() { r.br.ReadByte(); stop() }()
			return qctx
		}
		local, lok := c.LocalAddr().(*net.TCPAddr)
		remote, rok := c.RemoteAddr().(*net.TCPAddr)
		switch {
		case p.Token == "" || !lok || !rok || !local.IP.IsLoopback() || !remote.IP.IsLoopback():
			cw.reply(403, "authenticated loopback required")
		case len(h.Values("Origin")) != 0 || len(h.Values("Sec-Fetch-Mode")) != 0:
			cw.reply(403, "browser-internal request required")
		case write && (auth == nil || p.WalletControl == nil):
			cw.reply(403, "native wallet authentication required")
		case write:
			if method != "POST" || n < 2 || n > 2048 {
				cw.reply(400, "bounded wallet POST required")
				return
			}
			body := make([]byte, n)
			if _, err := io.ReadFull(r.br, body); err != nil {
				return
			}
			code, result := p.WalletControl(watch(), control, body)
			cw.local(code, "application/json; charset=utf-8", string(result))
		case method != "GET":
			cw.reply(405, "GET required")
		case n != 0:
			cw.reply(400, "request body is not accepted")
		case p.ChainQuery == nil:
			cw.local(502, "application/json; charset=utf-8", `{"error":"chain node unavailable"}`)
		default:
			code, body := p.ChainQuery(watch(), route)
			cw.local(code, "application/json; charset=utf-8", string(body))
		}
		return
	}
	expect100 := false
	if e := h.Get("Expect"); e != "" {
		if !strings.EqualFold(e, "100-continue") {
			cw.reply(417, "expectation failed\n")
			return
		}
		expect100 = true
	}
	copyBody := func(w io.Writer) { io.CopyN(w, r.br, n) }
	if auth != nil {
		upload := watchSignedClient(ctx, cancel, r.br, n)
		defer func() {
			cancel()
			c.Close()
			upload.discard()
		}()
		copyBody = upload.writeTo
	}
	var hostID, pathQ, name string
	if strings.HasPrefix(target, "http://") { // proxy form
		u, err := url.Parse(target)
		if err != nil {
			cw.reply(400, "bad request\n")
			return
		}
		hostID, pathQ = u.Hostname(), u.RequestURI()
		if selfHost(hostID) {
			p.refuseSelf(cw, hostID)
			return
		}
		if _, err := ParseHostID(hostID); err != nil { // http://<name>.srn/ (host names are case-insensitive)
			if n := strings.TrimSuffix(strings.ToLower(hostID), ".srn"); n != strings.ToLower(hostID) && names.Valid(n) == nil {
				name = n
			}
		}
	} else if seg := strings.SplitN(strings.TrimPrefix(target, "/"), "/", 2); selfHost(seg[0]) {
		p.refuseSelf(cw, seg[0])
		return
	} else if seg := strings.SplitN(strings.TrimPrefix(target, "/"), "/", 2); len(seg[0]) == 52 || names.Valid(seg[0]) == nil { // path form
		hostID, pathQ = seg[0], "/"
		if len(seg) == 2 {
			pathQ = "/" + seg[1]
		}
		if names.Valid(seg[0]) == nil {
			name = seg[0] // never a raw id: names.Valid rejects 52 base32 chars (names.LooksLikeID)
		}
	} else {
		body := "SRN browser bridge. Open http://" + c.LocalAddr().String() + "/<52-char server id>/ or http://" + c.LocalAddr().String() + "/<srn name>/, or use this as an HTTP proxy for http://<id>.srn/ and http://<name>.srn/\n"
		cw.reply(200, body)
		return
	}
	var id ident.ID
	var res *names.Resolution
	if name != "" {
		if !validTarget(pathQ) {
			cw.reply(400, "")
			return
		}
		if p.ResolveName == nil {
			cw.problem(502, "name_lookup_disabled", "SRN: name not found: this bridge started without name lookup\n")
			return
		}
		if res, err = awaitLookup(ctx, name, p.ResolveName); err != nil || res == nil || !res.Verified {
			p.log("bridge_error", map[string]any{"name": name, "error": fmt.Sprint(err)})
			switch {
			case errors.Is(err, names.ErrLookupFailed):
				cw.problem(502, "name_lookup_failed", "SRN: the directory couldn't be reached. Try again.\n")
			case errors.Is(err, names.ErrNoRecord):
				cw.problem(502, "name_no_record", "SRN: name not found: no site record in the directory\n")
			case errors.Is(err, names.ErrNotFound):
				cw.problem(502, "name_not_found_chain", "SRN: name not found: the chain has no active registration\n")
			case isTimeout(err):
				cw.problem(502, "timeout", "SRN: name lookup timed out\n")
			default:
				cw.problem(502, "name_unverified", "SRN: name record not verifiable\n")
			}
			return
		}
		id = res.ServerID
	} else if id, err = ParseHostID(hostID); err != nil || !validTarget(pathQ) {
		cw.reply(400, "")
		return
	}
	// A verified record's endpoint hints are tried first. They come from the
	// name owner, not from this machine's user, so they get the same
	// public-address rule as DHT endpoints.
	var tc *transport.Conn
	privateOnly := res != nil && len(res.Endpoints) > 0
	if res != nil {
		for _, ep := range res.Endpoints {
			if !p.AllowPrivate {
				pub, err := publicWebEndpoint(ctx, ep)
				if err != nil {
					privateOnly = privateOnly && errors.Is(err, errNonPublicAddress)
					p.log("bridge_error", map[string]any{"name": name, "endpoint": ep, "error": "record endpoint refused: " + err.Error()})
					continue
				}
				ep = pub
			}
			privateOnly = false
			if c, err := p.open(ctx, id, ep); err == nil {
				tc = c
				break
			} else {
				p.log("bridge_error", map[string]any{"name": name, "server": id.String(), "endpoint": ep, "error": err.Error()})
			}
		}
	}
	if tc == nil {
		var ok bool
		if tc, ok = p.dialByID(ctx, cw, id, privateOnly); !ok {
			return
		}
	}
	defer tc.Close()
	if ctx.Err() != nil {
		return
	}
	if values, present := h[HdrExpectPeer]; present {
		if len(values) != 1 || values[0] != HostID(tc.Peer.ID()) {
			// The authenticated peer changed. Do not send any HTTP bytes to it.
			fmt.Fprintf(cw, "HTTP/1.1 412 Precondition Failed\r\nSrn-Error: peer_changed\r\n%sContent-Length: 0\r\nConnection: close\r\n\r\n", p.identityHeaders(tc, name, res, auth, 412, sha256.New().Sum(nil)))
			return
		}
		if res != nil && (res.Name != name || res.Fresh(time.Now()) != nil) {
			cw.problem(502, "name_unverified", "SRN: name record not verifiable\n")
			return
		}
	}
	p.log("bridge", map[string]any{"server": id.String(), "name": name, "path": pathQ, "session": fmt.Sprintf("%x", tc.SID[:8])})
	p.forward(cw, copyBody, tc, method, pathQ, proto, h, n, expect100, id, name, res)
}

// Reserve storage as bytes arrive. An idle response holds only the blocks it
// already filled. A full budget rejects the next allocation without waiting.
const signedBlockSize = 32 << 10
const signedBudget = 128 << 20
const signedDeadline = 95 * time.Second

var signedBytes atomic.Int64

type signedBody struct {
	blocks [][]byte
	size   int
	digest hash.Hash
}

func (b *signedBody) Write(p []byte) (int, error) {
	if len(p) > maxBody-b.size {
		return 0, ErrBodyTooLarge
	}
	used := 0
	for used < len(p) {
		if b.size%signedBlockSize == 0 {
			if signedBytes.Add(signedBlockSize) > signedBudget {
				signedBytes.Add(-signedBlockSize)
				return used, errors.New("web: signed response budget exhausted")
			}
			b.blocks = append(b.blocks, make([]byte, 0, signedBlockSize))
		}
		i := len(b.blocks) - 1
		n := min(len(p)-used, signedBlockSize-len(b.blocks[i]))
		b.blocks[i] = append(b.blocks[i], p[used:used+n]...)
		b.digest.Write(p[used : used+n])
		used += n
		b.size += n
	}
	return used, nil
}

func (b *signedBody) release() {
	signedBytes.Add(-int64(len(b.blocks)) * signedBlockSize)
	b.blocks = nil
}

type bridgeAuth struct {
	client, server string
	serverKey      []byte
}

func bridgeMAC(key []byte, message string) []byte {
	mac := hmac.New(sha256.New, key)
	io.WriteString(mac, message)
	return mac.Sum(nil)
}

// Read only the bytes of the current handshake field. In particular, do not
// prefetch a pipelined HTTP request while validating the client's proof.
func (p *Proxy) authenticateBridge(r *headReader, w io.Writer) (*bridgeAuth, error) {
	const prefix = "SRNAUTH1 "
	raw := r.lr.R
	var start [len(prefix)]byte
	n, _ := io.ReadFull(raw, start[:])
	if string(start[:n]) != prefix {
		// Count these bytes toward the legacy HTTP head limit as usual.
		r.lr.R = io.MultiReader(bytes.NewReader(start[:n]), raw)
		return nil, nil
	}
	if !ChallengeToken(p.Token) {
		return nil, errMalformed
	}
	var hello [32 + 2]byte
	if _, err := io.ReadFull(raw, hello[:]); err != nil {
		return nil, err
	}
	client := string(hello[:32])
	if string(hello[32:]) != "\r\n" || strings.Trim(client, "0123456789abcdef") != "" {
		return nil, errMalformed
	}
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return nil, err
	}
	a := &bridgeAuth{client: client, server: hex.EncodeToString(nonce[:]), serverKey: bridgeMAC([]byte(p.Token), "srn-bridge server v1")}
	if _, err := fmt.Fprintf(w, "SRNAUTH2 %s %x\r\n", a.server, bridgeMAC(a.serverKey, "s"+a.client+a.server)); err != nil {
		return nil, err
	}
	const final = "SRNAUTH3 "
	var confirm [len(final) + 64 + 2]byte
	if _, err := io.ReadFull(raw, confirm[:]); err != nil {
		return nil, err
	}
	clientKey := bridgeMAC([]byte(p.Token), "srn-bridge client v1")
	want := final + hex.EncodeToString(bridgeMAC(clientKey, "c"+a.server+a.client)) + "\r\n"
	if !hmac.Equal(confirm[:], []byte(want)) {
		return nil, errMalformed
	}
	return a, nil
}

// authorized reports whether the request carries the bridge token: in the
// Srn-Bridge-Token header (SRN Browser, Firefox build, curl) or as the password
// of proxy Basic auth (an ordinary browser using the bridge as its HTTP proxy;
// web pages cannot set Proxy-Authorization). The user name is ignored.
func (p *Proxy) authorized(h textproto.MIMEHeader) bool {
	if subtle.ConstantTimeCompare([]byte(h.Get(HdrToken)), []byte(p.Token)) == 1 {
		return true
	}
	scheme, cred, ok := strings.Cut(h.Get("Proxy-Authorization"), " ")
	if !ok || !strings.EqualFold(scheme, "Basic") {
		return false
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(cred))
	if err != nil {
		return false
	}
	_, pass, ok := strings.Cut(string(raw), ":")
	return ok && subtle.ConstantTimeCompare([]byte(pass), []byte(p.Token)) == 1
}

// refuseSelf answers a request for a .self host: the bridge never resolves
// or dials one (names.SelfTier), so the browser must answer it itself.
func (p *Proxy) refuseSelf(cw bridgeWriter, host string) {
	p.log("bridge_error", map[string]any{"name": host, "error": "refused: .self is browser-internal"})
	cw.reply(400, "SRN bridge: "+strings.ToLower(host)+" is in the browser-internal .self tier (settings.self, about.self, wallet.self, keys.self, log.self); the browser answers it itself, it is never resolved over the network\n")
}

// dialByID finds id's endpoint (static hint, or DHT with the public-address
// rule) and runs the pinned handshake. On failure it has already replied.
func (p *Proxy) open(ctx context.Context, id ident.ID, ep string) (*transport.Conn, error) {
	me := p.Me
	if p.Session != nil {
		var err error
		me, err = p.Session()
		if err != nil {
			return nil, err
		}
	}
	return openContext(ctx, me, id, ep, nil)
}

func isTimeout(err error) bool {
	var e net.Error
	return errors.As(err, &e) && e.Timeout()
}

func (w bridgeWriter) endpointProblem(err error) {
	switch {
	case errors.Is(err, errNonPublicAddress):
		w.problem(502, "site_private_address", "SRN: this site's endpoint is not a public Internet address\n")
	case errors.Is(err, errLegacyWebRelay):
		w.problem(502, "relay_unsupported", "SRN: "+err.Error()+"\n")
	case errors.Is(err, errWebNotParked):
		w.problem(502, "site_offline", "SRN: "+err.Error()+"\n")
	case errors.Is(err, errWebRelayFull):
		w.problem(503, "relay_busy", "SRN: "+err.Error()+"\n")
	case isTimeout(err):
		w.problem(502, "timeout", "SRN: the request timed out\n")
	default:
		// Do not reveal whether dialing or the pinned handshake failed.
		w.problem(502, "site_unreachable", "SRN: could not reach this server or verify its identity\n")
	}
}

func (p *Proxy) dialByID(ctx context.Context, cw bridgeWriter, id ident.ID, privateOnly bool) (*transport.Conn, bool) {
	ep, hinted := p.resolve(ctx, id)
	if ep == "" {
		if privateOnly {
			cw.endpointProblem(errNonPublicAddress)
		} else {
			cw.problem(502, "site_unreachable", "SRN: no endpoint found for this server id in the DHT\n")
		}
		return nil, false
	}
	if !p.AllowPrivate && (!hinted || strings.HasPrefix(ep, "relay:")) {
		pub, err := publicWebEndpoint(ctx, ep)
		if err != nil {
			p.forget(id)
			p.log("bridge_error", map[string]any{"server": id.String(), "endpoint": ep, "error": "endpoint refused: " + err.Error()})
			cw.endpointProblem(err)
			return nil, false
		}
		ep = pub
	}
	tc, err := p.open(ctx, id, ep)
	if err != nil {
		// The cause stays in the log: echoing dial and handshake errors would
		// tell a page which ports are open behind the bridge.
		p.forget(id)
		p.log("bridge_error", map[string]any{"server": id.String(), "endpoint": ep, "error": err.Error()})
		cw.endpointProblem(err)
		return nil, false
	}
	return tc, true
}

// forward relays one request over the verified session tc and the parsed,
// re-framed response back, adding the verified headers.
func (p *Proxy) forward(cw bridgeWriter, copyBody func(io.Writer), tc *transport.Conn, method, pathQ, proto string, h textproto.MIMEHeader, n int64, expect100 bool, id ident.ID, name string, res *names.Resolution) {
	auth := cw.auth
	// Re-emit the request in origin form, one request per connection.
	hop := hopByHop(h)
	var b strings.Builder
	fmt.Fprintf(&b, "%s %s %s\r\nHost: %s.srn\r\n", method, pathQ, proto, HostID(id))
	writeHeaders(&b, h, func(k string) bool {
		return hop(k) || k == "Host" || k == "Expect" || strings.HasPrefix(k, "Srn-Bridge-") || k == HdrExpectPeer
	})
	if _, has := h["Content-Length"]; has || n > 0 {
		fmt.Fprintf(&b, "Content-Length: %d\r\n", n)
	}
	b.WriteString("Connection: close\r\n\r\n")
	tw := newIdleWriter(tc, bridgeIdle)
	defer tw.Stop()
	if _, err := io.WriteString(tw, b.String()); err != nil {
		return
	}
	if n > 0 {
		if expect100 {
			io.WriteString(cw, "HTTP/1.1 100 Continue\r\n\r\n")
		}
		go copyBody(tw)
	}
	// Response: parsed and re-framed. 1xx heads are dropped, forged bridge
	// headers removed, the verified ones added.
	rr := newHeadReader(idleReader{tc, bridgeIdle})
	status, rcode, rh, err := rr.readResponse()
	var f framing
	if err == nil {
		f, err = responseFraming(method, rcode, rh)
	}
	if err != nil {
		p.log("bridge_error", map[string]any{"server": id.String(), "error": "bad response: " + err.Error()})
		cw.problem(502, "upstream_error", "SRN: the server sent an invalid HTTP response\n")
		return
	}
	drop := func(k string) bool {
		return k == HdrError || k == HdrVerifiedPeer || k == HdrVerifiedName || k == HdrExpectPeer || strings.HasPrefix(k, "Srn-Bridge-")
	}
	if auth == nil {
		relayResponse(cw, rr.br, status, rh, f, drop, p.identityHeaders(tc, name, res, nil, rcode, nil))
		return
	}
	body := signedBody{digest: sha256.New()}
	defer body.release()
	err = readBoundedBody(&body, rr.br, f, maxBody)
	if err != nil {
		cw.problem(502, "upstream_error", "SRN: invalid or oversized response body\n")
		return
	}
	f.chunked = false
	if f.body {
		f.length = int64(body.size)
	}
	extra := p.identityHeaders(tc, name, res, auth, rcode, body.digest.Sum(nil))
	if _, err := io.WriteString(cw, relayHead(status, rh, f, drop, extra)); err == nil {
		for _, block := range body.blocks {
			if _, err := cw.Write(block); err != nil {
				break
			}
		}
	}
}

func (p *Proxy) identityHeaders(tc *transport.Conn, name string, res *names.Resolution, auth *bridgeAuth, status int, bodyDigest []byte) string {
	peer := HostID(tc.Peer.ID())
	extra := fmt.Sprintf("%s: %s\r\n%s: %x\r\n", HdrVerifiedPeer, peer, HdrSession, tc.SID[:8])
	verifiedName := ""
	// Srn-Verified-Name only when the request named a name, its resolution was
	// verified, the handshake authenticated exactly the id that record names,
	// and the record is still within its lifetime right now (names v0.2: the
	// expiry is checked again just before the header is sent).
	if name != "" && res != nil && res.Verified && res.Name == name && tc.Peer.ID() == res.ServerID && res.Fresh(time.Now()) == nil {
		extra += fmt.Sprintf("%s: %s\r\n", HdrVerifiedName, name)
		verifiedName = name
	}
	return extra + auth.proofHeaders(status, peer, verifiedName, bodyDigest)
}

func (auth *bridgeAuth) proofHeaders(status int, peer, name string, bodyDigest []byte) string {
	if auth == nil {
		return ""
	}
	digest := hex.EncodeToString(bodyDigest)
	proof := bridgeMAC(auth.serverKey, fmt.Sprintf("r%s%s%03d%s%s%s", auth.server, auth.client, status, peer, name, digest))
	return fmt.Sprintf("%s: %s\r\n%s: %x\r\n", HdrDigest, digest, HdrProof, proof)
}
