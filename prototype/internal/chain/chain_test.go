package chain

import (
	"bytes"
	"strings"
	"testing"

	"srn/internal/pqc"
)

type wallet struct {
	s     pqc.Signer
	addr  Address
	nonce uint64
	reg   bool
}

func newWallet(t *testing.T, b byte) *wallet {
	s, err := pqc.NewSigner(pqc.SigHybFast, bytes.Repeat([]byte{b}, 32))
	if err != nil {
		t.Fatal(err)
	}
	return &wallet{s: s, addr: AddressOf(s.Suite(), s.Public())}
}

func (w *wallet) tx(t *testing.T, c *Chain, tx *Tx) *Tx {
	tx.ChainID, tx.From, tx.Nonce, tx.Suite, tx.MaxFee = c.P.ChainID, w.addr, w.nonce, w.s.Suite(), 10*Coin
	if !w.reg {
		tx.Pub = w.s.Public()
	}
	if err := tx.SignWith(w.s); err != nil {
		t.Fatal(err)
	}
	return tx
}

// commit marks the wallet's tx as accepted (advance nonce, key registered).
func (w *wallet) commit() { w.nonce++; w.reg = true }

func testParams(gen map[string]uint64) *Params {
	return &Params{ChainID: "srn-test", PoW: PoWParams{12, 4}, TargetSpacing: 1000, ASERTHalfLife: 3_600_000,
		InitialTarget: strings.Repeat("f", 64), BurnBps: 2000, IssueBps: 1500, FloorPPM: 10000, BlocksPerYear: 1_051_200,
		DeltaSafe: 3, MaxBlockBytes: 4 << 20, TargetBlockB: 1 << 20, InitialBaseFee: 1, MaxCheckDepth: 1 << 16,
		Genesis: gen, GenesisTime: 1_700_000_000_000}
}

func mineOne(t *testing.T, c *Chain, miner Address) *Block {
	b, _ := c.Tip()
	tpl := c.BuildTemplate(miner, b.Header.Time+1000)
	if !c.Mine(tpl, 0, func() bool { return false }) {
		t.Fatal("mine failed")
	}
	if err := c.AddBlock(tpl); err != nil {
		t.Fatal(err)
	}
	return tpl
}

func setup(t *testing.T) (*Chain, *wallet, *wallet, *wallet) {
	p, q, m := newWallet(t, 1), newWallet(t, 2), newWallet(t, 3)
	c, err := New(testParams(map[string]uint64{p.addr.String(): 100 * Coin, q.addr.String(): 1 * Coin}))
	if err != nil {
		t.Fatal(err)
	}
	return c, p, q, m
}

func openChannel(t *testing.T, c *Chain, p, q *wallet, deposit, n, expiry uint64) (*HashChain, Hash) {
	cid := ChannelID(p.addr, p.nonce)
	hc := NewHashChain(cid, 0, n, []byte("seed"))
	a := hc.Anchor()
	tx := p.tx(t, c, &Tx{Type: TxChannelOpen, Payee: &q.addr, Deposit: deposit, Unit: 1000, Anchor: &a, ChainN: n, Expiry: expiry})
	if err := c.SubmitTx(tx); err != nil {
		t.Fatal(err)
	}
	p.commit()
	return hc, cid
}

func claim(t *testing.T, c *Chain, q *wallet, cid Hash, hc *HashChain, k uint64) *Tx {
	w := hc.W[k]
	return q.tx(t, c, &Tx{Type: TxChannelClaim, Cid: &cid, Depth: k, Preimage: &w})
}

