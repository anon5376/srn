package names

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A7 Medium 7: a cached resolution never outlives its signed record, on
// the path that keeps a higher-seq cached record when the DHT only serves a
// lower seq.
func TestResolverCacheNeverOutlivesRecord(t *testing.T) {
	s := signer(t, 1)
	f := &fakeNet{entries: map[string]*ChainEntry{"alice": {ChainID: "c", Active: true, KeySuite: s.Suite(), KeyPub: s.Public(), Epoch: 7}}, recs: map[[32]byte][]*Record{}}
	t0 := time.Now()
	clock := t0
	hi := record(t, s, "alice", 9, 7)
	hi.Expiry = uint64(t0.Add(30 * time.Second).Unix())
	if err := hi.Sign(s); err != nil {
		t.Fatal(err)
	}
	f.put(hi)
	r := f.resolver()
	r.TTL, r.Now = 20*time.Second, func() time.Time { return clock }
	if res, err := r.Resolve("alice"); err != nil || res.Seq != 9 {
		t.Fatalf("%v %+v", err, res)
	}
	// The DHT now serves only an older record; the cache entry has timed out.
	f.recs = map[[32]byte][]*Record{}
	f.put(record(t, s, "alice", 5, 7))
	clock = t0.Add(21 * time.Second)
	if res, err := r.Resolve("alice"); err != nil || res.Seq != 9 {
		t.Fatalf("still-valid higher-seq cached record not kept: %v %+v", err, res)
	}
	clock = t0.Add(35 * time.Second) // past hi's signed expiry, within the refreshed TTL
	if res, err := r.Resolve("alice"); err == nil {
		t.Fatalf("served a record past its signed expiry: seq %d expiry %d, now %d", res.Seq, res.Record.Expiry, clock.Unix())
	}
}

// A7 Medium 7: freshness is checked after the (possibly slow) chain and DHT
// round trips, not against a clock sample taken before them.
func TestResolverChecksExpiryAfterSlowLookup(t *testing.T) {
	s := signer(t, 1)
	f := &fakeNet{entries: map[string]*ChainEntry{"alice": {ChainID: "c", Active: true, KeySuite: s.Suite(), KeyPub: s.Public(), Epoch: 7}}, recs: map[[32]byte][]*Record{}}
	t0 := time.Now()
	clock := t0
	rec := record(t, s, "alice", 1, 7)
	rec.Expiry = uint64(t0.Add(10 * time.Second).Unix())
	if err := rec.Sign(s); err != nil {
		t.Fatal(err)
	}
	f.put(rec)
	r := f.resolver()
	r.Now = func() time.Time { return clock }
	lookup := r.Lookup
	r.Lookup = func(k [32]byte) []*Record { clock = t0.Add(20 * time.Second); return lookup(k) }
	if res, err := r.Resolve("alice"); !errors.Is(err, ErrUnverifiable) {
		t.Fatalf("record that expired during the lookup accepted: %v %+v", err, res)
	}
}

// A7 Medium 8: a full resolver keeps every seq floor it has accepted and
// refuses the new name instead; one top-level name cannot use up the table
// with free subnames.
func TestResolverKeepsSeqFloorsWhenFull(t *testing.T) {
	s, m := signer(t, 1), signer(t, 2)
	f := &fakeNet{entries: map[string]*ChainEntry{
		"alice":   {ChainID: "c", Active: true, KeySuite: s.Suite(), KeyPub: s.Public(), Epoch: 7},
		"bob":     {ChainID: "c", Active: true, KeySuite: s.Suite(), KeyPub: s.Public(), Epoch: 7},
		"mallory": {ChainID: "c", Active: true, KeySuite: m.Suite(), KeyPub: m.Public(), Epoch: 7},
	}, recs: map[[32]byte][]*Record{}}
	f.put(record(t, s, "alice", 9, 7))
	f.put(record(t, s, "bob", 1, 7))
	f.put(record(t, m, "x.mallory", 1, 7))
	r := f.resolver()
	if _, err := r.Resolve("alice"); err != nil {
		t.Fatal(err)
	}
	// One name and its subnames hold their quota: a further subname is
	// refused, other names are unaffected.
	r.tops["mallory"] = MaxFloorsPerTop
	if _, err := r.Resolve("x.mallory"); !errors.Is(err, ErrUnverifiable) {
		t.Fatalf("subname past its top-level quota: %v", err)
	}
	// Fill the table.
	for i := len(r.seen); i < MaxSeen; i++ {
		r.seen[fmt.Sprintf("n%d|00", i)] = 1
	}
	if _, err := r.Resolve("bob"); !errors.Is(err, ErrUnverifiable) {
		t.Fatalf("new name accepted although its floor cannot be kept: %v", err)
	}
	f.recs = map[[32]byte][]*Record{} // the DHT now serves only a replay of an older alice record
	f.put(record(t, s, "alice", 5, 7))
	if res, err := r.Resolve("alice"); err == nil && res.Seq < 9 {
		t.Fatalf("full resolver forgot alice's floor: accepted seq %d below 9", res.Seq)
	}
	r.Forget("alice") // without the cached seq-9 record: the floor alone must refuse seq 5
	if res, err := r.Resolve("alice"); !errors.Is(err, ErrUnverifiable) {
		t.Fatalf("full resolver forgot alice's floor: %v %+v", err, res)
	}
}

// The persisted v0.2 floors count against their top-level name's quota
// after a restart.
func TestResolverLoadCountsFloors(t *testing.T) {
	p := filepath.Join(t.TempDir(), "hw.json")
	if err := os.WriteFile(p, []byte(`{"c|alice|3|00":{"seq":1},"c|blog.alice|3|00":{"seq":1},"c|bob|1|00":{"seq":1}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	r := &Resolver{StatePath: p}
	r.loadHW()
	if r.tops["alice"] != 2 || r.tops["bob"] != 1 {
		t.Fatalf("floor counts after load: %v", r.tops)
	}
}
