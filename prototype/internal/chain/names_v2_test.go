package chain

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func u64p(v uint64) *uint64 { return &v }

// v2Params: names v0.2 from height `at`, short windows.
func v2Params(gen map[string]uint64, at uint64) *Params {
	p := testParams(gen)
	p.Names = &NameParams{Term: 20, Grace: 10, MaxTerms: 3, CommitMinAge: 2, CommitMaxAge: 15, FeePerTerm: []uint64{1 * Coin}}
	p.NamesV2Height = u64p(at)
	p.NamesV2 = &NameParamsV2{Term: 40, RenewWindow: 10, Grace: 10, MaxTerms: 2, Release: 20, PremiumMult: 100, CommitMin: 3, CommitMax: 20, RecoveryDelay: 8, Confirm: 5}
	return p
}

func policyFor(cur, r1, r2 *wallet) *NamePolicy {
	return &NamePolicy{CurSuite: cur.s.Suite(), CurPub: cur.s.Public(), R1: RecoveryKeyID(r1.s.Suite(), r1.s.Public()), R2: RecoveryKeyID(r2.s.Suite(), r2.s.Public())}
}

func registerV2(t *testing.T, c *Chain, w, m *wallet, name string, pl *NamePolicy) {
	t.Helper()
	h := NameCommitHashV2(c.P.ChainID, w.addr, name, pl.Hash(), salt(5))
	if err := w.submit(t, c, &Tx{Type: TxNameCommit, NameOp: &NameOp{Commit: &h}}); err != nil {
		t.Fatal(err)
	}
	mineN(t, c, m, int(c.P.NameRulesV2().CommitMin))
	if err := w.submit(t, c, &Tx{Type: TxNameReveal, NameOp: &NameOp{Name: name, Salt: salt(5), Policy: pl}}); err != nil {
		t.Fatal(err)
	}
	mineOne(t, c, m.addr)
}

// The rent table is ceil(S0 / 10^min(8, L+3)) and reads the genesis supply
// only: after floor issuance has moved the current supply, a renewal still
// burns exactly F(L) of S0 (council §1 test 1).
func TestNamesV2RentTableAndSupplyIndependence(t *testing.T) {
	const s0 = 1_234_567_891_234
	want := []uint64{123_456_790, 12_345_679, 1_234_568, 123_457, 12_346, 12_346, 12_346}
	for l := 1; l <= 7; l++ {
		if got := NameFeeV2(s0, strings.Repeat("a", l)); got != want[l-1] {
			t.Fatalf("F(%d) = %d, want %d", l, got, want[l-1])
		}
	}
	if NameFeeV2(100_000_000, "abcde") != 1 || NameFeeV2(100_000_001, "abcde") != 2 || NameFeeV2(0, "a") != 0 {
		t.Fatal("ceil at the 10^8 step")
	}
	p, m, r1, r2 := newWallet(t, 1), newWallet(t, 3), newWallet(t, 4), newWallet(t, 5)
	c, err := New(v2Params(map[string]uint64{p.addr.String(): 100 * Coin}, 0))
	if err != nil {
		t.Fatal(err)
	}
	registerV2(t, c, p, m, "alice", policyFor(p, r1, r2))
	mineN(t, c, m, 31) // into the renewal window
	_, st0 := c.Tip()
	if st0.Supply() == st0.Genesis {
		t.Fatal("supply did not move")
	}
	if err := p.submit(t, c, &Tx{Type: TxNameRenew, NameOp: &NameOp{Name: "alice"}}); err != nil {
		t.Fatal(err)
	}
	mineOne(t, c, m.addr)
	_, st := c.Tip()
	if got := st.BurnedNames - st0.BurnedNames; got != NameFeeV2(st.Genesis, "alice") {
		t.Fatalf("renewal burned %d, want F(5) of S0 = %d", got, NameFeeV2(st.Genesis, "alice"))
	}
}

