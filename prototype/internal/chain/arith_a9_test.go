package chain

import (
	"math"
	"strings"
	"testing"

	"srn/internal/pqc"
)

// A9-H7: the consensus height windows use checked sums. With
// DeltaSafe = 2^64-2 an unchecked height+DeltaSafe wraps below the expiry and
// reopens the claim window of an expired channel.
func TestA9CheckedHeightWindows(t *testing.T) {
	p := testParams(nil)
	p.DeltaSafe = math.MaxUint64 - 1
	payee := Address{2}
	cid := Hash{9}
	hc := NewHashChain(cid, 0, 10, []byte("a9"))
	s := &State{Height: 6, Accounts: map[Address]*Account{}, Channels: map[Hash]*Channel{
		cid: {Cid: cid, Payer: Address{1}, Payee: payee, Deposit: 10_000, Unit: 1000, Anchor: hc.Anchor(), N: 10, Expiry: 5},
	}}
	w := hc.W[1]
	err := s.checkClaim(p, pqc.DefaultPolicy(), &Tx{Type: TxChannelClaim, From: payee, Cid: &cid, Depth: 1, Preimage: &w})
	if err == nil || !strings.Contains(err.Error(), "past claim deadline") {
		t.Fatalf("claim at height 6 on a channel that expired at 5: got %v, want past claim deadline", err)
	}
	// Without a wrap the windows are unchanged: DeltaSafe 3, expiry 10.
	p.DeltaSafe = 3
	s.Channels[cid].Expiry = 10
	if err := s.checkClaim(p, pqc.DefaultPolicy(), &Tx{Type: TxChannelClaim, From: payee, Cid: &cid, Depth: 1, Preimage: &w}); err != nil {
		t.Fatalf("claim at 6 with expiry 10 and delta_safe 3: %v", err)
	}
	s.Height = 7 // 7+3 >= 10
	if err := s.checkClaim(p, pqc.DefaultPolicy(), &Tx{Type: TxChannelClaim, From: payee, Cid: &cid, Depth: 1, Preimage: &w}); err == nil {
		t.Fatal("claim at 7 with expiry 10 and delta_safe 3 accepted")
	}
}
