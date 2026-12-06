package search

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"srn/internal/web"
)

// Review round 1 regressions (Sol and Opus reviews).

// An opt-out removes the server's results under every alias, and later
// aliases of that server in the same crawl are not indexed.
func TestOptOutCoversAliases(t *testing.T) {
	f := newCrawlFixture(t)
	s := crawlSession(t, 60)
	raw := web.HostID(s.ID())
	ix := NewIndex()
	ix.Add(Doc{URL: "srn://" + raw + "/old", Site: raw, ServerID: s.ID().String(), Text: "aliasword"})
	f.add(s, "post", manifestPath, "application/json", `{"index":false}`, true)
	f.add(s, "notes", manifestPath, "application/json", `{}`, true)
	f.add(s, "notes", "/", "text/plain", "aliasword again", true)
	reps := (&Crawler{Fetch: f.fetch}).Crawl([]Seed{{URL: "srn://post/"}, {URL: "srn://notes/"}}, ix)
	if len(ix.Search("aliasword", 5)) != 0 {
		t.Fatalf("opted-out server still searchable: %+v %+v", ix.Docs(), reps)
	}
	if !reps[0].OptedOut || !reps[1].OptedOut || reps[1].Pages != 0 {
		t.Fatalf("reports: %+v", reps)
	}
}

// A page that is gone (404/410) leaves the index; a failed fetch does not.
func TestGonePagesEvicted(t *testing.T) {
	f := newCrawlFixture(t)
	s := crawlSession(t, 61)
	ix := NewIndex()
	ix.Add(Doc{URL: "srn://post/retired", Site: "post", ServerID: s.ID().String(), Text: "retiredword"})
	ix.Add(Doc{URL: "srn://post/flaky", Site: "post", ServerID: s.ID().String(), Text: "flakyword"})
	f.add(s, "post", "/", "text/markdown", "[r](/retired) [f](/flaky)", true)
	gone := f.add(s, "post", "/retired", "text/plain", "gone", false)
	gone.Code = 410
	var err error
	if gone.ContentSig, err = web.SignContent(s, "/retired", 410, "text/plain", gone.Body, time.Now()); err != nil {
		t.Fatal(err)
	}
	(&Crawler{Fetch: f.fetch}).Crawl([]Seed{{URL: "srn://post/"}}, ix)
	if len(ix.Search("retiredword", 5)) != 0 || len(ix.Search("flakyword", 5)) != 1 {
		t.Fatalf("docs: %+v", ix.Docs())
	}
}

// When a name answers from a new server, results kept from the old server
// under that name go; a fetch without a verified name binding is refused.
func TestNameRebindingAndVerifiedName(t *testing.T) {
	f := newCrawlFixture(t)
	old, cur := crawlSession(t, 62), crawlSession(t, 63)
	ix := NewIndex()
	ix.Add(Doc{URL: "srn://post/secret", Site: "post", ServerID: old.ID().String(), Text: "oldowner"})
	f.add(cur, "post", "/", "text/plain", "new owner", true)
	(&Crawler{Fetch: f.fetch}).Crawl([]Seed{{URL: "srn://post/"}}, ix)
	if len(ix.Search("oldowner", 5)) != 0 || len(ix.Search("owner", 5)) != 1 {
		t.Fatalf("docs: %+v", ix.Docs())
	}
	f2 := newCrawlFixture(t)
	f2.add(cur, "notes", "/", "text/plain", "unbound", true).VerifiedName = ""
	ix2 := NewIndex()
	reps := (&Crawler{Fetch: f2.fetch}).Crawl([]Seed{{URL: "srn://notes/"}}, ix2)
	if ix2.Len() != 0 || reps[0].Rejected == 0 {
		t.Fatalf("unverified name indexed: %+v", reps)
	}
}

// The byte budget stops the crawl.
func TestCrawlByteBudget(t *testing.T) {
	f := newCrawlFixture(t)
	s := crawlSession(t, 64)
	big := strings.Repeat("word ", 4000)
	f.add(s, "post", "/", "text/markdown", "[a](/a) [b](/b) [c](/c)\n"+big, true)
	for _, p := range []string{"/a", "/b", "/c"} {
		f.add(s, "post", p, "text/plain", p+" "+big, true)
	}
	ix := NewIndex()
	(&Crawler{Fetch: f.fetch, MaxBytes: 30000}).Crawl([]Seed{{URL: "srn://post/"}}, ix)
	if ix.Len() >= 4 || ix.Len() == 0 {
		t.Fatalf("budget not applied: %d docs", ix.Len())
	}
}

// Links to unreachable servers cost one fetch each, not a page budget each.
func TestDeadSitesCheap(t *testing.T) {
	f := newCrawlFixture(t)
	s := crawlSession(t, 65)
	var links strings.Builder
	for i := 0; i < 20; i++ {
		id := web.HostID(crawlSession(t, byte(100+i)).ID())
		for p := 0; p < 5; p++ {
			fmt.Fprintf(&links, "[x](srn://%s/p%d) ", id, p)
		}
	}
	f.add(s, "post", "/", "text/markdown", links.String(), true)
	(&Crawler{Fetch: f.fetch}).Crawl([]Seed{{URL: "srn://post/"}}, NewIndex())
	if len(f.requests) > 2+20 {
		t.Fatalf("%d fetches for 20 dead sites", len(f.requests))
	}
}

