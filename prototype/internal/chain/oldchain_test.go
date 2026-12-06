package chain

import (
	"encoding/json"
	"os"
	"testing"
)

// Old chains (no name transactions) must stay valid: the live testnet chain
// dump (1,403 blocks with transfers, channel opens and claims) replays with
// every header, tx root and state root unchanged.
func TestOldChainReplays(t *testing.T) {
	for _, f := range []string{"../../evidence/live/chain.json", "../../evidence/global/chain.json", "../../evidence/live-postfix/chain.json"} {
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
		if d.Params.BaseFeeV2Height != 0 {
			t.Fatalf("%s: stored params unexpectedly set base_fee_v2_height", f)
		}
		st, err := Replay(d.Params, d.Blocks)
		if err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		// Fee 1 with every block below target: the legacy and v2 base-fee rules
		// agree, so the history is also valid with v2 active from block 1 (the
		// rule the A6 code applied to the live chain; A7 High 1).
		v2 := *d.Params
		v2.BaseFeeV2Height = 1
		if _, err := Replay(&v2, d.Blocks); err != nil {
			t.Fatalf("%s with base_fee_v2_height=1: %v", f, err)
		}
		if len(st.Names) != 0 || len(st.NameCommits) != 0 || st.BurnedNames != 0 {
			t.Fatalf("%s: old chain has name state", f)
		}
		t.Logf("%s: replayed %d blocks, height %d", f, len(d.Blocks), st.Height)
	}
}

// A7 High 1: the base-fee rule is selected by height. Before BaseFeeV2Height
// (or with it unset) the exact pre-A6 rule applies; from it on, the minimum-step
// rule. The cases are the ones where the two rules differ.
func TestBaseFeeActivationHeight(t *testing.T) {
	p := &Params{TargetBlockB: 1000, BaseFeeV2Height: 10}
	cases := []struct {
		bf, size, legacy, v2 uint64
	}{
		{7, 0, 7, 6},          // empty block below bf 8: legacy frozen, v2 steps -1
		{7, 20000, 7, 8},      // 20x target: legacy frozen, v2 steps +1
		{8, 1001, 8, 9},       // just above target: legacy rounds to 0, v2 +1
		{1, 0, 1, 1},          // fee 1, empty: both stay at 1 (live testnet history)
		{1, 1000, 1, 1},       // at target: no change
		{1, 1001, 1, 2},       // above target at fee 1: only v2 rises
		{800, 4000, 900, 900}, // ±12.5% clamp identical for bf >= 8
		{100, 0, 88, 88},
	}
	for _, c := range cases {
		if got := nextBaseFee(p, 9, c.bf, c.size); got != c.legacy {
			t.Errorf("height 9 (before activation) bf=%d size=%d: got %d, legacy rule gives %d", c.bf, c.size, got, c.legacy)
		}
		if got := nextBaseFee(p, 10, c.bf, c.size); got != c.v2 {
			t.Errorf("height 10 (activation) bf=%d size=%d: got %d, v2 rule gives %d", c.bf, c.size, got, c.v2)
		}
		unset := &Params{TargetBlockB: 1000}
		if got := nextBaseFee(unset, 1<<40, c.bf, c.size); got != c.legacy {
			t.Errorf("unset activation bf=%d size=%d: got %d, want legacy %d", c.bf, c.size, got, c.legacy)
		}
	}
}

// A7 Low 1: a damaged archive (null params, null block entries) is an input
// error for the offline verifier, never a panic.
func TestReplayRejectsNullDumpEntries(t *testing.T) {
	p := testParams(nil)
	c, err := New(p)
	if err != nil {
		t.Fatal(err)
	}
	g, _ := c.Tip()
	for name, tc := range map[string]struct {
		p      *Params
		blocks []*Block
	}{
		"null params":      {nil, []*Block{g}},
		"null genesis":     {p, []*Block{nil}},
		"null later block": {p, []*Block{g, nil}},
		"empty block list": {p, nil},
	} {
		if _, err := Replay(tc.p, tc.blocks); err == nil {
			t.Errorf("%s: replay accepted a damaged dump", name)
		}
	}
}