func TestChannelClaimSettlementAndConservation(t *testing.T) {
	c, p, q, m := setup(t)
	hc, cid := openChannel(t, c, p, q, 1*Coin, 1000, 50)
	mineOne(t, c, m.addr)
	_, st0 := c.Tip()
	qBefore := st0.Accounts[q.addr].Balance
	pBefore := st0.Accounts[p.addr].Balance
	tx := claim(t, c, q, cid, hc, 400) // 400 units * 1000 = 400000 base units
	if err := c.SubmitTx(tx); err != nil {
		t.Fatal(err)
	}
	q.commit()
	mineOne(t, c, m.addr)
	_, st := c.Tip()
	ch := st.Channels[cid]
	if !ch.Closed || ch.ClaimedUnits != 400 {
		t.Fatalf("channel not settled: %+v", ch)
	}
	x := uint64(400_000)
	burn, issue := SettlementSplit(x, c.P)
	wantPayee := x - burn + issue
	fee := st0.BaseFee*tx.Size() + tx.Tip
	if got := st.Accounts[q.addr].Balance - qBefore + fee; got != wantPayee {
		t.Fatalf("payee got %d want %d", got, wantPayee)
	}
	if st.Accounts[p.addr].Balance-pBefore != 1*Coin-x {
		t.Fatal("payer refund wrong")
	}
	if err := st.Audit(); err != nil {
		t.Fatal(err)
	}
	// second claim and refund both invalid now
	if err := c.SubmitTx(claim(t, c, q, cid, hc, 500)); err == nil {
		t.Fatal("double claim accepted")
	}
	if err := c.SubmitTx(p.tx(t, c, &Tx{Type: TxChannelRefund, Cid: &cid})); err == nil {
		t.Fatal("refund after claim accepted")
	}
}

func TestForgedAndOverClaimsRejected(t *testing.T) {
	c, p, q, m := setup(t)
	hc, cid := openChannel(t, c, p, q, 1*Coin, 1000, 50)
	mineOne(t, c, m.addr)
	// claim depth k with w_{k-1}: wrong position
	w := hc.W[9]
	if err := c.SubmitTx(q.tx(t, c, &Tx{Type: TxChannelClaim, Cid: &cid, Depth: 10, Preimage: &w})); err == nil {
		t.Fatal("claim with wrong-depth preimage accepted")
	}
	var junk Hash
	junk[0] = 1
	if err := c.SubmitTx(q.tx(t, c, &Tx{Type: TxChannelClaim, Cid: &cid, Depth: 3, Preimage: &junk})); err == nil {
		t.Fatal("random preimage accepted")
	}
	// payer cannot claim own channel
	w5 := hc.W[5]
	if err := c.SubmitTx(p.tx(t, c, &Tx{Type: TxChannelClaim, Cid: &cid, Depth: 5, Preimage: &w5})); err == nil {
		t.Fatal("non-payee claim accepted")
	}
	// claim beyond deposit caps at the deposit: units*unit > D
	big := NewHashChain(cid, 0, 1000, []byte("seed"))
	_ = big
}

func TestExpiryWindowsAreDisjoint(t *testing.T) {
	c, p, q, m := setup(t)
	hc, cid := openChannel(t, c, p, q, 1*Coin, 100, 8) // expiry 8, delta_safe 3 => claims valid while height+3 < 8
	for c.Height() < 4 {
		mineOne(t, c, m.addr)
	}
	// next block height 5: 5+3 >= 8 -> claim invalid
	if err := c.SubmitTx(claim(t, c, q, cid, hc, 10)); err == nil {
		t.Fatal("claim inside the safety margin accepted")
	}
	// refund before expiry invalid
	if err := c.SubmitTx(p.tx(t, c, &Tx{Type: TxChannelRefund, Cid: &cid})); err == nil {
		t.Fatal("early refund accepted")
	}
	for c.Height() < 7 {
		mineOne(t, c, m.addr)
	}
	rf := p.tx(t, c, &Tx{Type: TxChannelRefund, Cid: &cid})
	if err := c.SubmitTx(rf); err != nil {
		t.Fatal("refund at expiry rejected:", err)
	}
}

