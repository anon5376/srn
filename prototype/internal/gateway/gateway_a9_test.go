package gateway

// Regression tests for astra/A9-neon-review.md H5, M1, M8 and L3 paths that
// the attack suite does not reach.

import (
	"errors"
	"fmt"
	"net"
	"testing"
	"time"

	"srn/internal/chain"
)

// H5: a node that keeps sending headers off the locator restarts the sync
// once, then is refused (it looped forever before).
func TestA9HeaderSyncOffLocatorRefused(t *testing.T) {
	calls := 0
	s := &SRN{rpcHook: func(op string, req, resp any) error {
		if op != "p2p.headers_after" {
			return errors.New("unexpected op " + op)
		}
		if calls++; calls > 50 {
			return errors.New("looping")
		}
		h := []chain.Header{{ChainID: "srn-test", Height: 1, Time: 1000}}
		if loc := req.(map[string]any)["locator"].([]chain.Hash); len(loc) > 0 {
			h[0] = chain.Header{ChainID: "srn-test", Height: 50, Prev: chain.Hash{byte(calls)}, Time: int64(calls)} // unknown parent
		}
		*resp.(*[]chain.Header) = h
		return nil
	}}
	if _, err := s.Tip(); err == nil || calls > 4 {
		t.Fatalf("Tip after %d header calls: %v", calls, err)
	}
}

// M1: with the table full of partly used buckets, a new client evicts one
// bucket, never the drained bucket of a blocked client.
func TestA9LimiterEvictsWithoutWipe(t *testing.T) {
	now := time.UnixMilli(1_000_000)
	l := limiter{rate: 1, burst: 2, b: map[string]*bucket{}}
	l.allow("203.0.113.1", now)
	l.allow("203.0.113.1", now)
	if l.allow("203.0.113.1", now) {
		t.Fatal("third request inside the burst allowed")
	}
	for i := 0; len(l.b) < maxBuckets; i++ {
		l.allow(fmt.Sprintf("198.51.%d.%d", i/256, i%256), now)
	}
	l.allow("192.0.2.1", now) // table full: one eviction
	if len(l.b) != maxBuckets {
		t.Fatalf("table holds %d buckets after an eviction, want %d", len(l.b), maxBuckets)
	}
	if l.allow("203.0.113.1", now) {
		t.Fatal("blocked client got a fresh burst when the table filled")
	}
	if rateKey("2001:db8::1") != rateKey("2001:db8::ffff:1") || rateKey("2001:db8:0:1::1") == rateKey("2001:db8::1") {
		t.Fatal("IPv6 clients are not bucketed per /64")
	}
}

// M1/M8: the client is the rightmost public hop of the header, whatever a
// client prepends; a hop that is not an address is refused.
func TestA9ClientIPHops(t *testing.T) {
	s := newServer(newFake(), func(c *Config) { c.ClientIPHeader = "X-Forwarded-For" })
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	c, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	// clientIP reads the peer of its conn: the dialled side's peer is loopback.
	for _, tc := range []struct {
		vals []string
		want string
		bad  bool
	}{
		{[]string{"198.51.100.1, 10.0.0.1"}, "198.51.100.1", false},
		{[]string{"203.0.113.99", "198.51.100.7"}, "198.51.100.7", false},
		{[]string{"203.0.113.99, 198.51.100.7, 127.0.0.1"}, "198.51.100.7", false},
		{[]string{"10.0.0.5"}, "10.0.0.5", false},
		{[]string{"198.51.100.1, nope"}, "", true},
	} {
		got, err := s.clientIP(c, map[string][]string{"X-Forwarded-For": tc.vals})
		if (err != nil) != tc.bad || (!tc.bad && got != tc.want) {
			t.Errorf("%q: got %q, %v; want %q (error %v)", tc.vals, got, err, tc.want, tc.bad)
		}
	}
}

// L3: refused origins are rate limited before the 403, and a private
// upstream address is not shown to wallets.
func TestA9GatewayOrderAndSource(t *testing.T) {
	s := newServer(newFake(), func(c *Config) { c.Burst = 2 })
	bad := "Origin: https://evil.example\r\n"
	for i, want := range []int{403, 403, 429} {
		if r, _ := get(t, s, "/v1/tip", bad); r.StatusCode != want {
			t.Fatalf("refused origin request %d: %d, want %d", i, r.StatusCode, want)
		}
	}
	for hp, want := range map[string]string{"127.0.0.1:47100": "private", "10.1.2.3:1": "private", "localhost:5": "private",
		"[::1]:9": "private", "203.0.113.1:47100": "203.0.113.1:47100", "seed.example:47100": "seed.example:47100"} {
		if got := publicNode(hp); got != want {
			t.Errorf("publicNode(%q) = %q, want %q", hp, got, want)
		}
	}
}
