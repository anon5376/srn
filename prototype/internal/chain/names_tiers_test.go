package chain

import (
	"errors"
	"testing"

	"srn/internal/names"
)

func TestTierActivationParams(t *testing.T) {
	p := v2Params(nil, 10)
	if p.NamesTiersActive(100) {
		t.Fatal("tiers active without a height")
	}
	for _, h := range []uint64{10, 30} {
		p.NamesTiersHeight = u64p(h)
		if err := p.Validate(); err != nil || p.NamesTiersActive(h-1) || !p.NamesTiersActive(h) {
			t.Fatalf("activation at %d: %v", h, err)
		}
	}
	p.NamesTiersHeight = u64p(9)
	if p.Validate() == nil {
		t.Error("accepted activation before v2")
	}
	p.NamesV2Height = nil
	if p.Validate() == nil {
		t.Error("accepted tiers without v2")
	}
}

func TestTierActivationRegistration(t *testing.T) {
	w, m, r1, r2 := newWallet(t, 1), newWallet(t, 2), newWallet(t, 3), newWallet(t, 4)
	p := v2Params(map[string]uint64{w.addr.String(): 100 * Coin}, 0)
	p.NamesTiersHeight = u64p(8)
	c, err := New(p)
	if err != nil {
		t.Fatal(err)
	}
	pl := policyFor(w, r1, r2)
	registerV2(t, c, w, m, "alice", pl) // revealed at height 4
	for _, name := range []string{"agent", "bare", "base.unknown", "sub.base.site"} {
		// A valid aged commitment makes the reveal fail on the name rule alone.
		s := salt(5)
		h := NameCommitHashV2(p.ChainID, w.addr, name, pl.Hash(), s)
		if err := w.submit(t, c, &Tx{Type: TxNameCommit, NameOp: &NameOp{Commit: &h}}); err != nil {
			t.Fatal(err)
		}
		mineN(t, c, m, int(p.NameRulesV2().CommitMin))
		err := w.submit(t, c, &Tx{Type: TxNameReveal, NameOp: &NameOp{Name: name, Salt: s, Policy: pl}})
		if !errors.Is(err, names.ErrSyntax) {
			t.Fatalf("post-activation reveal %q: got %v, want name syntax error", name, err)
		}
	}
	registerV2(t, c, w, m, "base.agent", pl)
	b, st := c.Tip()
	proof, err := st.NameProof("base.agent")
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := proof.Verify(b.Header.StateRoot)
	if err != nil || leaf == nil || leaf.Name != "base.agent" || leaf.Owner != w.addr {
		t.Fatalf("registered leaf %v, %v", leaf, err)
	}
	want := NameFeeV2(st.Genesis, "base") * NameTierFeeMultiplier
	if got := st.NameInfo(p, "base.agent").FeePerTerm; got != want || st.BurnedNames != want+NameFeeV2(st.Genesis, "alice") {
		t.Fatalf("tier rent %d, want %d; burned %d", got, want, st.BurnedNames)
	}
	for c.Height() < st.Names["alice"].Expiry-p.NameRulesV2().RenewWindow {
		mineOne(t, c, m.addr)
	}
	if err := w.submit(t, c, &Tx{Type: TxNameRenew, NameOp: &NameOp{Name: "alice"}}); err != nil {
		t.Fatal(err)
	}
	mineOne(t, c, m.addr)
	_, renewed := c.Tip()
	if renewed.Names["alice"].Expiry != st.Names["alice"].Expiry+p.NameRulesV2().Term {
		t.Fatal("legacy name lost its renewal")
	}
}

// .self is the browser-internal tier: neither "self" nor "<label>.self" is
// ever registrable, under v0.1, under v0.2 before the tiers height, or after it.
func TestSelfTierNeverRegistrable(t *testing.T) {
	t.Run("v0.1", func(t *testing.T) {
		c, w, _, m := nameSetup(t)
		if err := w.submit(t, c, commitTx(c, w, "self", salt(9))); err != nil {
			t.Fatal(err)
		}
		mineN(t, c, m, 2)
		if err := w.submit(t, c, revealTx(w, "self", salt(9))); !errors.Is(err, names.ErrSelfReserved) {
			t.Fatalf("v0.1 reveal of self: got %v, want ErrSelfReserved", err)
		}
	})
	for _, tiersAt := range []uint64{0, 50} {
		w, m, r1, r2 := newWallet(t, 1), newWallet(t, 2), newWallet(t, 3), newWallet(t, 4)
		p := v2Params(map[string]uint64{w.addr.String(): 100 * Coin}, 0)
		p.NamesTiersHeight = u64p(tiersAt)
		c, err := New(p)
		if err != nil {
			t.Fatal(err)
		}
		pl := policyFor(w, r1, r2)
		for i, name := range []string{"self", "home.self", "settings.self"} {
			s := salt(byte(20 + i))
			h := NameCommitHashV2(p.ChainID, w.addr, name, pl.Hash(), s)
			if err := w.submit(t, c, &Tx{Type: TxNameCommit, NameOp: &NameOp{Commit: &h}}); err != nil {
				t.Fatal(err)
			}
			mineN(t, c, m, int(p.NameRulesV2().CommitMin))
			err := w.submit(t, c, &Tx{Type: TxNameReveal, NameOp: &NameOp{Name: name, Salt: s, Policy: pl}})
			if !errors.Is(err, names.ErrSelfReserved) {
				t.Fatalf("tiers at %d, height %d: reveal %q: got %v, want ErrSelfReserved", tiersAt, c.Height(), name, err)
			}
		}
		if _, st := c.Tip(); len(st.Names) != 0 {
			t.Fatalf("tiers at %d: names registered: %v", tiersAt, st.Names)
		}
	}
}