// Inclusion and absence proofs verify against the block header's state root.
func TestNamesV2ProofsAgainstHeader(t *testing.T) {
	p, q, m, r1, r2 := newWallet(t, 1), newWallet(t, 2), newWallet(t, 3), newWallet(t, 4), newWallet(t, 5)
	c, err := New(v2Params(map[string]uint64{p.addr.String(): 100 * Coin, q.addr.String(): 100 * Coin}, 0))
	if err != nil {
		t.Fatal(err)
	}
	registerV2(t, c, p, m, "alice", policyFor(p, r1, r2))
	registerV2(t, c, q, m, "bob", policyFor(q, r1, r2))
	b, st := c.Tip()
	for _, name := range []string{"alice", "bob", "carol"} {
		pr, err := st.NameProof(name)
		if err != nil {
			t.Fatal(err)
		}
		js, _ := json.Marshal(pr)
		var back NameProof
		json.Unmarshal(js, &back)
		leaf, err := back.Verify(b.Header.StateRoot)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if (name == "carol") != (leaf == nil) {
			t.Fatalf("%s: leaf %v", name, leaf)
		}
		if leaf != nil && leaf.Owner != st.Names[name].Owner {
			t.Fatalf("%s: owner", name)
		}
		t.Logf("%s: proof %d bytes, %d non-empty siblings", name, len(js), len(pr.Siblings))
	}
	if StateRootV2(st.flatRoot(), st.NamesRoot()) != b.Header.StateRoot {
		t.Fatal("state root is not H(v2, flat, names)")
	}
}

// Hard fork: a chain built under v0.1 rules replays unchanged with any
// activation height above its tip, and a v0.1 name registered before the
// fork is migrated to a legacy policy at the fork height.
func TestNamesV2ActivationAndMigration(t *testing.T) {
	p, q, m, r1, r2 := newWallet(t, 1), newWallet(t, 2), newWallet(t, 3), newWallet(t, 4), newWallet(t, 5)
	gen := map[string]uint64{p.addr.String(): 100 * Coin, q.addr.String(): 100 * Coin}
	const fork = 8
	c, err := New(v2Params(gen, fork))
	if err != nil {
		t.Fatal(err)
	}
	if err := p.submit(t, c, commitTx(c, p, "alice", salt(9))); err != nil {
		t.Fatal(err)
	}
	mineN(t, c, m, 2)
	if err := p.submit(t, c, revealTx(p, "alice", salt(9))); err != nil {
		t.Fatal(err)
	}
	mineOne(t, c, m.addr) // height 3
	if err := p.submit(t, c, &Tx{Type: TxNamePolicy, NameOp: &NameOp{Name: "alice", Action: NameActRecover, Policy: policyFor(p, r1, r2)}}); err == nil {
		t.Fatal("v0.2 tx accepted before the fork")
	}
	for c.Height() < fork-1 {
		mineOne(t, c, m.addr)
	}
	_, pre := c.Tip()
	if pre.NamesV2 || pre.Names["alice"].Policy != nil {
		t.Fatal("v0.2 active before the fork height")
	}
	// The same blocks with no activation height (an old params file) replay
	// with identical roots: v0.1 behaviour is untouched below the fork.
	old := v2Params(gen, 0)
	old.NamesV2Height = nil
	ost, err := Replay(old, c.BestChain())
	if err != nil || ost.Root() != pre.Root() {
		t.Fatalf("pre-fork blocks under v0.1-only params: %v", err)
	}
	mineOne(t, c, m.addr) // the fork block
	_, st := c.Tip()
	ns := st.Names["alice"]
	if !st.NamesV2 || ns.Policy == nil || !ns.Policy.Legacy() || ns.Owner != p.addr || ns.KeyPub != nil || ns.EpochHeight != fork {
		t.Fatalf("migration: %+v", ns)
	}
	if err := p.submit(t, c, &Tx{Type: TxNameTransfer, NameOp: &NameOp{Name: "alice", NewOwner: &q.addr}}); err == nil {
		t.Fatal("v0.1 name_transfer accepted after the fork")
	}
	// The legacy owner installs a full policy (signed by the new K_cur = itself).
	pl := policyFor(p, r1, r2)
	d := NameActionDigest(c.P.ChainID, "alice", NameActRecover, ns.Epoch, ns.Nonce, pl.Hash(), pl.Owner())
	sig, _ := p.s.Sign(d)
	if err := p.submit(t, c, &Tx{Type: TxNamePolicy, NameOp: &NameOp{Name: "alice", Action: NameActRecover, Policy: pl, NewCurSig: sig}}); err != nil {
		t.Fatal(err)
	}
	mineOne(t, c, m.addr)
	_, st = c.Tip()
	if st.Names["alice"].Policy.Legacy() || st.Names["alice"].Epoch != ns.Epoch+1 {
		t.Fatal("legacy upgrade not applied")
	}
	// Replaying the whole chain with the fork moved below it fails: the
	// fork is a consensus change.
	early := v2Params(gen, 2)
	if _, err := Replay(early, c.BestChain()); err == nil {
		t.Fatal("chain replayed under a different activation height")
	}
	if _, err := Replay(c.P, c.BestChain()); err != nil {
		t.Fatal(err)
	}
}