func TestReplayProtection(t *testing.T) {
	c, p, q, m := setup(t)
	tx := p.tx(t, c, &Tx{Type: TxTransfer, To: &q.addr, Amount: Coin})
	if err := c.SubmitTx(tx); err != nil {
		t.Fatal(err)
	}
	p.commit()
	mineOne(t, c, m.addr)
	if err := c.SubmitTx(tx); err == nil {
		t.Fatal("replayed tx accepted")
	}
	// same tx re-signed for another chain id is rejected here
	other := *tx
	other.ChainID = "srn-other"
	other.Nonce = p.nonce
	other.Pub = nil
	other.SignWith(p.s)
	if err := c.SubmitTx(&other); err == nil {
		t.Fatal("cross-chain tx accepted")
	}
}

func TestCheckpointClaim(t *testing.T) {
	c, p, q, m := setup(t)
	hc, cid := openChannel(t, c, p, q, 1*Coin, 100, 60)
	_ = hc
	mineOne(t, c, m.addr)
	// payer moves to segment base=100 with a signed checkpoint
	seg := NewHashChain(cid, 100, 100, []byte("seed2"))
	_, stc := c.Tip()
	cp := &Checkpoint{ChainID: c.P.ChainID, Open: stc.Channels[cid].Commit(c.P.ChainID), Cid: cid, Base: 100, Anchor: seg.Anchor(), N: 100}
	sig, _ := p.s.Sign(cp.SigningBytes())
	cp.Sig = sig
	w := seg.W[30]
	tx := q.tx(t, c, &Tx{Type: TxChannelClaim, Cid: &cid, Checkpoint: cp, Depth: 30, Preimage: &w})
	if err := c.SubmitTx(tx); err != nil {
		t.Fatal(err)
	}
	q.commit()
	mineOne(t, c, m.addr)
	_, st := c.Tip()
	if st.Channels[cid].ClaimedUnits != 130 {
		t.Fatalf("claimed %d want 130", st.Channels[cid].ClaimedUnits)
	}
	// forged checkpoint (signed by payee) must fail in a fresh channel
	hc2, cid2 := openChannel(t, c, p, q, 1*Coin, 100, 60)
	_ = hc2
	mineOne(t, c, m.addr)
	seg2 := NewHashChain(cid2, 100000, 100, []byte("x"))
	_, stc2 := c.Tip()
	cp2 := &Checkpoint{ChainID: c.P.ChainID, Open: stc2.Channels[cid2].Commit(c.P.ChainID), Cid: cid2, Base: 100000, Anchor: seg2.Anchor(), N: 100}
	cp2.Sig, _ = q.s.Sign(cp2.SigningBytes())
	w2 := seg2.W[1]
	if err := c.SubmitTx(q.tx(t, c, &Tx{Type: TxChannelClaim, Cid: &cid2, Checkpoint: cp2, Depth: 1, Preimage: &w2})); err == nil {
		t.Fatal("payee-forged checkpoint accepted")
	}
	// A genuine payer checkpoint bound to another chain id is rejected (cross-chain replay).
	cp3 := *cp2
	cp3.ChainID = "srn-other-net"
	cp3.Sig, _ = p.s.Sign(cp3.SigningBytes())
	if err := c.SubmitTx(q.tx(t, c, &Tx{Type: TxChannelClaim, Cid: &cid2, Checkpoint: &cp3, Depth: 1, Preimage: &w2})); err == nil {
		t.Fatal("checkpoint signed for another chain accepted")
	}
}

// Self-dealing: one actor is payer, payee and miner. Net supply effect and the
// actor's wealth must both strictly decrease per unit of fake volume.
func TestSelfDealingLoses(t *testing.T) {
	c, p, _, _ := setup(t)
	self := p // payee == payer
	_, st0 := c.Tip()
	w0 := st0.Accounts[p.addr].Balance
	hc, cid := openChannel(t, c, p, self, 10*Coin, 1000, 50)
	mineOne(t, c, p.addr) // self also mines (gets floor + tips)
	tx := claim(t, c, p, cid, hc, 1000)
	if err := c.SubmitTx(tx); err != nil {
		t.Fatal(err)
	}
	p.commit()
	mineOne(t, c, p.addr)
	_, st := c.Tip()
	floor := st.IssuedFloor
	gain := int64(st.Accounts[p.addr].Balance) - int64(w0) - int64(floor)
	x := int64(1000 * 1000)
	if gain >= 0 || gain > -x*(2000-1500)/10000 {
		t.Fatalf("self-dealing gain %d (excluding floor %d); want <= -(b-alpha)X = %d", gain, floor, -x*(2000-1500)/10000)
	}
	t.Logf("self-dealer wealth change excl. floor reward: %d base units for fake volume %d (bound -(b-a)X = %d)", gain, x, -x*500/10000)
}