// The search site opts out of indexing (its own crawler included).
func TestSearchSiteOptsOut(t *testing.T) {
	site := NewSite(NewIndex())
	m := site.Handle(&web.Request{Method: "GET", Target: web.ManifestPath})
	var man web.Manifest
	if err := json.Unmarshal(m.Body, &man); err != nil || man.Index == nil || *man.Index {
		t.Fatalf("manifest: %v %s", err, m.Body)
	}
	if r := site.Handle(&web.Request{Method: "GET", Target: "/?q=x"}); !r.NoIndex || !strings.Contains(string(r.Body), `content="noindex"`) {
		t.Fatal("results page indexable")
	}
}

// Review round 2 regressions.

// Budgets are checked before every request, manifests included.
func TestBudgetBeforeEveryFetch(t *testing.T) {
	f := newCrawlFixture(t)
	a, b := crawlSession(t, 66), crawlSession(t, 67)
	f.add(a, "post", "/", "text/plain", "abc", true)
	f.add(b, "notes", "/", "text/plain", "def", true)
	(&Crawler{Fetch: f.fetch, MaxBytes: 3}).Crawl([]Seed{{URL: "srn://post/"}, {URL: "srn://notes/"}}, NewIndex())
	for _, r := range f.requests {
		if strings.HasPrefix(r, "srn://notes/") {
			t.Fatalf("fetched past the byte budget: %v", f.requests)
		}
	}
}

// A refreshed page that now matches another page keeps its own, current text.
func TestRefreshNotDeduplicated(t *testing.T) {
	f := newCrawlFixture(t)
	s := crawlSession(t, 68)
	ix := NewIndex()
	ix.Add(Doc{URL: "srn://post/details", Site: "post", ServerID: s.ID().String(), Text: "staleword"})
	f.add(s, "post", "/", "text/markdown", "same text [d](/details)", true)
	f.add(s, "post", "/details", "text/markdown", "same text [d](/details)", true)
	(&Crawler{Fetch: f.fetch}).Crawl([]Seed{{URL: "srn://post/"}}, ix)
	if len(ix.Search("staleword", 5)) != 0 || ix.Len() != 2 {
		t.Fatalf("docs: %+v", ix.Docs())
	}
}

// Rebinding eviction runs even when the new server already opted out.
func TestRebindToOptedOutServer(t *testing.T) {
	f := newCrawlFixture(t)
	old, cur := crawlSession(t, 69), crawlSession(t, 70)
	ix := NewIndex()
	ix.Add(Doc{URL: "srn://notes/x", Site: "notes", ServerID: old.ID().String(), Text: "oldnotes"})
	f.add(cur, "post", manifestPath, "application/json", `{"index":false}`, true)
	f.add(cur, "notes", "/", "text/plain", "x", true)
	(&Crawler{Fetch: f.fetch}).Crawl([]Seed{{URL: "srn://post/"}, {URL: "srn://notes/"}}, ix)
	if ix.Len() != 0 {
		t.Fatalf("docs: %+v", ix.Docs())
	}
}

// A failing or malformed JSON manifest stops the site; an app answering
// every path with HTML does not.
func TestManifestFailClosed(t *testing.T) {
	for _, c := range []struct {
		code  int
		ctype string
		body  string
		stops bool
	}{{503, "text/plain", "busy", true}, {200, "application/json", "{index:false", true}, {200, "text/html", "<p>app</p>", false}} {
		f := newCrawlFixture(t)
		s := crawlSession(t, 71)
		m := f.add(s, "post", manifestPath, c.ctype, c.body, false)
		m.Code = c.code
		f.add(s, "post", "/", "text/plain", "content", false)
		ix := NewIndex()
		(&Crawler{Fetch: f.fetch}).Crawl([]Seed{{URL: "srn://post/"}}, ix)
		if (ix.Len() == 0) != c.stops {
			t.Errorf("%d %s: %d docs", c.code, c.ctype, ix.Len())
		}
	}
}

// An explicit page is reached even with a one-page budget.
func TestExplicitPageFirst(t *testing.T) {
	f := newCrawlFixture(t)
	s := crawlSession(t, 72)
	f.add(s, "post", "/", "text/plain", "home", false)
	f.add(s, "post", "/guide", "text/plain", "guideword", false)
	ix := NewIndex()
	(&Crawler{Fetch: f.fetch, MaxPagesPerSite: 1}).Crawl([]Seed{{URL: "srn://post/guide"}}, ix)
	if len(ix.Search("guideword", 5)) != 1 {
		t.Fatalf("docs: %+v requests %v", ix.Docs(), f.requests)
	}
}

