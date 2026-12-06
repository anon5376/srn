package search

import (
	"bytes"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"srn/internal/ident"
	"srn/internal/pqc"
	"srn/internal/web"
)

type crawlFixture struct {
	t        *testing.T
	routes   map[string]*FetchResult
	requests []string
}

func newCrawlFixture(t *testing.T) *crawlFixture {
	return &crawlFixture{t: t, routes: make(map[string]*FetchResult)}
}

func crawlSession(t *testing.T, seed byte) *ident.Session {
	t.Helper()
	root, err := ident.NewRoot(pqc.SigHybFast, bytes.Repeat([]byte{seed}, 32))
	if err != nil {
		t.Fatal(err)
	}
	s, err := ident.NewSession(root, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func (f *crawlFixture) add(s *ident.Session, site, target, media, body string, signed bool) *FetchResult {
	f.t.Helper()
	raw := "srn://" + site + target
	res := &FetchResult{URL: raw, Target: target, Code: 200, ContentType: media, Body: []byte(body), ServerID: s.ID(), Cert: s.Cert}
	if _, err := web.ParseHostID(site); err != nil {
		res.VerifiedName = site // the fetcher reports a verified name binding
	}
	if signed {
		var err error
		res.ContentSig, err = web.SignContent(s, target, res.Code, media, res.Body, time.Now())
		if err != nil {
			f.t.Fatal(err)
		}
	}
	f.routes[raw] = res
	return res
}

func (f *crawlFixture) fetch(raw, accept string) (*FetchResult, error) {
	f.t.Helper()
	wantAccept := "text/markdown, text/html;q=0.9, text/plain;q=0.8"
	if strings.HasSuffix(raw, manifestPath) {
		wantAccept = "application/json"
	}
	if accept != wantAccept {
		f.t.Fatalf("Accept for %s: %q", raw, accept)
	}
	f.requests = append(f.requests, raw)
	if res := f.routes[raw]; res != nil {
		return res, nil
	}
	if site, ok := strings.CutSuffix(raw, manifestPath); ok { // like an older server: no manifest is a 404, not a failure
		for u, res := range f.routes {
			if strings.HasPrefix(u, site+"/") {
				nf := *res
				nf.URL, nf.Target, nf.Code, nf.ContentType, nf.Body, nf.ContentSig = raw, manifestPath, 404, "text/plain", []byte("not found\n"), ""
				return &nf, nil
			}
		}
	}
	return nil, errors.New("no response")
}

func TestCrawlBudgetsDiscoveryAndFormats(t *testing.T) {
	f := newCrawlFixture(t)
	post, notes := crawlSession(t, 1), crawlSession(t, 2)
	alias := "srn://" + web.HostID(post.ID()) + "/docs/index.html?x=1#other"
	f.add(post, "post", manifestPath, "application/json", `{"max_pages":4,"pages":[{"path":"/unlisted"}]}`, true)
	f.add(post, "post", "/", "text/markdown; charset=utf-8", "# Diary\n\n[again](/docs/?x=1#again) [doc]("+alias+") [private](/private) [extra](/extra) [notes](srn://notes/) [third](srn://third/)", true)
	f.add(post, "post", "/unlisted", "text/plain", "manifest only\n", false)
	f.add(post, "post", "/docs/?x=1", "text/html", "<title>Marine</title><p>Marine animals</p>", true)
	// The same page under a second path is fetched and indexed under that
	// path too (no guessing that index.html and the directory are one resource).
	f.add(post, "post", "/docs/index.html?x=1", "text/html", "<title>Marine</title><p>Marine animals</p>", true)
	f.add(post, "post", "/private", "text/html", `<meta name="robots" content="noindex"><p>hidden</p>`, false)
	f.add(notes, "notes", manifestPath, "application/json", `{"max_pages":999,"pages":[{"path":"/missing"},{"path":"/ok"},{"path":"/pdf"},{"path":"/beyond"}]}`, false)
	f.add(notes, "notes", "/", "text/plain", "old server", false)
	f.add(notes, "notes", "/ok", "text/plain", "survives failure", false)
	f.add(notes, "notes", "/pdf", "application/pdf", "other format", false)
	ix := NewIndex()
	ix.Add(Doc{URL: "srn://post/private", Site: "post", Text: "previously allowed"})
	when := time.Unix(1234, 0).UTC()
	c := Crawler{Fetch: f.fetch, MaxSites: 2, MaxPagesPerSite: 4, Now: func() time.Time { return when }}
	reports := c.Crawl([]Seed{{"srn://post/#home", "flag"}}, ix)
	if len(reports) != 2 || reports[0].Site != "post" || reports[0].Pages != 4 || reports[0].Signed != 3 || reports[1].Pages != 2 || reports[1].Unsigned != 2 {
		t.Fatalf("reports: %+v; requests: %v", reports, f.requests)
	}
	wantRequests := []string{"srn://post" + manifestPath, "srn://post/", "srn://post/unlisted", "srn://post/docs/?x=1", "srn://post/docs/index.html?x=1", "srn://notes" + manifestPath, "srn://notes/", "srn://notes/missing", "srn://notes/ok", "srn://notes/pdf"}
	if !slices.Equal(f.requests, wantRequests) {
		t.Fatalf("requests: %v", f.requests)
	}
	if ix.Len() != 6 {
		t.Fatalf("docs: %+v", ix.Docs())
	}
	for _, d := range ix.Docs() {
		if !d.Fetched.Equal(when) {
			t.Fatal("unexpected fetch time")
		}
		switch d.URL {
		case "srn://post/":
			if d.Title != "Diary" || d.Converted != "server-md" || !d.Signed || d.ContentSig == "" {
				t.Fatalf("bad Markdown metadata: %s %s %t", d.Title, d.Converted, d.Signed)
			}
		case "srn://post/docs/?x=1", "srn://post/docs/index.html?x=1":
			if d.Title != "Marine" || d.Converted != "client-md" || !d.Signed || !strings.Contains(d.Text, "Marine animals") {
				t.Fatalf("bad HTML metadata: %s %s", d.Title, d.Converted)
			}
		default:
			if d.Signed || d.Converted != "server-text" {
				t.Fatal("expected older plain text response for", d.URL)
			}
		}
	}
}

func TestCrawlOptOutAndLowerCap(t *testing.T) {
	f := newCrawlFixture(t)
	s := crawlSession(t, 3)
	f.add(s, "post", manifestPath, "application/json", `{"max_pages":1,"pages":[{"path":"/skip"}]}`, true)
	f.add(s, "post", "/", "text/plain", "home", true)
	ix := NewIndex()
	c := Crawler{Fetch: f.fetch}
	seeds := []Seed{{"srn://post/", "chain"}}
	if r := c.Crawl(seeds, ix); r[0].Pages != 1 || len(f.requests) != 2 {
		t.Fatalf("lower cap: %+v %v", r, f.requests)
	}
	f.requests = nil
	f.add(s, "post", manifestPath, "application/json", `{"index":false}`, true)
	ix.Add(Doc{Site: "other", URL: "srn://other/", Text: "keep"})
	if r := c.Crawl(seeds, ix); !r[0].OptedOut || r[0].Pages != 0 || len(f.requests) != 1 || ix.Len() != 1 || ix.Docs()[0].Site != "other" {
		t.Fatalf("opt-out: %+v %v", r, f.requests)
	}
}

func TestCrawlBFS(t *testing.T) {
	f := newCrawlFixture(t)
	s := crawlSession(t, 4)
	f.add(s, "post", "/", "text/html", `<p><a href="/a">A</a> <a href="/b">B</a></p>`, false)
	f.add(s, "post", "/a", "text/html", `<p><a href="/deeper">C</a></p>`, false)
	f.add(s, "post", "/b", "text/plain", "sibling", false)
	f.add(s, "post", "/deeper", "text/plain", "descendant", false)
	c := Crawler{Fetch: f.fetch}
	ix := NewIndex()
	c.Crawl([]Seed{{"srn://post/", "flag"}}, ix)
	want := []string{"srn://post" + manifestPath, "srn://post/", "srn://post/a", "srn://post/b", "srn://post/deeper"}
	if ix.Len() != 4 || !slices.Equal(want, f.requests) {
		t.Fatalf("requests: %v", f.requests)
	}
}

func TestCrawlContentBoundToPeerAndRequest(t *testing.T) {
	f := newCrawlFixture(t)
	x, y := crawlSession(t, 5), crawlSession(t, 6)
	foreign := "srn://" + web.HostID(y.ID()) + "/not-ours"
	manifest := fmt.Sprintf(`{"host":%q,"pages":[{"path":%q},{"path":"//other/forged"},{"path":"/tampered"},{"path":"/foreign-sig"},{"path":"/wrong-url"},{"path":"/wrong-target"},{"path":"/missing"},{"path":"/good"}]}`, web.HostID(y.ID()), foreign)
	f.add(x, "post", manifestPath, "application/json", manifest, true)
	f.add(x, "post", "/", "text/markdown", "# Home\n\n[another site]("+foreign+")", true)
	f.add(x, "post", "/tampered", "text/plain", "original", true).Body = []byte("changed")
	// Even a valid signature and matching cert must belong to the peer
	// that the transport authenticated for *this* request.
	f.add(y, "post", "/foreign-sig", "text/plain", "same bytes", true).ServerID = x.ID()
	f.add(x, "post", "/wrong-url", "text/plain", "same bytes", true).URL = foreign
	f.add(x, "post", "/wrong-target", "text/plain", "same bytes", true).Target = "/good"
	f.add(x, "post", "/good", "text/plain", "verified", true)
	ix := NewIndex()
	rejected := 0
	c := Crawler{Fetch: f.fetch, MaxSites: 2, Log: func(name string, fields map[string]any) {
		if name == "crawl_rejected" && fields["url"] != "" && fields["error"] != "" {
			rejected++
		}
	}}
	reports := c.Crawl([]Seed{{"srn://post/", "flag"}}, ix)
	if len(reports) != 2 || reports[0].Rejected != 4 || rejected != 4 || reports[0].Signed != 2 || reports[1].Pages != 0 || ix.Len() != 2 {
		t.Fatalf("reports: %+v, logs: %d", reports, rejected)
	}
	for _, d := range ix.Docs() {
		if d.ServerID != x.ID().String() || (d.URL != "srn://post/" && d.URL != "srn://post/good") {
			t.Fatal("wrong provenance:", d.URL, d.ServerID)
		}
	}
	// The foreign link became a site of its own (its unreachable manifest
	// then stops it: an opt-out that cannot be read is not ignored).
	if !slices.Contains(f.requests, "srn://"+web.HostID(y.ID())+manifestPath) || slices.Contains(f.requests, "srn://post//other/forged") {
		t.Fatalf("foreign URLs: %v", f.requests)
	}
}

func TestCrawlPeerChangeStopsSite(t *testing.T) {
	f := newCrawlFixture(t)
	x, y := crawlSession(t, 7), crawlSession(t, 8)
	f.add(x, "post", manifestPath, "application/json", `{"pages":[{"path":"/flip"},{"path":"/later"}]}`, false)
	f.add(x, "post", "/", "text/plain", "one", false)
	f.add(y, "post", "/flip", "text/plain", "different peer", true)
	f.add(x, "post", "/later", "text/plain", "original peer", false)
	ix := NewIndex()
	c := Crawler{Fetch: f.fetch}
	r := c.Crawl([]Seed{{"srn://post/", "dht"}}, ix)[0]
	if ix.Len() != 1 || r.ServerID != x.ID().String() || r.Rejected != 1 || r.Error == "" || slices.Contains(f.requests, "srn://post/later") {
		t.Fatalf("report: %+v, requests: %v", r, f.requests)
	}
}
