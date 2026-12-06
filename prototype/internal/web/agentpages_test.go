package web

import (
	"encoding/json"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"srn/internal/ident"
	"srn/internal/netx"
	"srn/internal/transport"
)

// signedServer runs srv (Sess set to srvSess) over SRN/0.1 and returns its address.
func signedServer(t *testing.T, srvSess *ident.Session, srv *Server) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	srv.Sess = srvSess
	go netx.Serve(ln, srvSess, nil, func(c *transport.Conn) { netx.ServeRPC(c, srv.Handle) })
	return ln.Addr().String()
}

func agentSite(t *testing.T) string {
	dir := t.TempDir()
	w := func(name, body string) {
		p := filepath.Join(dir, name)
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	w("index.html", `<!doctype html><html><head><title>Home</title><style>p{}</style><script>alert(1)</script></head>
<body><nav><a href="/">Home</a></nav><h1>Home</h1><p>Hello <b>agents</b>. See <a href="docs/a.html">the docs</a>.</p>
<ul><li>one</li><li>two</li></ul><footer>footer text</footer></body></html>`)
	w("docs/a.html", `<html><head><title>A page</title></head><body><p>html body of a</p></body></html>`)
	w("docs/a.md", "# A page\n\nThe site's own Markdown for a.\n")
	w("b.html", `<html><head><title>B</title></head><body><p>b in html</p></body></html>`)
	w("b.txt", "B as the site's own text.\n")
	w("hidden.html", `<html><head><title>H</title><meta name="robots" content="noindex"></head><body><p>secret-ish</p></body></html>`)
	w("notes.md", "# Notes\n\n*some* notes\n")
	w(".well-known/agent.json", `{"name":"Test site","description":"for tests","services":[{"name":"wallet.svc","schemas":["srn.wallet.v1"]}]}`)
	return dir
}

func TestNegotiate(t *testing.T) {
	browser := "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8"
	for _, c := range []struct {
		format, accept, want string
	}{
		{"", "", ""},
		{"", "*/*", ""},
		{"", browser, ""},
		{"", "text/markdown", "md"},
		{"", "text/x-markdown", "md"},
		{"", "text/plain", "txt"},
		{"", "text/markdown, text/html;q=0.5", "md"},
		{"", "text/html, text/markdown", ""},
		{"", "text/html;q=0.5, text/markdown;q=0.9", "md"},
		{"", "text/markdown;q=0.5, text/plain", "txt"},
		{"", "text/markdown, text/plain", "md"},
		{"", "text/markdown;q=0", ""},
		{"", "text/markdown;q=bogus", ""},
		{"", "*/*;q=0.9, text/markdown;q=0.8", ""},
		{"md", browser, "md"},
		{"txt", "text/markdown", "txt"},
		{"html", "text/markdown", ""},
	} {
		var acc []string
		if c.accept != "" {
			acc = []string{c.accept}
		}
		if got := Negotiate(c.format, acc); got != c.want {
			t.Errorf("Negotiate(%q, %q) = %q, want %q", c.format, c.accept, got, c.want)
		}
	}
}

// One site, many clients: browsers get HTML, agents get Markdown or text
// (the site's own twins win), every response is signed and verifies against
// the handshake certificate, and the manifest lists the pages.
func TestAgentPagesOverSRN(t *testing.T) {
	srvSess, me := sess(t, 31), sess(t, 32)
	addr := signedServer(t, srvSess, &Server{Dir: agentSite(t)})
	get := func(pathQ, accept string) *Response {
		t.Helper()
		r, err := FetchWith(me, &URL{ID: srvSess.ID(), Hint: addr, PathQ: pathQ, HostName: HostID(srvSess.ID()) + ".srn"}, nil, nil, FetchOptions{Accept: accept})
		if err != nil {
			t.Fatalf("%s: %v", pathQ, err)
		}
		if _, err := VerifyResponse(r); err != nil {
			t.Fatalf("%s (%s): signature: %v", pathQ, accept, err)
		}
		return r
	}
	host := "srn://" + HostID(srvSess.ID())

	r := get("/", "text/html,*/*;q=0.8")
	if ct := r.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/html") || !strings.Contains(string(r.Body), "<script>") || r.Header.Get("Vary") != "Accept" {
		t.Fatalf("browser: %s %q", ct, r.Body)
	}
	for _, pq := range []string{"/", "/?format=md"} {
		acc := "text/markdown"
		if pq != "/" {
			acc = ""
		}
		r = get(pq, acc)
		md := string(r.Body)
		if r.Header.Get("Content-Type") != ctMarkdown || !strings.HasPrefix(md, "# Home") || !strings.Contains(md, "**agents**") ||
			!strings.Contains(md, "("+host+"/docs/a.html)") || strings.Contains(md, "alert") || strings.Contains(md, "footer text") {
			t.Fatalf("markdown %s: %q", pq, md)
		}
	}
	if r = get("/docs/a.html", "text/markdown"); string(r.Body) != "# A page\n\nThe site's own Markdown for a.\n" {
		t.Fatalf("md twin did not win: %q", r.Body)
	}
	if r = get("/docs/a.html", "text/plain"); r.Header.Get("Content-Type") != ctText || strings.Contains(string(r.Body), "#") || !strings.Contains(string(r.Body), "own Markdown for a") {
		t.Fatalf("text from md twin: %q", r.Body)
	}
	if r = get("/b.html?format=txt", ""); string(r.Body) != "B as the site's own text.\n" {
		t.Fatalf("txt twin did not win: %q", r.Body)
	}
	if r = get("/notes.md", ""); r.Header.Get("Content-Type") != ctMarkdown || string(r.Body) != "# Notes\n\n*some* notes\n" {
		t.Fatalf("md file: %s %q", r.Header.Get("Content-Type"), r.Body)
	}
	if r = get("/hidden.html", "text/markdown"); r.Header.Get("X-Robots-Tag") != "noindex" {
		t.Fatalf("noindex lost in conversion: %v", r.Header)
	}
	if r = get("/nope.html", "text/markdown"); r.Code != 404 {
		t.Fatalf("404 expected: %d", r.Code)
	}

	r = get(ManifestPath, "")
	var m Manifest
	if err := json.Unmarshal(r.Body, &m); err != nil || r.Header.Get("Content-Type") != ctJSON {
		t.Fatalf("manifest: %v %q", err, r.Body)
	}
	if m.Host != HostID(srvSess.ID()) || m.Name != "Test site" || len(m.Services) != 1 || m.Services[0].Name != "wallet.svc" {
		t.Fatalf("manifest fields: %+v", m)
	}
	paths := map[string]ManifestPage{}
	for _, p := range m.Pages {
		paths[p.Path] = p
	}
	if paths["/"].Title != "Home" || paths["/docs/a.html"].Markdown != "/docs/a.md" || paths["/b.html"].Markdown != "/b.html?format=md" {
		t.Fatalf("manifest pages: %+v", m.Pages)
	}

	// The certificate at CertPath is the handshake's, and the header names it.
	r = get(CertPath, "")
	cert, err := ident.DecodeCert(r.Body)
	if err != nil || cert.ID() != srvSess.ID() || r.Header.Get(HdrContentCert) != CertHeader(cert) {
		t.Fatalf("cert: %v %q", err, r.Header.Get(HdrContentCert))
	}

	// Tampering with what was served breaks the proof.
	r = get("/", "text/markdown")
	r.Body = append([]byte(nil), r.Body...)
	r.Body[0] ^= 1
	if _, err := VerifyResponse(r); err == nil {
		t.Fatal("tampered body verified")
	}
	r = get("/", "text/markdown")
	r.Target = "/other"
	if _, err := VerifyResponse(r); err == nil {
		t.Fatal("signature verified for another path")
	}
	r = get("/", "text/markdown")
	r.PeerCert, r.PeerID = sess(t, 33).Cert, sess(t, 33).ID()
	if _, err := VerifyResponse(r); err == nil {
		t.Fatal("signature verified against another server's certificate")
	}
}