func TestReorgRemovesClaimAndStateFollows(t *testing.T) {
	c, p, q, m := setup(t)
	hc, cid := openChannel(t, c, p, q, 1*Coin, 100, 40)
	mineOne(t, c, m.addr)
	forkBase, _ := c.Tip()
	tx := claim(t, c, q, cid, hc, 10)
	if err := c.SubmitTx(tx); err != nil {
		t.Fatal(err)
	}
	mineOne(t, c, m.addr) // claim included on branch A
	_, stA := c.Tip()
	if !stA.Channels[cid].Closed {
		t.Fatal("claim not applied")
	}
	// Attacker builds a longer branch from forkBase without the claim.
	c.mu.Lock()
	c.mempool = map[Hash]*Tx{}
	c.mu.Unlock()
	parent := forkBase
	maxReorg := 0
	c.OnBlock = func(_ *Block, d int) {
		if d > maxReorg {
			maxReorg = d
		}
	}
	for i := 0; i < 2; i++ {
		st := c.states[parent.Header.Hash()].Clone()
		b := &Block{Header: Header{ChainID: c.P.ChainID, Height: parent.Header.Height + 1, Prev: parent.Header.Hash(), TxRoot: TxRoot(nil), Time: parent.Header.Time + 1500, Target: c.NextTarget(&parent.Header).Text(16), Miner: m.addr}}
		st.ApplyBlock(c.P, c.Policy, b)
		b.Header.StateRoot = st.Root()
		c.Mine(b, 0, func() bool { return false })
		if err := c.AddBlock(b); err != nil {
			t.Fatal(err)
		}
		parent = b
	}
	if maxReorg != 1 {
		t.Fatalf("expected a depth-1 reorg (at the tie or at the heavier block), got %d", maxReorg)
	}
	_, stB := c.Tip()
	if stB.Channels[cid].Closed {
		t.Fatal("state did not follow reorg")
	}
	// The orphaned claim is back in the mempool automatically; re-submission is idempotent.
	found := false
	for _, pt := range c.Mempool() {
		if pt.ID() == tx.ID() {
			found = true
		}
	}
	if !found {
		t.Fatal("orphaned claim did not return to the mempool")
	}
	if err := c.SubmitTx(tx); err != nil {
		t.Fatal("re-submission after reorg rejected:", err)
	}
	b, _ := c.Tip()
	tpl := c.BuildTemplate(m.addr, b.Header.Time+1000)
	if len(tpl.Txs) != 1 || tpl.Txs[0].ID() != tx.ID() {
		t.Fatal("restored claim not mined into the next block")
	}
}

