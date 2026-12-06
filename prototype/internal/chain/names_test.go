package chain

import (
	"bytes"
	"strings"
	"testing"

	"srn/internal/pqc"
)

// Short name parameters so tests can walk a name through its whole life.
func nameTestParams(gen map[string]uint64) *Params {
	p := testParams(gen)
	p.Names = &NameParams{Term: 20, Grace: 10, MaxTerms: 3, CommitMinAge: 2, CommitMaxAge: 15, FeePerTerm: []uint64{50 * Coin, 5 * Coin, 1 * Coin}}
	return p
}

func nameSetup(t *testing.T) (*Chain, *wallet, *wallet, *wallet) {
	p, q, m := newWallet(t, 1), newWallet(t, 2), newWallet(t, 3)
	c, err := New(nameTestParams(map[string]uint64{p.addr.String(): 100 * Coin, q.addr.String(): 100 * Coin}))
	if err != nil {
		t.Fatal(err)
	}
	return c, p, q, m
}

func salt(b byte) []byte { return bytes.Repeat([]byte{b}, 32) }

func (w *wallet) submit(t *testing.T, c *Chain, tx *Tx) error {
	err := c.SubmitTx(w.tx(t, c, tx))
	if err == nil {
		w.commit()
	}
	return err
}

func commitTx(c *Chain, w *wallet, name string, s []byte) *Tx {
	h := NameCommitHash(c.P.ChainID, name, w.addr, s)
	return &Tx{Type: TxNameCommit, NameOp: &NameOp{Commit: &h}}
}

func revealTx(w *wallet, name string, s []byte) *Tx {
	return &Tx{Type: TxNameReveal, NameOp: &NameOp{Name: name, Salt: s, KeySuite: w.s.Suite(), KeyPub: w.s.Public()}}
}

func mineN(t *testing.T, c *Chain, m *wallet, n int) {
	for i := 0; i < n; i++ {
		mineOne(t, c, m.addr)
	}
}

// register runs commit, waits CommitMinAge, reveals and mines it.
func register(t *testing.T, c *Chain, w, m *wallet, name string) {
	t.Helper()
	if err := w.submit(t, c, commitTx(c, w, name, salt(9))); err != nil {
		t.Fatal(err)
	}
	mineN(t, c, m, 2)
	if err := w.submit(t, c, revealTx(w, name, salt(9))); err != nil {
		t.Fatal(err)
	}
	mineOne(t, c, m.addr)
}

func TestNameLifecycle(t *testing.T) {
	c, p, q, m := nameSetup(t)
	np := c.P.NameRules()
	if err := p.submit(t, c, commitTx(c, p, "alice", salt(9))); err != nil {
		t.Fatal(err)
	}
	mineOne(t, c, m.addr) // commit in block 1
	if err := p.submit(t, c, revealTx(p, "alice", salt(9))); err == nil {
		t.Fatal("reveal accepted before commit_min_age")
	}
	mineOne(t, c, m.addr)
	_, st0 := c.Tip()
	b0, burned0 := st0.Accounts[p.addr].Balance, st0.Burned
	rev := p.tx(t, c, revealTx(p, "alice", salt(9)))
	if err := c.SubmitTx(rev); err != nil {
		t.Fatal(err)
	}
	p.commit()
	blk := mineOne(t, c, m.addr)
	_, st := c.Tip()
	ns := st.Names["alice"]
	if ns == nil || ns.Owner != p.addr || ns.Expiry != blk.Header.Height+np.Term || ns.KeyEpoch != blk.Header.Height {
		t.Fatalf("name state %+v", ns)
	}
	fee := st0.BaseFee*rev.Size() + rev.Tip
	nameFee := np.NameFee("alice")
	if nameFee != 1*Coin {
		t.Fatalf("fee table: %d", nameFee)
	}
	if b0-st.Accounts[p.addr].Balance != fee+nameFee || st.BurnedNames != nameFee || st.Burned-burned0 < nameFee {
		t.Fatalf("name fee not burned: paid %d, burned_names %d", b0-st.Accounts[p.addr].Balance, st.BurnedNames)
	}
	if len(st.NameCommits) != 0 {
		t.Fatal("used commitment not removed")
	}
	if err := st.Audit(); err != nil {
		t.Fatal(err)
	}
	v := st.NameInfo(c.P, "alice")
	if v.Status != NameActive || v.Owner == nil || *v.Owner != p.addr || !bytes.Equal(v.KeyPub, p.s.Public()) {
		t.Fatalf("view %+v", v)
	}
	// renew: owner only, bounded by max_terms
	if err := q.submit(t, c, &Tx{Type: TxNameRenew, NameOp: &NameOp{Name: "alice"}}); err == nil {
		t.Fatal("non-owner renewed")
	}
	for i := 0; i < 2; i++ {
		if err := p.submit(t, c, &Tx{Type: TxNameRenew, NameOp: &NameOp{Name: "alice"}}); err != nil {
			t.Fatalf("renew %d: %v", i, err)
		}
	}
	if err := p.submit(t, c, &Tx{Type: TxNameRenew, NameOp: &NameOp{Name: "alice"}}); err == nil {
		t.Fatal("renewed beyond max_terms")
	}
	mineOne(t, c, m.addr)
	_, st = c.Tip()
	if st.Names["alice"].Expiry != ns.Expiry+2*np.Term {
		t.Fatalf("renew: expiry %d", st.Names["alice"].Expiry)
	}
	// update key: new epoch
	k2 := newWallet(t, 7)
	if err := p.submit(t, c, &Tx{Type: TxNameUpdateKey, NameOp: &NameOp{Name: "alice", KeySuite: k2.s.Suite(), KeyPub: k2.s.Public()}}); err != nil {
		t.Fatal(err)
	}
	blk = mineOne(t, c, m.addr)
	_, st = c.Tip()
	if !bytes.Equal(st.Names["alice"].KeyPub, k2.s.Public()) || st.Names["alice"].KeyEpoch != blk.Header.Height {
		t.Fatal("update_key not applied")
	}
	// transfer without a key clears the record key; the old owner loses control
	if err := p.submit(t, c, &Tx{Type: TxNameTransfer, NameOp: &NameOp{Name: "alice", NewOwner: &q.addr}}); err != nil {
		t.Fatal(err)
	}
	mineOne(t, c, m.addr)
	_, st = c.Tip()
	if st.Names["alice"].Owner != q.addr || st.Names["alice"].KeyPub != nil {
		t.Fatalf("transfer: %+v", st.Names["alice"])
	}
	if err := p.submit(t, c, &Tx{Type: TxNameRenew, NameOp: &NameOp{Name: "alice"}}); err == nil {
		t.Fatal("old owner renewed after transfer")
	}
	if err := q.submit(t, c, &Tx{Type: TxNameUpdateKey, NameOp: &NameOp{Name: "alice", KeySuite: q.s.Suite(), KeyPub: q.s.Public()}}); err != nil {
		t.Fatal(err)
	}
	mineOne(t, c, m.addr)
	_, st = c.Tip()
	if err := st.Audit(); err != nil {
		t.Fatal(err)
	}
	// Full replay of the chain reproduces the same state root.
	rst, err := Replay(c.P, c.BestChain())
	if err != nil || rst.Root() != st.Root() {
		t.Fatalf("replay: %v", err)
	}
}

