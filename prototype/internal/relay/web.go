package relay

import (
	"errors"
	"sync"
	"time"

	"srn/internal/ident"
	"srn/internal/transport"
)

// WebHandshakeReserve is held at admission for the inner handshake (see agent.HandshakeBudget).
const WebHandshakeReserve = 96 << 10

// WebLimits apply only to free circuits between a visitor and a parked site.
type WebLimits struct {
	PerSite, Total           int
	SiteHourly, GlobalHourly int64
	Idle                     time.Duration
	Bytes, Rate              int64 // combined payload in both directions, rate in bytes/second
}

func DefaultWebLimits() WebLimits {
	return WebLimits{PerSite: 16, Total: 128, SiteHourly: 256 << 20, GlobalHourly: 2 << 30, Idle: 20 * time.Second, Bytes: 8 << 20, Rate: 1 << 20}
}

func (l WebLimits) Validate() error {
	if l.PerSite < 0 || l.Total < 0 || l.Bytes <= 0 || l.SiteHourly <= 0 || l.GlobalHourly <= 0 {
		return errors.New("relay: web circuit counts must be nonnegative and byte budgets must be positive")
	}
	if l.Total > 0 && l.PerSite > 0 && (l.Bytes < WebHandshakeReserve || l.SiteHourly < WebHandshakeReserve || l.GlobalHourly < WebHandshakeReserve) {
		// Every open reserves this much up front; smaller budgets would park sites that can never be visited.
		return errors.New("relay: web byte limits must each be at least 98304 bytes")
	}
	if l.Rate < 64<<10 {
		return errors.New("relay: web rate must be at least 65536 bytes per second")
	}
	// Each direction can have one full record waiting on the shared clock.
	recordTime := time.Duration(1 + (transport.MaxRecord*int64(time.Second)-1)/l.Rate)
	if l.Idle < time.Second || l.Idle <= 2*recordTime {
		return errors.New("relay: web idle timeout must be at least one second and allow two full records at the configured rate")
	}
	return nil
}

// WebBudget accounts for opaque payload before forwarding. Minute buckets
// expire only after their entire minute is outside the rolling hour.
type WebBudget struct {
	mu      sync.Mutex
	buckets []webMinute
	bySite  map[ident.ID]int64
	total   int64
	limits  WebLimits
}

type webMinute struct {
	start time.Time
	sites map[ident.ID]int64
}

func NewWebBudget(limits WebLimits) *WebBudget {
	return &WebBudget{limits: limits, bySite: make(map[ident.ID]int64)}
}

// An allowance holds hourly capacity until the circuit spends or returns it.
// Held bytes have no timestamp. Forwarded records age from their own minute.
type WebAllowance struct {
	budget *WebBudget
	site   ident.ID
	held   int64
}

func (b *WebBudget) Hold(site ident.ID, size int64) *WebAllowance {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.expire(time.Now())
	if size <= 0 || size > b.limits.Bytes || !b.fits(site, size) {
		return nil
	}
	b.adjust(site, size)
	return &WebAllowance{b, site, size}
}

func (a *WebAllowance) Reserve(size int64) bool {
	b := a.budget
	b.mu.Lock()
	defer b.mu.Unlock()
	if size <= 0 {
		return false
	}
	credit := min(size, a.held)
	b.adjust(a.site, -credit)
	if !b.reserve(a.site, size, time.Now()) {
		b.adjust(a.site, credit)
		return false
	}
	a.held -= credit
	return true
}

func (a *WebAllowance) Close() {
	b := a.budget
	b.mu.Lock()
	defer b.mu.Unlock()
	b.adjust(a.site, -a.held)
	a.held = 0
}

func (b *WebBudget) adjust(site ident.ID, size int64) {
	b.total += size
	b.bySite[site] += size
	if b.bySite[site] == 0 {
		delete(b.bySite, site)
	}
}

func (b *WebBudget) fits(site ident.ID, size int64) bool {
	return size <= b.limits.SiteHourly-b.bySite[site] && size <= b.limits.GlobalHourly-b.total
}

func (b *WebBudget) expire(now time.Time) {
	for len(b.buckets) > 0 && !now.Before(b.buckets[0].start.Add(time.Hour+time.Minute)) {
		for id, n := range b.buckets[0].sites {
			b.adjust(id, -n)
		}
		b.buckets[0] = webMinute{}
		b.buckets = b.buckets[1:]
	}
}

func (b *WebBudget) reserve(site ident.ID, size int64, now time.Time) bool {
	b.expire(now)
	if size < 0 || !b.fits(site, max(size, 1)) {
		return false
	}
	if size > 0 {
		if len(b.buckets) == 0 || !now.Before(b.buckets[len(b.buckets)-1].start.Add(time.Minute)) {
			b.buckets = append(b.buckets, webMinute{now, make(map[ident.ID]int64)})
		}
		b.buckets[len(b.buckets)-1].sites[site] += size
		b.adjust(site, size)
	}
	return true
}

// SpliceWeb carries the inner handshake and HTTP session as opaque records.
// Each direction holds at most one record. Reservations share a byte budget
// and transmission clock so simultaneous uploads and downloads share the rate.
func SpliceWeb(a, b *transport.Conn, limits WebLimits, reserve func(int64) bool) {
	done := make(chan struct{})
	stop := sync.OnceFunc(func() {
		close(done)
		a.Close()
		b.Close()
	})
	idle := time.AfterFunc(limits.Idle, stop)
	defer idle.Stop()
	var mu sync.Mutex
	var next time.Time
	remaining := limits.Bytes
	forward := func(src, dst *transport.Conn) {
		defer stop()
		for {
			rec, err := src.ReadRecord()
			if err != nil || len(rec) == 0 {
				return
			}
			idle.Reset(limits.Idle)
			n := int64(len(rec))
			mu.Lock()
			if n > remaining || !reserve(n) {
				mu.Unlock()
				return
			}
			remaining -= n
			if now := time.Now(); next.Before(now) {
				next = now
			}
			next = next.Add(time.Duration(1 + (n*int64(time.Second)-1)/limits.Rate))
			delay := time.Until(next)
			mu.Unlock()
			select {
			case <-done:
				return
			case <-time.After(delay):
			}
			if err := dst.WriteRecord(rec); err != nil {
				return
			}
			idle.Reset(limits.Idle)
		}
	}
	var wg sync.WaitGroup
	wg.Go(func() { forward(a, b) })
	forward(b, a)
	wg.Wait()
}