// Upstream mode: the server signs what the app sends and removes signature
// headers the app tries to set; streamed answers are marked unsigned.
func TestUpstreamSigned(t *testing.T) {
	srvSess, me := sess(t, 34), sess(t, 35)
	fetch := func(resp string) *Response {
		t.Helper()
		up, _ := upstreamOnce(t, resp)
		addr := signedServer(t, srvSess, &Server{Upstream: up})
		r, err := Fetch(me, &URL{ID: srvSess.ID(), Hint: addr, PathQ: "/x?y=1", HostName: "x.srn"}, nil)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	r := fetch("HTTP/1.1 200 OK\r\nContent-Type: text/plain\r\nSrn-Content-Sig: v=1; forged\r\nContent-Length: 5\r\n\r\nhello")
	if s, err := VerifyResponse(r); err != nil || string(r.Body) != "hello" || strings.Contains(strings.Join(r.Header.Values(HdrContentSig), ","), "forged") || s.Target != "/x?y=1" {
		t.Fatalf("length body: %v %q %v", err, r.Body, r.Header)
	}
	r = fetch("HTTP/1.1 200 OK\r\nContent-Type: text/plain\r\nTransfer-Encoding: chunked\r\n\r\n3\r\nabc\r\n2\r\nde\r\n0\r\n\r\n")
	if _, err := VerifyResponse(r); err != nil || string(r.Body) != "abcde" {
		t.Fatalf("chunked body: %v %q", err, r.Body)
	}
	r = fetch("HTTP/1.1 200 OK\r\nContent-Type: text/event-stream\r\nTransfer-Encoding: chunked\r\n\r\n3\r\nabc\r\n0\r\n\r\n")
	if _, err := VerifyResponse(r); err != ErrUnsigned || r.Header.Get(HdrContentUnsigned) != "stream" || string(r.Body) != "abc" {
		t.Fatalf("event stream: %v %v %q", err, r.Header, r.Body)
	}
}

// A chunked upstream body larger than the signing buffer is streamed whole,
// unsigned and re-chunked, not cut off.
func TestSpillBuffer(t *testing.T) {
	var out strings.Builder
	started := false
	sb := &spillBuffer{limit: 4, start: func(b []byte, reason string) (io.Writer, error) {
		started = true
		out.WriteString("[" + string(b) + "|" + reason + "]")
		return &out, nil
	}}
	sb.Write([]byte("ab"))
	sb.Write([]byte("cd"))
	if started || sb.buf.String() != "abcd" {
		t.Fatal("spilled before the limit")
	}
	sb.Write([]byte("e"))
	sb.Write([]byte("fg"))
	if !started || out.String() != "[abcd|too-large]efg" {
		t.Fatalf("spill: %q", out.String())
	}
}

// App mode answers in process and is signed like files.
func TestAppMode(t *testing.T) {
	srvSess, me := sess(t, 36), sess(t, 37)
	app := func(r *Request) *Reply {
		return &Reply{Code: 200, ContentType: "text/plain", Body: []byte("app:" + r.Target + ":" + r.Client.Short())}
	}
	addr := signedServer(t, srvSess, &Server{App: app})
	r, err := Fetch(me, &URL{ID: srvSess.ID(), Hint: addr, PathQ: "/q?a=b", HostName: "x.srn"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyResponse(r); err != nil || string(r.Body) != "app:/q?a=b:"+me.ID().Short() {
		t.Fatalf("%v %q", err, r.Body)
	}
	if _, err := (&Server{App: app, Dir: "x"}).Handle(nil, "web.open", nil); err == nil {
		t.Fatal("two modes accepted")
	}
}

// Review round 1 regressions (Sol and Opus reviews).
func TestAgentPagesReviewFixes(t *testing.T) {
	if got := Negotiate("", []string{"*/*;q=0.9, text/*;q=0.1, text/markdown;q=0.5"}); got != "md" {
		t.Errorf("most specific range: got %q", got)
	}
	if got := Negotiate("", []string{"text/*;q=0.5, text/markdown;q=0.5"}); got != "md" {
		t.Errorf("tie with text/*: got %q", got)
	}
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "docs"), 0o755)
	os.WriteFile(filepath.Join(dir, "draft.html"), []byte(`<html><head><meta name="robots" content="noindex"><title>D</title></head><body>draft</body></html>`), 0o644)
	os.WriteFile(filepath.Join(dir, "draft.md"), []byte("# D\n\ndraft\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "docs", "index.html"), []byte(`<html><body><a href="next.html">next</a></body></html>`), 0o644)
	os.WriteFile(filepath.Join(dir, "Guide.HTML"), []byte(`<title>Guide</title>`), 0o644)
	os.WriteFile(filepath.Join(dir, "intro.markdown"), []byte("# Intro\n"), 0o644)
	srvSess, me := sess(t, 38), sess(t, 39)
	addr := signedServer(t, srvSess, &Server{Dir: dir})
	get := func(pathQ string) *Response {
		r, err := FetchWith(me, &URL{ID: srvSess.ID(), Hint: addr, PathQ: pathQ, HostName: "x.srn"}, nil, nil, FetchOptions{})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	// A Markdown twin fetched directly keeps its HTML page's noindex.
	if r := get("/draft.md"); r.Header.Get("X-Robots-Tag") != "noindex" {
		t.Errorf("twin lost noindex: %v", r.Header)
	}
	// A directory index reached without its slash resolves links inside it.
	if r := get("/docs?format=md"); !strings.Contains(string(r.Body), "srn://"+HostID(srvSess.ID())+"/docs/next.html") {
		t.Errorf("slashless directory links: %q", r.Body)
	}
	m, err := BuildManifest(dir, srvSess.ID())
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, p := range m.Pages {
		got[p.Path] = p.Markdown
	}
	if got["/Guide.HTML"] != "/Guide.HTML?format=md" || got["/intro.markdown"] != "/intro.markdown" {
		t.Errorf("manifest extensions: %v", got)
	}
	m2 := &Manifest{}
	applySiteManifest(m2, []byte(`{"pages":[{"path":"/guide?lang=en"}]}`))
	if len(m2.Pages) != 1 || m2.Pages[0].Markdown != "/guide?format=md&lang=en" {
		t.Errorf("override query: %+v", m2.Pages)
	}
	// Authored Markdown: reference links count, indented code does not.
	p := ParseMarkdown("# T\n\nSee [Manual][manual].\n\n    [Example](/code)\n\n[manual]: /manual.html \"M\"\n", "srn://site/")
	if len(p.Links) != 1 || p.Links[0] != "srn://site/manual.html" {
		t.Errorf("markdown links: %v", p.Links)
	}
}

// An upstream that lists Content-Type in Connection: the relay drops the
// header, so the signature must cover the empty type the client sees.
func TestUpstreamHopByHopContentType(t *testing.T) {
	srvSess, me := sess(t, 40), sess(t, 41)
	up, _ := upstreamOnce(t, "HTTP/1.1 200 OK\r\nConnection: Content-Type\r\nContent-Type: text/html\r\nContent-Length: 2\r\n\r\nok")
	addr := signedServer(t, srvSess, &Server{Upstream: up})
	r, err := Fetch(me, &URL{ID: srvSess.ID(), Hint: addr, PathQ: "/", HostName: "x.srn"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyResponse(r); err != nil || r.Header.Get("Content-Type") != "" {
		t.Fatalf("%v %v", err, r.Header)
	}
}

// A slow upstream stream is not held back for signing: after spillAfter it
// flows unsigned, marked as a stream.
func TestUpstreamSlowStreamFlows(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		buf := make([]byte, 4096)
		c.Read(buf)
		io.WriteString(c, "HTTP/1.1 200 OK\r\nContent-Type: application/x-ndjson\r\nTransfer-Encoding: chunked\r\n\r\n3\r\nab\n\r\n")
		time.Sleep(spillAfter + time.Second)
		io.WriteString(c, "3\r\ncd\n\r\n0\r\n\r\n")
	}()
	srvSess, me := sess(t, 42), sess(t, 43)
	addr := signedServer(t, srvSess, &Server{Upstream: ln.Addr().String()})
	r, err := Fetch(me, &URL{ID: srvSess.ID(), Hint: addr, PathQ: "/", HostName: "x.srn"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if string(r.Body) != "ab\ncd\n" || r.Header.Get(HdrContentUnsigned) != "stream" || r.Header.Get(HdrContentSig) != "" {
		t.Fatalf("%q %v", r.Body, r.Header)
	}
}

// A stored proof verifies offline, and only for the bytes served.
func TestProofFile(t *testing.T) {
	srvSess, me := sess(t, 44), sess(t, 45)
	addr := signedServer(t, srvSess, &Server{Dir: agentSite(t)})
	r, err := FetchWith(me, &URL{ID: srvSess.ID(), Hint: addr, PathQ: "/?format=md", HostName: "x.srn"}, nil, nil, FetchOptions{})
	if err != nil {
		t.Fatal(err)
	}
	pf, err := NewProofFile("srn://x/?format=md", r)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(pf)
	var back ProofFile
	json.Unmarshal(b, &back)
	if sig, err := back.Verify(); err != nil || sig.Host != srvSess.ID() {
		t.Fatalf("stored proof: %v", err)
	}
	back.Body = append([]byte(nil), back.Body...)
	back.Body[0] ^= 1
	if _, err := back.Verify(); err == nil {
		t.Fatal("edited proof verified")
	}
}

// PublicOnly refuses loopback and private endpoints before dialing.
func TestFetchPublicOnly(t *testing.T) {
	srvSess := sess(t, 46)
	addr := signedServer(t, srvSess, &Server{Dir: t.TempDir()})
	for _, hint := range []string{addr, "localhost:" + strings.Split(addr, ":")[1], "10.0.0.1:1"} {
		_, err := FetchWith(sess(t, 47), &URL{ID: srvSess.ID(), Hint: hint, PathQ: "/", HostName: "x.srn"}, nil, nil, FetchOptions{PublicOnly: true})
		if err == nil || !strings.Contains(err.Error(), "no public endpoint") {
			t.Errorf("%s: %v", hint, err)
		}
	}
}

// Spec §5b.1 quotes these (16 KiB body).
func BenchmarkSignContent(b *testing.B) {
	s := csSess(&testing.T{}, 9)
	body := make([]byte, 16<<10)
	for i := 0; i < b.N; i++ {
		if _, err := SignContent(s, "/", 200, "text/html", body, time.Now()); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkVerifyContent(b *testing.B) {
	s := csSess(&testing.T{}, 9)
	body := make([]byte, 16<<10)
	h, _ := SignContent(s, "/", 200, "text/html", body, time.Now())
	for i := 0; i < b.N; i++ {
		if _, err := VerifyContent(s.Cert, "/", 200, "text/html", body, h); err != nil {
			b.Fatal(err)
		}
	}
}

// Review round 2: /docs/index.html keeps its own base; a public .html does
// not hide a noindex .htm sibling from a twin; page.markdown is a twin;
// application/xhtml+xml does not outrank an explicit text/html q.
func TestAgentPagesReviewFixes2(t *testing.T) {
	if got := Negotiate("", []string{"text/html;q=0.1, application/xhtml+xml, text/markdown;q=0.5"}); got != "md" {
		t.Errorf("xhtml overrode text/html: %q", got)
	}
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "docs"), 0o755)
	os.WriteFile(filepath.Join(dir, "docs", "index.html"), []byte(`<a href="next.html">n</a>`), 0o644)
	os.WriteFile(filepath.Join(dir, "p.html"), []byte(`<title>P</title>`), 0o644)
	os.WriteFile(filepath.Join(dir, "p.htm"), []byte(`<meta name="robots" content="noindex">`), 0o644)
	os.WriteFile(filepath.Join(dir, "p.md"), []byte("# P\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "g.html"), []byte(`<title>G</title>`), 0o644)
	os.WriteFile(filepath.Join(dir, "g.markdown"), []byte("# G from markdown\n"), 0o644)
	srvSess, me := sess(t, 48), sess(t, 49)
	addr := signedServer(t, srvSess, &Server{Dir: dir})
	get := func(pathQ string) *Response {
		r, err := FetchWith(me, &URL{ID: srvSess.ID(), Hint: addr, PathQ: pathQ, HostName: "x.srn"}, nil, nil, FetchOptions{})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	if r := get("/docs/index.html?format=md"); !strings.Contains(string(r.Body), "/docs/next.html)") {
		t.Errorf("index.html base: %q", r.Body)
	}
	if r := get("/p.md"); r.Header.Get("X-Robots-Tag") != "noindex" {
		t.Error("noindex .htm sibling ignored")
	}
	if r := get("/g.html?format=md"); string(r.Body) != "# G from markdown\n" {
		t.Errorf(".markdown twin: %q", r.Body)
	}
	m, _ := BuildManifest(dir, srvSess.ID())
	for _, p := range m.Pages {
		if p.Path == "/g.html" && p.Markdown != "/g.markdown" {
			t.Errorf("manifest twin: %+v", p)
		}
	}
	// A list paragraph indented after a blank line keeps its link.
	if p := ParseMarkdown("- item\n\n    more [l](/l)\n", "srn://s/"); len(p.Links) != 1 {
		t.Errorf("list paragraph link lost: %v", p.Links)
	}
	if p := ParseMarkdown("> [q]: /quoted\n", "srn://s/"); len(p.Links) != 1 {
		t.Errorf("quoted definition: %v", p.Links)
	}
	// Footnotes are text, not link definitions; nested list items keep links.
	md := "A claim.[^1]\n\n[^1]: Source: the 2024 audit report.\n\n- item\n\n    - [nested](/nested)\n\n1. step\n\n    See [details](/details).\n"
	if p := ParseMarkdown(md, "srn://s/"); len(p.Links) != 2 || !strings.Contains(p.Text, "2024 audit report") {
		t.Errorf("footnote / nested lists: %v %q", p.Links, p.Text)
	}
}

// A slow Content-Length body also flows unsigned after spillAfter.
func TestUpstreamSlowLengthBody(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		buf := make([]byte, 4096)
		c.Read(buf)
		io.WriteString(c, "HTTP/1.1 200 OK\r\nContent-Type: text/plain\r\nContent-Length: 4\r\n\r\nab")
		time.Sleep(spillAfter + time.Second)
		io.WriteString(c, "cd")
	}()
	srvSess, me := sess(t, 50), sess(t, 51)
	addr := signedServer(t, srvSess, &Server{Upstream: ln.Addr().String()})
	r, err := Fetch(me, &URL{ID: srvSess.ID(), Hint: addr, PathQ: "/", HostName: "x.srn"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if string(r.Body) != "abcd" || r.Header.Get(HdrContentUnsigned) != "stream" || r.Header.Get("Content-Length") != "4" {
		t.Fatalf("%q %v", r.Body, r.Header)
	}
}

// Review round 3: code indented past a list item's content stays text; a
// directory named index.html keeps its own base.
func TestAgentPagesReviewFixes3(t *testing.T) {
	if p := ParseMarkdown("- item\n\n      [example](/code)\n", "srn://s/"); len(p.Links) != 0 || !strings.Contains(p.Text, "[example](/code)") {
		t.Errorf("list code: %v %q", p.Links, p.Text)
	}
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "docs", "index.html"), 0o755)
	os.WriteFile(filepath.Join(dir, "docs", "index.html", "index.html"), []byte(`<a href="next.html">n</a>`), 0o644)
	srvSess, me := sess(t, 52), sess(t, 53)
	addr := signedServer(t, srvSess, &Server{Dir: dir})
	r, err := FetchWith(me, &URL{ID: srvSess.ID(), Hint: addr, PathQ: "/docs/index.html?format=md", HostName: "x.srn"}, nil, nil, FetchOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(r.Body), "/docs/index.html/next.html)") {
		t.Errorf("directory named index.html: %q", r.Body)
	}
}