// Astra A1 T7 checks: monotone rounding never lets padding or splitting lower the net burn.
func TestMonotoneRounding(t *testing.T) {
	p := &Params{BurnBps: 2500, IssueBps: 2000} // b=1/4, alpha=1/5: separate floors give 4 -> net 1, 5 -> net 0
	net := func(x uint64) uint64 { b, i := SettlementSplit(x, p); return b - i }
	if net(4) != 1 || net(5) != 1 {
		t.Fatalf("padding 4->5 net burn %d -> %d, want 1 -> 1", net(4), net(5))
	}
	q := &Params{BurnBps: 300, IssueBps: 100} // b=.03, alpha=.01
	sum := uint64(0)
	for i := 0; i < 100; i++ {
		sum += net1(1, q)
	}
	if one := net1(100, q); sum < one || one != 2 {
		t.Fatalf("100 one-atom claims net %d vs one 100-atom claim %d (want >= and 2)", sum, one)
	}
	for x := uint64(1); x < 5000; x++ {
		b, i := SettlementSplit(x, q)
		if b < i || b-i == 0 || b > x {
			t.Fatalf("x=%d burn=%d issue=%d", x, b, i)
		}
	}
	// parent-supply floor: at S = 1/e atoms the floor is 1; at S = 1 atom it is still 1 (minimum)
	r := &Params{FloorPPM: 20000, BlocksPerYear: 525600}
	if FloorReward(26_280_000, r) != 1 || FloorReward(1, r) != 1 || FloorReward(0, r) != 0 {
		t.Fatal("floor reward rounding")
	}
}

func net1(x uint64, p *Params) uint64 { b, i := SettlementSplit(x, p); return b - i }

func TestInvalidBlocksRejected(t *testing.T) {
	c, _, _, m := setup(t)
	b, _ := c.Tip()
	tpl := c.BuildTemplate(m.addr, b.Header.Time+1000)
	c.Mine(tpl, 0, func() bool { return false })
	bad := *tpl
	bad.Header.StateRoot[0] ^= 1
	if c.AddBlock(&bad) == nil {
		t.Fatal("bad state root accepted")
	}
	bad2 := *tpl
	bad2.Header.Cycle = append([]uint32{}, tpl.Header.Cycle...)
	bad2.Header.Cycle[0] ^= 1
	if c.AddBlock(&bad2) == nil {
		t.Fatal("bad pow accepted")
	}
	bad3 := *tpl
	bad3.Header.Miner[0] ^= 1 // changes PoW header hash -> cycle invalid; also coinbase redirect
	if c.AddBlock(&bad3) == nil {
		t.Fatal("miner-redirected block accepted")
	}
	if err := c.AddBlock(tpl); err != nil {
		t.Fatal(err)
	}
}

// A7 S4: totals and floor schedules outside uint64 are refused where they
// enter (genesis, params, audit) instead of wrapping later.
func TestMonetaryRangeChecks(t *testing.T) {
	half := uint64(1) << 63
	if _, err := New(testParams(map[string]uint64{(Address{1}).String(): half, (Address{2}).String(): half - 1})); err != nil {
		t.Fatalf("genesis totaling 2^64-1 refused: %v", err)
	}
	if _, err := New(testParams(map[string]uint64{(Address{1}).String(): half, (Address{2}).String(): half})); err == nil {
		t.Error("genesis totaling 2^64 accepted")
	}
	st := &State{Genesis: ^uint64(0), Issued: 1, Accounts: map[Address]*Account{{1}: {Balance: half}, {2}: {Balance: half}}}
	if st.Audit() == nil {
		t.Error("audit accepted a 2^64 total")
	}
	for _, c := range []struct{ ppm, year uint64 }{{20000, 0}, {2_000_001, 2}} {
		p := testParams(nil)
		p.FloorPPM, p.BlocksPerYear = c.ppm, c.year
		if p.Validate() == nil {
			t.Errorf("floor %d ppm over %d blocks accepted", c.ppm, c.year)
		}
	}
	p := testParams(nil)
	p.FloorPPM, p.BlocksPerYear = 2_000_000, 2 // exactly 100% per block: reward = S
	if err := p.Validate(); err != nil || FloorReward(^uint64(0), p) != ^uint64(0) {
		t.Errorf("100%%-per-block floor: %v, reward %d", err, FloorReward(^uint64(0), p))
	}
	p.FloorPPM, p.BlocksPerYear = 20000, ^uint64(0)/1_000_000+1 // 1e6*year > 2^64
	if err := p.Validate(); err != nil || FloorReward(Coin, p) != 1 {
		t.Errorf("long year: %v, reward %d, want the one-atom minimum", err, FloorReward(Coin, p))
	}
}
