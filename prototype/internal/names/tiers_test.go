package names

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"srn/internal/ident"
)

func TestTierNamesAndURN(t *testing.T) {
	for _, tier := range Tiers {
		reg := "base." + tier
		if err := ValidRegistrable(reg, true); err != nil {
			t.Fatal(err)
		}
		for _, rest := range []string{"base", "notes.base", "a.b.base"} {
			host := rest + "." + tier
			urn, err := FormatURN(host)
			if err != nil || urn != "srn:"+tier+":"+rest {
				t.Fatalf("FormatURN(%q) = %q, %v", host, urn, err)
			}
			got, err := ParseURN(urn)
			if err != nil || got != host || Tier(host) != tier || Registrable(host) != reg || TopLevel(host) != reg {
				t.Fatalf("round trip or registrable unit for %q: %q, %v", host, got, err)
			}
		}
	}
	for _, host := range []string{"agent", "site", "alice", "a.base.agent", "base.unknown", "123.agent", "0xff.site", "xn--name.svc"} {
		if ValidRegistrable(host, true) == nil {
			t.Errorf("accepted registration %q", host)
		}
	}
	if ValidRegistrable("alice", false) != nil || ValidRegistrable("base.agent", false) == nil ||
		Registrable("sub.alice") != "alice" || Registrable("agent") != "agent" || Tier("agent") != "" {
		t.Error("legacy name syntax")
	}
	for _, host := range []string{"base", "base.unknown", ".agent", "a..agent", "B.agent", "a.b.c.d.agent", "0x.box"} {
		if _, err := FormatURN(host); err == nil {
			t.Errorf("formatted %q", host)
		}
	}
	for _, urn := range []string{"", "SRN:site:x", "srn:Agent:x", "srn:box:", "srn:svc:x:y", "srn:unknown:x", "srn://x.site/", "srn:site:x/", "srn:site:X", "srn:site:0xff"} {
		if _, err := ParseURN(urn); err == nil {
			t.Errorf("parsed %q", urn)
		}
	}
}

func TestTierSigningBytesLegacyVector(t *testing.T) {
	// Digest of the original §5c.1 encoding, before there were tier fields.
	r := &Record{Name: "alice", ChainID: "c", ServerID: srvHex, Seq: 7, Delegation: &Delegation{Name: "alice"}}
	if got := fmt.Sprintf("%x", r.Digest()); got != "aa2df6f1d8721153e0093ce1ef304c1fef2006f81532b704e7b9ddd3633d0266" {
		t.Fatalf("changed v0.2 signing vector: %s", got)
	}
}

func TestTierCredentialLifetime(t *testing.T) {
	const at = 1_000_000
	for _, first := range []string{"card", "binding", "certificate"} {
		t.Run(first, func(t *testing.T) {
			cert := ident.SessionCert{NotAfter: at + 80}
			card := &ident.AgentCard{Expiry: at + 80, Binding: &ident.OperatorBinding{NotAfter: at + 80}}
			switch first {
			case "card":
				card.Expiry = at
			case "binding":
				card.Binding.NotAfter = at
			case "certificate":
				cert.NotAfter = at
			}
			card.Cert = cert.Encode()
			r := &Record{Name: "base.agent", IssuedAt: at - 30, Expiry: at + 120, AgentCard: card,
				Delegation: &Delegation{IssuedAt: at - 30, Expiry: at + 120}}
			start := time.Unix(at-1, 0)
			if err := r.FreshV2(at - 1); err != nil {
				t.Fatal(err)
			}
			if got := (&Resolver{TTL: time.Hour}).cacheUntil(start, r); got.Unix() != at {
				t.Errorf("cache ends at %v", got)
			}
			if err := (&Resolution{Record: r}).Fresh(time.Unix(at, 0)); err == nil {
				t.Fatal("bridge accepted expired credential")
			}
		})
	}
}

func TestTierFloorGrouping(t *testing.T) {
	e := &ChainEntry{ChainID: "c", Epoch: 1}
	floors := map[string]HighWater{}
	for _, name := range strings.Fields("a.site b.a.site c.a.site d.site agent b.agent") {
		floors[hwKey(e, name, [32]byte{})] = HighWater{Seq: 1}
	}
	data, err := json.Marshal(floors)
	if err != nil {
		t.Fatal(err)
	}
	r := &Resolver{StatePath: filepath.Join(t.TempDir(), "floors.json")}
	if err := os.WriteFile(r.StatePath, data, 0600); err != nil {
		t.Fatal(err)
	}
	r.loadHW()
	if f := r.tops; f["a.site"] != 3 || f["d.site"] != 1 || f["agent"] != 1 || f["b.agent"] != 1 {
		t.Fatal(f)
	}
}

// .self is browser-internal: not a valid name anywhere, and the resolver
// refuses it with ErrSelfReserved (not "not found") before any chain or DHT
// lookup.
func TestSelfTierReserved(t *testing.T) {
	for _, n := range []string{"self", "settings.self", "about.self", "wallet.self", "keys.self", "log.self", "a.b.self"} {
		if !IsSelf(n) || !IsSelf(strings.ToUpper(n)) {
			t.Errorf("IsSelf(%q) = false", n)
		}
		if err := Valid(n); !errors.Is(err, ErrSelfReserved) || !errors.Is(err, ErrSyntax) {
			t.Errorf("Valid(%q) = %v", n, err)
		}
		for _, tiers := range []bool{false, true} {
			if err := ValidRegistrable(n, tiers); !errors.Is(err, ErrSelfReserved) {
				t.Errorf("ValidRegistrable(%q, %t) = %v", n, tiers, err)
			}
		}
		if _, err := FormatURN(n); err == nil {
			t.Errorf("FormatURN(%q) accepted", n)
		}
	}
	for _, n := range []string{"selfie", "self.agent", "myself", "self-help.site", "selfsite"} {
		if IsSelf(n) {
			t.Errorf("IsSelf(%q) = true", n)
		}
	}
	r := &Resolver{
		Chain:  func(string) (*ChainEntry, error) { t.Fatal("chain lookup for a .self name"); return nil, nil },
		Lookup: func([32]byte) []*Record { t.Fatal("DHT lookup for a .self name"); return nil },
	}
	for _, n := range []string{"settings.self", "self", "Wallet.Self"} {
		if _, err := r.Resolve(n); !errors.Is(err, ErrSelfReserved) || errors.Is(err, ErrNotFound) {
			t.Errorf("Resolve(%q) = %v, want ErrSelfReserved", n, err)
		}
	}
}
