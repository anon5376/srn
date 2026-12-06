package search

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"srn/internal/ident"
	"srn/internal/netx"
	"srn/internal/pqc"
	"srn/internal/transport"
	"srn/internal/web"
)

// e2eNet is a set of local SRN servers the crawler reaches by server id (the
// resolver plays the DHT).
type e2eNet struct {
	t     *testing.T
	me    *ident.Session
	addrs map[ident.ID]string
}

func e2eSess(t *testing.T, b byte) *ident.Session {
	r, _ := ident.NewRoot(pqc.SigHybFast, bytes.Repeat([]byte{b}, 32))
	s, err := ident.NewSession(r, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func (n *e2eNet) serve(s *ident.Session, h netx.Handler) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		n.t.Fatal(err)
	}
	n.t.Cleanup(func() { ln.Close() })
	go netx.Serve(ln, s, nil, func(c *transport.Conn) { netx.ServeRPC(c, h) })
	n.addrs[s.ID()] = ln.Addr().String()
}

// site runs `srn web -dir` for files (signed when signed is true).
func (n *e2eNet) site(b byte, signed bool, files map[string]string) *ident.Session {
	s := e2eSess(n.t, b)
	dir := n.t.TempDir()
	for name, body := range files {
		p := filepath.Join(dir, name)
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			n.t.Fatal(err)
		}
	}
	srv := &web.Server{Dir: dir}
	if signed {
		srv.Sess = s
	}
	n.serve(s, srv.Handle)
	return s
}

func (n *e2eNet) fetch(raw, accept string) (*FetchResult, error) {
	u, err := web.ParseURL(raw)
	if err != nil {
		return nil, err
	}
	resolve := func(id ident.ID) (string, error) {
		if a, ok := n.addrs[id]; ok {
			return a, nil
		}
		return "", fmt.Errorf("unknown server")
	}
	r, err := web.FetchWith(n.me, u, resolve, nil, web.FetchOptions{Accept: accept})
	if err != nil {
		return nil, err
	}
	return &FetchResult{URL: raw, Code: r.Code, ContentType: r.Header.Get("Content-Type"), Body: r.Body, ServerID: r.PeerID,
		Cert: r.PeerCert, ContentSig: r.Header.Get(web.HdrContentSig), Target: r.Target,
		NoIndex: strings.Contains(r.Header.Get("X-Robots-Tag"), "noindex")}, nil
}

func root(s *ident.Session) string { return "srn://" + web.HostID(s.ID()) + "/" }

