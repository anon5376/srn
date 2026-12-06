package chain

import (
	"math/big"
	"testing"
	"time"
)

// Prediction (written before running): fraction of graphs with an L-cycle ~ 1/L
// (random bipartite graph, edges = nodes per side); solve ~1-5 ms at e=14.
func TestPoWCycleRateAndVerify(t *testing.T) {
	for _, pp := range []PoWParams{{14, 8}, {14, 12}, {16, 12}, {16, 42}} {
		var hdr [32]byte
		hdr[0] = byte(pp.CycleLen)
		found, trials := 0, 400
		if pp.EdgeBits == 16 {
			trials = 150
		}
		t0 := time.Now()
		for nonce := uint64(0); nonce < uint64(trials); nonce++ {
			sols := pp.FindCycles(hdr, nonce)
			if len(sols) > 0 {
				found++
				if err := pp.VerifyCycle(hdr, nonce, sols[0]); err != nil {
					t.Fatalf("solver output failed verification: %v", err)
				}
				// wrong nonce must fail
				if pp.VerifyCycle(hdr, nonce+1000, sols[0]) == nil {
					t.Fatal("cycle verified under wrong nonce")
				}
				// tampered edge must fail
				bad := append([]uint32{}, sols[0]...)
				bad[0]++
				if bad[0] < bad[1] && pp.VerifyCycle(hdr, nonce, bad) == nil {
					t.Fatal("tampered cycle verified")
				}
			}
		}
		el := time.Since(t0)
		t.Logf("e=%d L=%d: graphs with L-cycle %d/%d = %.3f (1/L = %.3f); %.2f ms/graph", pp.EdgeBits, pp.CycleLen, found, trials, float64(found)/float64(trials), 1/float64(pp.CycleLen), float64(el.Microseconds())/1000/float64(trials))
	}
}

// Astra A2 §3 vectors: A1 = 2^252; on schedule -> A1; one half-life late -> 2A1; early -> A1/2;
// half a half-life late -> floor(A1*92674/65536).
func TestASERTVectors(t *testing.T) {
	A1 := new(big.Int).Lsh(big.NewInt(1), 252)
	U := new(big.Int).Sub(A1, big.NewInt(1))
	H := int64(172_800_000)
	acc := func(delta int64) *big.Int { return new(big.Int).Add(ASERT(U, delta, H), big.NewInt(1)) }
	if acc(0).Cmp(A1) != 0 {
		t.Fatal("on schedule")
	}
	if acc(H).Cmp(new(big.Int).Lsh(A1, 1)) != 0 {
		t.Fatal("one half-life late")
	}
	if acc(-H).Cmp(new(big.Int).Rsh(A1, 1)) != 0 {
		t.Fatal("one half-life early")
	}
	want := new(big.Int).Div(new(big.Int).Mul(A1, big.NewInt(92674)), big.NewInt(65536))
	if acc(H/2).Cmp(want) != 0 {
		t.Fatalf("half-life/2: got %v want %v", acc(H/2), want)
	}
	// saturation both ways
	if acc(1000*H).Cmp(new(big.Int).Lsh(big.NewInt(1), 256)) != 0 || acc(-1000*H).Cmp(big.NewInt(1)) != 0 {
		t.Fatal("saturation")
	}
	// negative fractional exponent: -H/2 gives F(32768)/2 = 92674/131072
	want2 := new(big.Int).Div(new(big.Int).Mul(A1, big.NewInt(92674)), big.NewInt(131072))
	if acc(-H/2).Cmp(want2) != 0 {
		t.Fatalf("-H/2: got %v want %v", acc(-H/2), want2)
	}
}
