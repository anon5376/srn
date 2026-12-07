package relay

import (
	"testing"
	"time"

	"srn/internal/ident"
)

func TestWebBudgetRollingHour(t *testing.T) {
	l := DefaultWebLimits()
	l.SiteHourly, l.GlobalHourly = 10, 15
	b := NewWebBudget(l)
	a, other := ident.ID{1}, ident.ID{2}
	start := time.Date(2030, 1, 1, 0, 59, 59, 0, time.UTC)
	check := func(after time.Duration, site ident.ID, size int64, want bool) {
		t.Helper()
		if got := b.reserve(site, size, start.Add(after)); got != want {
			t.Fatalf("time %s, site %d, %d bytes: got %t", after, site[0], size, got)
		}
	}
	check(0, a, 9, true)
	check(time.Second, a, 2, false) // a clock-hour boundary does not refill the budget
	check(30*time.Second, a, 1, true)
	check(time.Minute, other, 5, true)
	check(time.Hour, other, 1, false) // the first minute still contains unexpired usage
	check(time.Hour+time.Minute, a, 10, true)
	check(time.Hour+time.Minute, other, 1, false) // later minute still counts
	check(time.Hour+2*time.Minute, other, 5, true)
	check(3*time.Hour, a, 0, true)
	if b.total != 0 || len(b.bySite) != 0 || len(b.buckets) != 0 {
		t.Fatal("expired usage or identity retained")
	}
}

func TestWebLimitsHandshakeRate(t *testing.T) {
	l := DefaultWebLimits()
	l.Rate = 64<<10 - 1
	if l.Validate() == nil {
		t.Fatal("accepted a sub-minimum rate")
	}
	l.Rate++
	if err := l.Validate(); err != nil {
		t.Fatal(err)
	}
	l.Idle = time.Millisecond
	if l.Validate() == nil {
		t.Fatal("accepted an idle deadline shorter than a paced record")
	}
}
