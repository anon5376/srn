package search

import (
	"errors"
	"strings"
	"testing"

	"srn/internal/names"
)

// The crawler follows the name-tier rules (spec §5c.0): legacy names and
// .site names are crawled, a tiered name whose record does not list
// web.open (a mailbox, a paid service, an agent without pages) is not.
func TestWebNameTierRule(t *testing.T) {
	res := func(name string, caps ...string) *names.Resolution {
		return &names.Resolution{Name: name, Tier: names.Tier(name), Record: &names.Record{Name: name, Capabilities: caps}}
	}
	for _, ok := range []*names.Resolution{
		res("post"), res("blog.post"), // legacy: no tier rule
		res("hello.site", "web.open"), res("notes.hello.site", "web.open"),
		res("base.agent", "qa.answer", "web.open"), // an agent that states it serves pages
	} {
		if err := WebName(ok); err != nil {
			t.Errorf("%s: %v", ok.Name, err)
		}
	}
	for _, bad := range []*names.Resolution{
		res("mail.box"), res("pay.svc", "wallet.svc"), res("base.agent", "qa.answer"),
		res("hello.site"), // cannot pass the resolver; refused here too
		nil, {Name: "post"},
	} {
		if err := WebName(bad); err == nil {
			t.Errorf("%+v: crawled", bad)
		} else if bad != nil && bad.Record != nil && !errors.Is(err, ErrNotWebName) {
			t.Errorf("%s: %v", bad.Name, err)
		}
	}
}

// .self hosts are browser-internal: the crawler never fetches one, from a
// seed or from a link, in any spelling.
func TestCrawlNeverFetchesSelf(t *testing.T) {
	f := newCrawlFixture(t)
	s := crawlSession(t, 9)
	f.add(s, "post", "/", "text/markdown", "# Home\n\n[settings](srn://settings.self/) [about](srn://About.Self/x) [wallet](srn://wallet.self.srn/) [keys](srn://keys.self@127.0.0.1:1/) [ok](/ok)", true)
	f.add(s, "post", "/ok", "text/plain", "fine", true)
	ix := NewIndex()
	c := Crawler{Fetch: f.fetch}
	reps := c.Crawl([]Seed{{"srn://settings.self/", "flag"}, {"srn://log.self/", "chain"}, {"srn://post/", "flag"}}, ix)
	for _, r := range f.requests {
		if strings.Contains(strings.ToLower(r), ".self") {
			t.Fatalf("fetched %s; all requests: %v", r, f.requests)
		}
	}
	if len(reps) != 1 || reps[0].Site != "post" || reps[0].Pages != 2 {
		t.Fatalf("reports: %+v; requests: %v", reps, f.requests)
	}
}