// A loaded signed result shows the signed title and text, and its proof must
// be for the result's own path.
func TestLoadedResultBoundToProof(t *testing.T) {
	sess := crawlSession(t, 73)
	body := []byte("# Real title\n\nreal words\n")
	sig, _ := web.SignContent(sess, "/a", 200, "text/markdown", body, time.Now())
	proof := &Proof{Target: "/a", Status: 200, Body: body, Cert: sess.Cert.Encode()}
	ix := NewIndex()
	ix.Add(Doc{URL: "srn://x/a", Site: "x", ServerID: sess.ID().String(), Title: "Forged", Text: "forgedword", ContentType: "text/markdown", ContentSig: sig, Signed: true, Proof: proof})
	moved := *proof
	ix.Add(Doc{URL: "srn://x/b", Site: "x", ServerID: sess.ID().String(), Text: "moved", ContentType: "text/markdown", ContentSig: sig, Signed: true, Proof: &moved})
	dir := t.TempDir()
	if err := ix.Save(dir); err != nil {
		t.Fatal(err)
	}
	got, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range got.Docs() {
		switch d.URL {
		case "srn://x/a":
			if !d.Signed || d.Title != "Real title" || strings.Contains(d.Text, "forged") {
				t.Errorf("a: %+v", d)
			}
		case "srn://x/b":
			if d.Signed {
				t.Error("proof for /a accepted for /b")
			}
		}
	}
}

// A lapsed name's results go; oversized pages do not stop a site.
func TestLapsedNameAndBigPages(t *testing.T) {
	ix := NewIndex()
	ix.Add(Doc{URL: "srn://gone/x", Site: "gone", ServerID: "aa", Text: "lapsedword"})
	gone := func(raw, accept string) (*FetchResult, error) {
		return nil, fmt.Errorf("%w: names: name not found", ErrGone)
	}
	(&Crawler{Fetch: gone}).Crawl([]Seed{{URL: "srn://gone/"}}, ix)
	if ix.Len() != 0 {
		t.Fatalf("lapsed name kept: %+v", ix.Docs())
	}

	f := newCrawlFixture(t)
	s := crawlSession(t, 74)
	f.add(s, "post", "/", "text/markdown", "[1](/big1) [2](/big2) [3](/big3) [ok](/ok)", true)
	f.add(s, "post", "/ok", "text/plain", "okword", true)
	big := func(raw, accept string) (*FetchResult, error) {
		if strings.Contains(raw, "/big") {
			return nil, web.ErrBodyTooLarge
		}
		return f.fetch(raw, accept)
	}
	ix2 := NewIndex()
	(&Crawler{Fetch: big}).Crawl([]Seed{{URL: "srn://post/"}}, ix2)
	if len(ix2.Search("okword", 5)) != 1 {
		t.Fatalf("big pages stopped the site: %+v", ix2.Docs())
	}
}

// Review round 3: a dead page linked from another site does not take the
// site's only slot; an oversized page ends a failure streak; a raw-id
// result's proof must come from that id.
func TestReviewRound3(t *testing.T) {
	f := newCrawlFixture(t)
	a, n := crawlSession(t, 75), crawlSession(t, 76)
	f.add(a, "post", "/", "text/markdown", "[moved](srn://notes/moved)", true)
	f.add(n, "notes", "/", "text/plain", "noteshome", true)
	ix := NewIndex()
	(&Crawler{Fetch: f.fetch, MaxPagesPerSite: 1}).Crawl([]Seed{{URL: "srn://post/"}}, ix)
	if len(ix.Search("noteshome", 5)) != 1 {
		t.Errorf("dead link took the home page's slot: %v", f.requests)
	}

	f2 := newCrawlFixture(t)
	s := crawlSession(t, 77)
	f2.add(s, "post", "/", "text/markdown", "[1](/f1) [b](/big) [2](/f2) [3](/f3) [ok](/ok)", true)
	f2.add(s, "post", "/ok", "text/plain", "okword", true)
	fetch := func(raw, accept string) (*FetchResult, error) {
		switch {
		case strings.HasSuffix(raw, "/big"):
			return nil, web.ErrBodyTooLarge
		case strings.Contains(raw, "/f"):
			return nil, fmt.Errorf("unreachable")
		}
		return f2.fetch(raw, accept)
	}
	ix2 := NewIndex()
	(&Crawler{Fetch: fetch}).Crawl([]Seed{{URL: "srn://post/"}}, ix2)
	if len(ix2.Search("okword", 5)) != 1 {
		t.Errorf("failure streak survived an answer: %+v", ix2.Docs())
	}

	other := crawlSession(t, 78)
	body := []byte("x")
	sig, _ := web.SignContent(other, "/", 200, "text/plain", body, time.Now())
	d := Doc{URL: "srn://" + web.HostID(s.ID()) + "/", ServerID: other.ID().String(), ContentType: "text/plain", ContentSig: sig,
		Proof: &Proof{Target: "/", Status: 200, Body: body, Cert: other.Cert.Encode()}}
	if d.Verify() == nil {
		t.Error("proof from another server accepted for a raw-id URL")
	}
}
