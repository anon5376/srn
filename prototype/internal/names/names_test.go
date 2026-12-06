package names

import (
	"bytes"
	"errors"
	"strings"
	"testing"
	"time"

	"srn/internal/pqc"
)

func TestValidSyntax(t *testing.T) {
	good := []string{"alice", "notes.alice", "a", "a-b.c-d", "x1.y2.z3.top", strings.Repeat("a", 63), "52" + strings.Repeat("a", 50) + ".x"}
	for _, n := range good {
		if err := Valid(n); err != nil {
			t.Errorf("%q rejected: %v", n, err)
		}
	}
	bad := []string{"", "Alice", "-a", "a-", "a..b", ".a", "a.", "a_b", "a b", "a.b.c.d.e", strings.Repeat("a", 64),
		strings.Repeat("a.", 100) + "a", "alice.srn", "srn", "é", "a/b", "a:1",
		strings.Repeat("a", 52),                                // raw id look-alike
		"aaaabbbbccccddddeeeeffffgggghhhh22223333444455556666", // base32 alphabet, 52 chars
	}
	for _, n := range bad {
		if err := Valid(n); err == nil {
			t.Errorf("%q accepted", n)
		}
	}
	// 52 chars that are NOT pure base32 (contain '8' or '-') are names.
	if err := Valid(strings.Repeat("a", 51) + "8"); err != nil {
		t.Errorf("non-base32 52-char name rejected: %v", err)
	}
	if ValidTop("notes.alice") == nil || ValidTop("alice") != nil {
		t.Error("ValidTop")
	}
	if TopLevel("a.b.alice") != "alice" || TopLevel("alice") != "alice" {
		t.Error("TopLevel")
	}
}