// The live public chain (evidence/live-postfix), the earlier live chain and
// the global-demo chain replay with every root intact when their params get
// an activation height above their tip (the planned hard-fork setting).
func TestOldChainsReplayWithFutureActivation(t *testing.T) {
	for _, f := range []string{"../../evidence/live-postfix/chain.json", "../../evidence/live/chain.json", "../../evidence/global/chain.json"} {
		b, err := os.ReadFile(f)
		if os.IsNotExist(err) {
			t.Skip("private historical chain dump omitted from public snapshot")
		}
		if err != nil {
			t.Fatal(err)
		}
		var d struct {
			Params *Params  `json:"params"`
			Blocks []*Block `json:"blocks"`
		}
		if err := json.Unmarshal(b, &d); err != nil {
			t.Fatal(err)
		}
		if d.Params.NamesV2Height != nil || d.Params.NamesTiersHeight != nil {
			t.Fatalf("%s: old params already have an activation height", f)
		}
		tip := d.Blocks[len(d.Blocks)-1].Header.Height
		d.Params.NamesV2Height = u64p(tip + 1000)
		d.Params.NamesTiersHeight = u64p(tip + 1000)
		st, err := Replay(d.Params, d.Blocks)
		if err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		if st.NamesV2 {
			t.Fatalf("%s: v0.2 active", f)
		}
		d.Params.NamesV2Height = u64p(1)
		d.Params.NamesTiersHeight = u64p(1)
		if _, err := Replay(d.Params, d.Blocks); err == nil || !strings.Contains(err.Error(), "state root") {
			t.Fatalf("%s: activating v0.2 inside an old chain must break its roots: %v", f, err)
		}
		t.Logf("%s: %d blocks replay with both names activation heights at tip+1000", f, len(d.Blocks))
	}
}

func TestNamesV2ParamsValidate(t *testing.T) {
	d := DefaultNameParamsV2(NameProductionSpacingMs)
	if d.Term != NameTermBlocks || d.RenewWindow != NameRenewWindowBlocks || d.Grace != NameGraceBlocksV2 || d.Release != NameReleaseBlocks ||
		d.CommitMin != NameCommitMinBlocks || d.CommitMax != NameCommitMaxBlocks || d.RecoveryDelay != NameRecoveryDelayBlocks || d.Confirm != NameConfirmBlocks {
		t.Fatalf("council table at tau = 120 s: %+v", d)
	}
	if s := DefaultNameParamsV2(1000); s.Term != NameTermBlocks*120 || s.CommitMin != NameCommitMinBlocks*120 || s.Confirm != NameConfirmBlocks {
		t.Fatalf("rescaled to 1 s blocks: %+v", s)
	}
	bad := d
	bad.CommitMax = bad.CommitMin
	if err := bad.validate(); err == nil {
		t.Fatal("commit window accepted")
	}
}