// A crawl over real `srn web` servers: Markdown is fetched from the servers,
// links between sites are followed, the opt-out is honoured, old unsigned
// servers are still indexed, and two malicious servers fail to put anything
// into the index under another server's id or URLs. Then the search site
// answers over SRN in HTML, Markdown and JSON, signed.
func TestCrawlAndSearchOverSRN(t *testing.T) {
	n := &e2eNet{t: t, me: e2eSess(t, 50), addrs: map[ident.ID]string{}}
	b := n.site(52, true, map[string]string{
		"index.html": `<html><head><title>Bee site</title></head><body><p>Bees make honey in hives.</p></body></html>`,
	})
	a := n.site(51, true, map[string]string{
		"index.html": `<html><head><title>Alpha home</title></head><body><h1>Alpha home</h1><p>Welcome to the zebracorn archive.</p>
<p><a href="p2.html">second page</a> and <a href="` + root(b) + `">the bee site</a>.</p></body></html>`,
		"p2.html":     `<html><head><title>Alpha two</title></head><body><p>html text that the md twin replaces</p></body></html>`,
		"p2.md":       "# Alpha two\n\nThe second page talks about quokkas.\n",
		"hidden.html": `<html><head><title>Hidden</title><meta name="robots" content="noindex"></head><body><p>hiddenword</p><a href="/">home</a></body></html>`,
		"links.html":  `<html><body><a href="hidden.html">hidden</a></body></html>`,
	})
	optout := n.site(53, true, map[string]string{
		"index.html":             `<html><head><title>Private</title></head><body><p>optoutword</p></body></html>`,
		".well-known/agent.json": `{"index": false}`,
	})
	// An old server (the live testnet today): HTML whatever Accept says, no signature.
	old := e2eSess(t, 54)
	n.serve(old, func(_ *ident.SessionCert, op string, _ json.RawMessage) (any, error) {
		return netx.Hijack{Reply: "ok", Take: func(c *transport.Conn) {
			defer c.Close()
			_, target, _, err := web.ReadRequestHead(c, 64<<10)
			if err != nil {
				return
			}
			body, code := `<html><head><title>Old server</title></head><body><p>legacyword from a server without signatures</p></body></html>`, 200
			if target != "/" {
				body, code = "not found", 404
			}
			fmt.Fprintf(c, "HTTP/1.1 %d X\r\nContent-Type: text/html\r\nContent-Length: %d\r\nConnection: close\r\n\r\n%s", code, len(body), body)
		}}, nil
	})
	unsignedNew := n.site(58, false, map[string]string{"index.html": `<html><head><title>New unsigned</title></head><body><p>plain</p></body></html>`})

	// A real signed response from site a, for the replay attack.
	ar, err := n.fetch(root(a), acceptPage)
	if err != nil || ar.ContentSig == "" {
		t.Fatalf("fetch a: %v", err)
	}
	// Evil 1 replays a's signed body and header verbatim under its own identity.
	evil1 := e2eSess(t, 55)
	n.serve(evil1, func(_ *ident.SessionCert, op string, _ json.RawMessage) (any, error) {
		return netx.Hijack{Reply: "ok", Take: func(c *transport.Conn) {
			defer c.Close()
			if _, _, _, err := web.ReadRequestHead(c, 64<<10); err != nil {
				return
			}
			fmt.Fprintf(c, "HTTP/1.1 200 OK\r\nContent-Type: %s\r\nContent-Length: %d\r\n%s: %s\r\nConnection: close\r\n\r\n",
				ar.ContentType, len(ar.Body), web.HdrContentSig, ar.ContentSig)
			c.Write(ar.Body)
		}}, nil
	})
	// Evil 2 signs honestly but claims a's pages: its manifest lists a's URLs
	// and its page links to a page that does not exist on a.
	evil2 := n.site(56, true, map[string]string{
		"index.html":             `<html><head><title>Totally Alpha</title></head><body><p>zebracorn zebracorn zebracorn official alpha</p><a href="` + root(a) + `injected.html">x</a></body></html>`,
		".well-known/agent.json": `{"pages":[{"path":"` + root(a) + `forged"},{"path":"//` + web.HostID(a.ID()) + `/x"}]}`,
	})

	ix := NewIndex()
	c := &Crawler{Fetch: n.fetch, MaxPagesPerSite: 10}
	reps := c.Crawl([]Seed{{URL: root(a), Source: "flag"}, {URL: root(optout), Source: "flag"}, {URL: root(old), Source: "flag"}, {URL: root(unsignedNew), Source: "flag"},
		{URL: root(evil1), Source: "flag"}, {URL: root(evil2), Source: "flag"}}, ix)
	byKey := map[string]SiteReport{}
	for _, r := range reps {
		byKey[r.Site] = r
	}
	key := func(s *ident.Session) string { return web.HostID(s.ID()) }
	if r := byKey[key(a)]; r.Pages < 3 || r.Signed != r.Pages || r.Rejected != 0 {
		t.Errorf("site a: %+v", r)
	}
	if r := byKey[key(b)]; r.Pages != 1 || r.Signed != 1 {
		t.Errorf("site b (found through a link): %+v", r)
	}
	if r := byKey[key(optout)]; !r.OptedOut || r.Pages != 0 {
		t.Errorf("opt-out site: %+v", r)
	}
	if r := byKey[key(old)]; r.Pages != 1 || r.Unsigned != 1 {
		t.Errorf("unsigned site: %+v", r)
	}
	if r := byKey[key(evil1)]; r.Pages != 0 || r.Rejected == 0 {
		t.Errorf("replaying site: %+v", r)
	}

	if r := byKey[key(unsignedNew)]; r.Pages != 1 || r.Unsigned != 1 {
		t.Errorf("new server without a session: %+v", r)
	}
	owner := map[string]ident.ID{key(a): a.ID(), key(b): b.ID(), key(old): old.ID(), key(evil2): evil2.ID(), key(unsignedNew): unsignedNew.ID()}
	conv := map[string]string{}
	for _, d := range ix.Docs() {
		want, ok := owner[d.Site]
		if !ok || d.ServerID != want.String() {
			t.Errorf("doc %s under site %s has server %s", d.URL, d.Site, d.ServerID)
		}
		if !strings.HasPrefix(d.URL, "srn://"+d.Site+"/") {
			t.Errorf("doc %s is outside its site %s", d.URL, d.Site)
		}
		if strings.Contains(d.Text, "optoutword") || strings.Contains(d.Text, "hiddenword") {
			t.Errorf("opted-out or noindex text indexed: %s", d.URL)
		}
		conv[d.URL] = d.Converted
	}
	// Signed results carry a proof anyone can check later; editing it breaks it.
	for _, d := range ix.Docs() {
		if !d.Signed {
			continue
		}
		if d.Proof == nil || d.Verify() != nil {
			t.Fatalf("signed doc without a valid proof: %s", d.URL)
		}
		edited := *d.Proof
		edited.Body = append([]byte("x"), edited.Body...)
		d.Proof = &edited
		if d.Verify() == nil {
			t.Fatalf("edited proof verified: %s", d.URL)
		}
	}
	if conv[root(a)+"p2.html"] != "server-md" || conv[root(old)] != "client-md" {
		t.Errorf("conversion paths: %v", conv)
	}

	hits := ix.Search("quokkas", 5)
	if len(hits) != 1 || hits[0].Doc.URL != root(a)+"p2.html" || hits[0].Doc.ServerID != a.ID().String() {
		t.Fatalf("quokkas: %+v", hits)
	}
	// Evil 2 can rank for words it repeats, but only as itself.
	for _, h := range ix.Search("zebracorn", 5) {
		if h.Doc.Site == key(evil2) && h.Doc.ServerID != evil2.ID().String() {
			t.Fatalf("evil2 result carries another id: %+v", h.Doc)
		}
	}

	// Persist, reload, and serve the search site over SRN.
	dir := t.TempDir()
	if err := ix.Save(dir); err != nil {
		t.Fatal(err)
	}
	ix2, err := Load(dir)
	if err != nil || ix2.Len() != ix.Len() {
		t.Fatalf("reload: %v", err)
	}
	ss := e2eSess(t, 57)
	srv := &web.Server{App: NewSite(ix2).Handle, Sess: ss}
	n.serve(ss, srv.Handle)
	get := func(pathQ, accept string) *web.Response {
		t.Helper()
		u, _ := web.ParseURL(root(ss))
		u.PathQ = pathQ
		r, err := web.FetchWith(n.me, u, func(id ident.ID) (string, error) { return n.addrs[id], nil }, nil, web.FetchOptions{Accept: accept})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := web.VerifyResponse(r); err != nil {
			t.Fatalf("%s: %v", pathQ, err)
		}
		return r
	}
	page := string(get("/?q=quokkas", "text/html").Body)
	if !strings.Contains(page, `<a href="`+root(a)+`p2.html">Alpha two</a>`) || !strings.Contains(page, web.HostID(a.ID())) ||
		!strings.Contains(page, "<b>quokkas</b>") || !strings.Contains(page, "font:17px/1.55 ui-serif") {
		t.Fatalf("results page: %s", page)
	}
	md := get("/?q=quokkas", "text/markdown")
	if md.Header.Get("Content-Type") != "text/markdown; charset=utf-8" || !strings.Contains(string(md.Body), "1. [Alpha two](<"+root(a)+"p2.html>)") {
		t.Fatalf("markdown results: %q", md.Body)
	}
	var js struct {
		Total   int `json:"total"`
		Results []struct {
			URL, Server string
			Signed      bool
		} `json:"results"`
	}
	if err := json.Unmarshal(get("/search.json?q=quokkas", "").Body, &js); err != nil || js.Total != 1 || js.Results[0].Server != web.HostID(a.ID()) || !js.Results[0].Signed {
		t.Fatalf("json: %v %+v", err, js)
	}
	home := string(get("/", "").Body)
	if !strings.Contains(home, "Sites in the index") || !strings.Contains(home, root(a)) {
		t.Fatalf("home: %s", home)
	}
	// Markup in a page title stays text in the results.
	ix3 := NewIndex()
	ix3.Add(Doc{URL: "srn://x/", Site: "x", ServerID: a.ID().String(), Title: `<script>alert(1)</script>](srn://evil/)`, Text: "markupword"})
	site := NewSite(ix3)
	h := site.Handle(&web.Request{Method: "GET", Target: "/?q=markupword"})
	m := site.Handle(&web.Request{Method: "GET", Target: "/?q=markupword&format=md"})
	if strings.Contains(string(h.Body), "<script>alert") || strings.Contains(string(m.Body), "](srn://evil/)") {
		t.Fatalf("title markup leaked: %s\n%s", h.Body, m.Body)
	}
}