func TestNameExpiryGraceRelease(t *testing.T) {
	c, p, q, m := nameSetup(t)
	np := c.P.NameRules()
	register(t, c, p, m, "alice")
	_, st := c.Tip()
	exp := st.Names["alice"].Expiry
	for c.Height()+1 < exp {
		mineOne(t, c, m.addr)
	}
	_, st = c.Tip()
	if st.NameInfo(c.P, "alice").Status != NameActive {
		t.Fatal("not active before expiry")
	}
	mineOne(t, c, m.addr) // height exp: grace
	_, st = c.Tip()
	if s := st.NameInfo(c.P, "alice").Status; s != NameGrace {
		t.Fatalf("status %s, want grace", s)
	}
	// in grace: others cannot register, owner cannot transfer or re-key, owner can renew
	if err := q.submit(t, c, commitTx(c, q, "alice", salt(4))); err != nil {
		t.Fatal(err)
	}
	mineN(t, c, m, 2)
	if err := q.submit(t, c, revealTx(q, "alice", salt(4))); err == nil {
		t.Fatal("registered a name in its grace period")
	}
	if err := p.submit(t, c, &Tx{Type: TxNameTransfer, NameOp: &NameOp{Name: "alice", NewOwner: &q.addr}}); err == nil {
		t.Fatal("transfer in grace accepted")
	}
	for c.Height()+1 < exp+np.Grace {
		mineOne(t, c, m.addr)
	}
	mineOne(t, c, m.addr) // released
	_, st = c.Tip()
	if s := st.NameInfo(c.P, "alice").Status; s != NameReleased {
		t.Fatalf("status %s, want released", s)
	}
	if err := p.submit(t, c, &Tx{Type: TxNameRenew, NameOp: &NameOp{Name: "alice"}}); err == nil {
		t.Fatal("renewed a released name")
	}
	// After release anyone with a fresh, aged commitment can register it.
	if err := q.submit(t, c, commitTx(c, q, "alice", salt(5))); err != nil {
		t.Fatal(err)
	}
	mineN(t, c, m, 2)
	if err := q.submit(t, c, revealTx(q, "alice", salt(5))); err != nil {
		t.Fatalf("takeover of a released name: %v", err)
	}
	blk := mineOne(t, c, m.addr)
	_, st = c.Tip()
	if ns := st.Names["alice"]; ns.Owner != q.addr || ns.KeyEpoch != blk.Header.Height || ns.Registered != blk.Header.Height {
		t.Fatalf("after takeover: %+v", ns)
	}
}

