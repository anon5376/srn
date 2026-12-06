package main

import (
	"errors"
	"fmt"
	"testing"

	"srn/internal/names"
	"srn/internal/search"
)

func TestRobotsAndTermSafe(t *testing.T) {
	for v, want := range map[string]bool{"noindex": true, "NoIndex, nofollow": true, "none": true, "nofollow": false, "": false, "noindexing": false} {
		if got := robotsNoIndex([]string{v}); got != want {
			t.Errorf("%q: %v", v, got)
		}
	}
	if got := termSafe("a\x1b]0;x\x07b\u009bc"); got != "a ]0;x b c" {
		t.Errorf("termSafe: %q", got)
	}
}

func TestCrawlErrGone(t *testing.T) {
	if !errors.Is(crawlErr(names.ErrNotFound), search.ErrGone) {
		t.Error("inactive name not gone")
	}
	if errors.Is(crawlErr(fmt.Errorf("%w: %w", names.ErrNotFound, names.ErrNoRecord)), search.ErrGone) {
		t.Error("empty DHT lookup treated as gone")
	}
	if errors.Is(crawlErr(names.ErrUnverifiable), search.ErrGone) {
		t.Error("unverifiable treated as gone")
	}
}

// The crawler's fetcher refuses a tiered name whose record does not list
// web.open before it dials (spec §5c.0 tier rules), and keeps legacy and
// .site names working.
func TestCrawlNameResolverTierRule(t *testing.T) {
	recs := map[string][]string{"post": nil, "hello.site": {"web.open"}, "mail.box": nil, "pay.svc": {"wallet.svc"}}
	calls := 0
	r := crawlNameResolver(func(n string) (*names.Resolution, error) {
		calls++
		return &names.Resolution{Name: n, Tier: names.Tier(n), Verified: true, Record: &names.Record{Name: n, Capabilities: recs[n]}}, nil
	})
	for _, n := range []string{"post", "hello.site"} {
		if res, err := r(n); err != nil || res == nil {
			t.Errorf("%s: %v", n, err)
		}
	}
	for _, n := range []string{"mail.box", "pay.svc"} {
		if res, err := r(n); !errors.Is(err, search.ErrNotWebName) || res != nil {
			t.Errorf("%s: %v %v", n, res, err)
		}
		if _, err := r(n); !errors.Is(err, search.ErrNotWebName) { // cached refusal
			t.Errorf("%s cached: %v", n, err)
		}
		if errors.Is(crawlErr(fmt.Errorf("x: %w", search.ErrNotWebName)), search.ErrGone) {
			t.Error("tier refusal treated as gone")
		}
	}
	if calls != 4 {
		t.Errorf("resolver calls %d, want 4 (refusals cached)", calls)
	}
}
