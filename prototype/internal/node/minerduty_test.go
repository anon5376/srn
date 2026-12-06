package node

import (
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"srn/internal/chain"
)

func TestDutyRest(t *testing.T) {
	for _, c := range []struct {
		d    float64
		want time.Duration
	}{{1, 0}, {0, 0}, {1.5, 0}, {0.5, time.Second}, {0.25, 3 * time.Second}} {
		if got := dutyRest(time.Second, c.d); got != c.want {
			t.Errorf("dutyRest(1s, %v) = %v, want %v", c.d, got, c.want)
		}
	}
}

// A throttled miner still mines, mines less, and stops promptly while resting.
func TestMinerDuty(t *testing.T) {
	run := func(d float64) (blocks int, stopLag time.Duration) {
		p := &chain.Params{ChainID: "srn-duty-test", PoW: chain.PoWParams{EdgeBits: 12, CycleLen: 4}, TargetSpacing: 1000, ASERTHalfLife: 3_600_000,
			InitialTarget: strings.Repeat("f", 64), BurnBps: 300, IssueBps: 100, FloorPPM: 20000, BlocksPerYear: 525_600,
			MaxBlockBytes: 4 << 20, TargetBlockB: 1 << 20, InitialBaseFee: 1, BaseFeeV2Height: 1, MaxCheckDepth: 1 << 16, GenesisTime: 1_700_000_000_000}
		c, err := chain.New(p)
		if err != nil {
			t.Fatal(err)
		}
		MineDuty = d
		defer func() { MineDuty = 1 }()
		var stop atomic.Bool
		done := make(chan struct{})
		go func() { Miner(c, chain.Address{7}, &stop, nil); close(done) }()
		time.Sleep(800 * time.Millisecond)
		stop.Store(true)
		t0 := time.Now()
		<-done
		tip, _ := c.Tip()
		return int(tip.Header.Height), time.Since(t0)
	}
	full, _ := run(1)
	slow, lag := run(0.05)
	t.Logf("blocks in 800ms: duty 1 = %d, duty 0.05 = %d; stop lag %v", full, slow, lag)
	if slow < 1 || slow*3 > full {
		t.Fatalf("duty 0.05 mined %d blocks vs %d at full duty; want at least 1 and under a third", slow, full)
	}
	if lag > 300*time.Millisecond {
		t.Fatalf("miner took %v to stop while resting", lag)
	}
}