func TestNameRenewInGrace(t *testing.T) {
	c, p, _, m := nameSetup(t)
	np := c.P.NameRules()
	register(t, c, p, m, "alice")
	_, st := c.Tip()
	exp := st.Names["alice"].Expiry
	for c.Height() < exp+1 {
		mineOne(t, c, m.addr)
	}
	if err := p.submit(t, c, &Tx{Type: TxNameRenew, NameOp: &NameOp{Name: "alice"}}); err != nil {
		t.Fatalf("owner renew in grace: %v", err)
	}
	mineOne(t, c, m.addr)
	_, st = c.Tip()
	if st.Names["alice"].Expiry != exp+np.Term || st.NameInfo(c.P, "alice").Status != NameActive {
		t.Fatalf("renew in grace: %+v", st.Names["alice"])
	}
}

func TestNameTxWellFormed(t *testing.T) {
	c, p, q, m := nameSetup(t)
	h := Hash{1}
	bad := []*Tx{
		{Type: TxNameCommit},                                                   // no name_op
		{Type: TxNameCommit, NameOp: &NameOp{}},                                // no commit
		{Type: TxNameCommit, NameOp: &NameOp{Commit: &h, Name: "x"}},           // extra name
		{Type: TxNameReveal, NameOp: &NameOp{Name: "alice", Salt: salt(1)}},    // no key
		{Type: TxNameRenew, NameOp: &NameOp{Name: "alice", Salt: salt(1)}},     // extra salt
		{Type: TxNameTransfer, NameOp: &NameOp{Name: "alice"}},                 // no new owner
		{Type: TxTransfer, To: &q.addr, Amount: 1, NameOp: &NameOp{Name: "x"}}, // name_op on transfer
		{Type: TxNameRenew, To: &q.addr, NameOp: &NameOp{Name: "alice"}},       // transfer field on name tx
		{Type: TxNameReveal, NameOp: &NameOp{Name: strings.Repeat("a", 300), Salt: salt(1), KeySuite: 1, KeyPub: []byte{1}}},
	}
	for i, tx := range bad {
		if err := c.SubmitTx(p.tx(t, c, tx)); err == nil {
			t.Errorf("malformed name tx %d accepted", i)
		}
	}
	// invalid names are rejected by consensus, raw-id look-alikes and subnames included
	bad2 := []string{"Alice", strings.Repeat("a", 52), "notes.alice", "srn", "a_b"}
	for _, n := range bad2 {
		if err := p.submit(t, c, commitTx(c, p, n, salt(2))); err != nil {
			t.Fatal(err)
		}
	}
	mineN(t, c, m, 2)
	for _, n := range bad2 {
		if err := c.SubmitTx(p.tx(t, c, revealTx(p, n, salt(2)))); err == nil || !strings.Contains(err.Error(), "invalid name") {
			t.Errorf("name %q: %v", n, err)
		}
	}
}

func TestNameFeeNeedsBalance(t *testing.T) {
	c, p, _, m := nameSetup(t)
	poor := newWallet(t, 9)
	if err := p.submit(t, c, &Tx{Type: TxTransfer, To: &poor.addr, Amount: 1 * Coin}); err != nil {
		t.Fatal(err)
	}
	mineOne(t, c, m.addr)
	// "ab" costs 5 coins per term: poor (1 coin) can commit but not reveal.
	if err := poor.submit(t, c, commitTx(c, poor, "ab", salt(3))); err != nil {
		t.Fatal(err)
	}
	mineN(t, c, m, 2)
	if err := c.SubmitTx(poor.tx(t, c, revealTx(poor, "ab", salt(3)))); err == nil || !strings.Contains(err.Error(), "name fee") {
		t.Fatalf("reveal without the name fee: %v", err)
	}
}

// Txs without name fields keep their pre-names signing bytes (txids and tx
// roots of old blocks are unchanged; TestOldChainReplays checks real chains).
func TestNonNameTxBytesUnchanged(t *testing.T) {
	c, p, q, _ := nameSetup(t)
	tx := p.tx(t, c, &Tx{Type: TxTransfer, To: &q.addr, Amount: 5})
	if !bytes.Equal(tx.SigningBytes(), encodeOld(tx)) {
		t.Fatal("transfer signing bytes changed")
	}
}

func encodeOld(t *Tx) []byte {
	// the v1 encoding before SRN Names, verbatim
	return pqc.Encode([]byte("SRN-Tx-v1"), []byte(t.ChainID), []byte(t.Type), t.From[:], u64(t.Nonce), u64(t.MaxFee), u64(t.Tip), u16(t.Suite), t.Pub,
		optAddr(t.To), u64(t.Amount), optAddr(t.Payee), u64(t.Deposit), u64(t.Unit), optAddr(t.Anchor), u64(t.ChainN), u64(t.Expiry),
		optAddr(t.Cid), optCP(t.Checkpoint), u64(t.Depth), optAddr(t.Preimage))
}