func signer(t *testing.T, b byte) pqc.Signer {
	s, err := pqc.NewSigner(pqc.SigHybFast, bytes.Repeat([]byte{b}, 32))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

const srvHex = "0102030405060708091011121314151617181920212223242526272829303132"

func record(t *testing.T, s pqc.Signer, name string, seq, epoch uint64) *Record {
	r := &Record{ChainID: "c", Name: name, ServerID: srvHex, Endpoints: []string{"1.2.3.4:5"}, Epoch: epoch, Seq: seq,
		Expiry: uint64(time.Now().Add(time.Hour).Unix())}
	if err := r.Sign(s); err != nil {
		t.Fatal(err)
	}
	return r
}

func TestRecordCheck(t *testing.T) {
	s := signer(t, 1)
	now := uint64(time.Now().Unix())
	r := record(t, s, "alice", 1, 7)
	if err := r.Check(now, pqc.DefaultPolicy()); err != nil {
		t.Fatal(err)
	}
	e := &ChainEntry{ChainID: "c", Active: true, KeySuite: s.Suite(), KeyPub: s.Public(), Epoch: 7}
	if err := r.CheckOwner(e); err != nil {
		t.Fatal(err)
	}
	for label, mut := range map[string]func(*Record){
		"name changed":   func(x *Record) { x.Name = "bob" },
		"server changed": func(x *Record) { x.ServerID = strings.Repeat("ab", 32) },
		"seq changed":    func(x *Record) { x.Seq = 99 },
		"endpoint added": func(x *Record) { x.Endpoints = append(x.Endpoints, "6.6.6.6:1") },
	} {
		x := *r
		mut(&x)
		if x.Check(now, pqc.DefaultPolicy()) == nil {
			t.Errorf("%s: forged record accepted", label)
		}
	}
	x := *r
	x.Expiry = now - 1
	if x.CheckFormat(now, pqc.DefaultPolicy()) == nil {
		t.Error("expired record accepted")
	}
	x.Expiry = now + MaxRecordLifetime + MaxClockSkew + 10
	if x.CheckFormat(now, pqc.DefaultPolicy()) == nil {
		t.Error("record with far-future expiry accepted")
	}
	if r.CheckOwner(&ChainEntry{ChainID: "c", Active: true, KeySuite: s.Suite(), KeyPub: s.Public(), Epoch: 8}) == nil {
		t.Error("record from an old epoch accepted")
	}
	if r.CheckOwner(&ChainEntry{ChainID: "other", Active: true, KeySuite: s.Suite(), KeyPub: s.Public(), Epoch: 7}) == nil {
		t.Error("record for another chain accepted")
	}
	// session (non-hybrid) keys may not sign records
	ss, _ := pqc.NewSigner(pqc.SigSession, bytes.Repeat([]byte{2}, 32))
	if record(t, ss, "alice", 1, 7).CheckFormat(now, pqc.DefaultPolicy()) == nil {
		t.Error("record signed by a non-hybrid key accepted")
	}
	other := record(t, signer(t, 3), "alice", 1, 7)
	if NameKey("alice", r.KeyID()) == NameKey("alice", other.KeyID()) {
		t.Error("two keys share one DHT slot")
	}
}

// fakeNet is an in-memory chain + DHT for resolver tests.
type fakeNet struct {
	entries  map[string]*ChainEntry
	recs     map[[32]byte][]*Record
	chainErr error
}

func (f *fakeNet) resolver() *Resolver {
	return &Resolver{
		Chain: func(top string) (*ChainEntry, error) {
			if f.chainErr != nil {
				return nil, f.chainErr
			}
			return f.entries[top], nil
		},
		Lookup: func(k [32]byte) []*Record { return f.recs[k] },
		TTL:    time.Nanosecond, // no caching unless a test wants it
	}
}

func (f *fakeNet) put(r *Record) { k := NameKey(r.Name, r.KeyID()); f.recs[k] = append(f.recs[k], r) }

func TestResolverVerifiedAndSubname(t *testing.T) {
	s := signer(t, 1)
	f := &fakeNet{entries: map[string]*ChainEntry{"alice": {ChainID: "c", Active: true, KeySuite: s.Suite(), KeyPub: s.Public(), Epoch: 7}}, recs: map[[32]byte][]*Record{}}
	f.put(record(t, s, "alice", 5, 7))
	f.put(record(t, s, "alice", 9, 7))
	f.put(record(t, s, "notes.alice", 1, 7))
	r := f.resolver()
	res, err := r.Resolve("alice")
	if err != nil || !res.Verified || res.Seq != 9 || res.ServerID.String() != srvHex {
		t.Fatalf("%v %+v", err, res)
	}
	if res, err := r.Resolve("notes.alice"); err != nil || !res.Verified {
		t.Fatalf("subname: %v %+v", err, res)
	}
	if _, err := r.Resolve("bob"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown name: %v", err)
	}
	if _, err := r.Resolve("other.alice"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("subname without record: %v", err)
	}
	f.entries["alice"].Active = false
	if _, err := r.Resolve("alice"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expired name: %v", err)
	}
	f.entries["alice"].Active = true
	f.chainErr = errors.New("down")
	if _, err := r.Resolve("alice"); !errors.Is(err, ErrUnverifiable) {
		t.Fatalf("chain down: %v", err)
	}
}

func TestResolverCacheExpires(t *testing.T) {
	s := signer(t, 1)
	f := &fakeNet{entries: map[string]*ChainEntry{"alice": {ChainID: "c", Active: true, KeySuite: s.Suite(), KeyPub: s.Public(), Epoch: 7}}, recs: map[[32]byte][]*Record{}}
	f.put(record(t, s, "alice", 1, 7))
	clock := time.Now()
	r := f.resolver()
	r.TTL, r.Now = time.Minute, func() time.Time { return clock }
	if _, err := r.Resolve("alice"); err != nil {
		t.Fatal(err)
	}
	f.entries["alice"].Active = false
	if _, err := r.Resolve("alice"); err != nil {
		t.Fatal("cached resolution not used within TTL")
	}
	clock = clock.Add(2 * time.Minute)
	if _, err := r.Resolve("alice"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("stale cache served after TTL: %v", err)
	}
}

// Names a browser would rewrite (numeric last label -> IPv4) or show as
// look-alike Unicode (punycode) are refused, matching the SRN patches for Firefox.
func TestValidRejectsNumericAndPunycode(t *testing.T) {
	for _, bad := range []string{"0", "123", "a.1", "0x", "0x1f", "notes.0xff", "xn--80ak6aa92e", "xn--abc.alice"} {
		if Valid(bad) == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	for _, good := range []string{"a1", "1a", "0xg", "web3", "notes.alice", "x-n--a"} {
		if err := Valid(good); err != nil {
			t.Errorf("%q rejected: %v", good, err)
		}
	}
}
