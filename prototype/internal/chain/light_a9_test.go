package chain

import (
	"strings"
	"testing"
	"time"
)

// a9Src serves headers from a chain; delay stalls each call.
type a9Src struct {
	c     *Chain
	id    string
	delay time.Duration
}

func (s *a9Src) Name() string   { return s.id }
func (s *a9Src) PeerID() string { return s.id }
func (s *a9Src) HeadersAfter(loc []Hash, max int) ([]Header, error) {
	time.Sleep(s.delay)
	return s.c.HeadersAfter(loc, max), nil
}
func (s *a9Src) NameProof(string, Hash) (*NameProof, error) { return nil, nil }
func (s *a9Src) BestTip(Hash) (Header, error)               { b, _ := s.c.Tip(); return b.Header, nil }

func a9Chains(t *testing.T, honest, fork int) (*Chain, *Chain) {
	m := newWallet(t, 7)
	h, err := New(testParams(nil))
	if err != nil {
		t.Fatal(err)
	}
	f, _ := New(testParams(nil))
	for i := 0; i < honest; i++ {
		mineOne(t, h, m.addr)
	}
	for i := 0; i < fork; i++ { // other timestamps: a different branch off genesis
		b, _ := f.Tip()
		tpl := f.BuildTemplate(Address{0xf0}, b.Header.Time+1500)
		if !f.Mine(tpl, 0, func() bool { return false }) {
			t.Fatal("mine failed")
		}
		if err := f.AddBlock(tpl); err != nil {
			t.Fatal(err)
		}
	}
	return h, f
}

// A9-M6: an Extra source serving a long low-work side fork fills the header
// store; its headers are evicted and the required validators keep syncing.
func TestA9ExtraSideForkCannotFillHeaderStore(t *testing.T) {
	h, f := a9Chains(t, 30, 25)
	old := maxLightHeaders
	maxLightHeaders = 45 // genesis + 30 honest + 14 side-fork headers
	defer func() { maxLightHeaders = old }()
	lc := &LightClient{P: h.P, Now: func() time.Time { return time.UnixMilli(h.P.GenesisTime).Add(24 * time.Hour) }}
	pin, val := &a9Src{c: h, id: "pin"}, &a9Src{c: h, id: "val"}
	srcs := LightSources{Pinned: pin, Validator: val, Extra: []HeaderSource{&a9Src{c: f, id: "extra"}}}
	if _, _, err := lc.syncSources(srcs); err != nil {
		t.Fatal(err)
	}
	m := newWallet(t, 7)
	for i := 0; i < 5; i++ {
		mineOne(t, h, m.addr)
	}
	ok, errs, err := lc.syncSources(srcs)
	if err != nil || !ok["pin"] || !ok["val"] {
		t.Fatalf("required validators failed after the side fork: ok=%v errs=%v err=%v", ok, errs, err)
	}
	if b, _ := h.Tip(); func() Hash { x := lc.Tip(); return x.Hash() }() != b.Header.Hash() {
		t.Fatalf("light tip %d, honest tip %d", lc.Tip().Height, b.Header.Height)
	}
}

// A9-M6: a tarpit Extra source costs at most ExtraSyncBudget, and a lookup
// does not start a second sync to it while the first still runs.
func TestA9TarpitExtraBounded(t *testing.T) {
	h, _ := a9Chains(t, 5, 0)
	old := ExtraSyncBudget
	ExtraSyncBudget = 200 * time.Millisecond
	defer func() { ExtraSyncBudget = old }()
	lc := &LightClient{P: h.P, Now: func() time.Time { return time.UnixMilli(h.P.GenesisTime).Add(time.Hour) }}
	var extra []HeaderSource
	for _, id := range []string{"t1", "t2", "t3", "t4", "t5", "t6"} {
		extra = append(extra, &a9Src{c: h, id: id, delay: 2 * time.Second})
	}
	srcs := LightSources{Pinned: &a9Src{c: h, id: "pin"}, Validator: &a9Src{c: h, id: "val"}, Extra: extra}
	for i := 0; i < 2; i++ {
		start := time.Now()
		ok, errs, err := lc.syncSources(srcs)
		if el := time.Since(start); el > time.Second {
			t.Fatalf("lookup %d waited %s for tarpit extra sources", i, el)
		}
		if err != nil || !ok["pin"] || !ok["val"] {
			t.Fatalf("required validators: ok=%v err=%v", ok, err)
		}
		if i == 0 && (len(errs) == 0 || !strings.Contains(errs[len(errs)-1].Error(), "did not finish")) {
			t.Fatalf("tarpit sources not reported: %v", errs)
		}
	}
}
