package gateway

import (
	"encoding/json"
	"errors"
	"testing"

	"srn/internal/chain"
	"srn/internal/pqc"
)

const statsParams = `{"chain_id":"srn-test","pow":{"edge_bits":15,"cycle_len":12},"target_spacing_ms":5000,"asert_half_life_ms":20000,
"initial_target":"0aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","burn_bps":300,"issue_bps":100,
"floor_ppm_per_yr":20000,"blocks_per_year":525600,"delta_safe":0,"max_block_bytes":4194304,"target_block_bytes":1048576,
"initial_base_fee":1,"max_check_depth":65536,"genesis":{"0df18453d7f4f31e9a2f4d3610b276fb1020e2dc383d9878df26303a5ef84753":100000000000,
"e4851be27d425fa8394e221a27d2eeda47377b88d02e0f68c64cff650f285e24":10000000000},"genesis_time":1000000}`

func testParams(t *testing.T) *chain.Params {
	t.Helper()
	var p chain.Params
	if err := json.Unmarshal([]byte(statsParams), &p); err != nil {
		t.Fatal(err)
	}
	return &p
}

// statsChain serves full blocks with real state roots, like a node.
type statsChain struct {
	t       *testing.T
	p       *chain.Params
	genesis chain.Hash
	bs      []chain.Block // bs[i] is height i+1
	calls   int
}

func newStatsChain(t *testing.T, n int) *statsChain {
	c := &statsChain{t: t, p: testParams(t)}
	st, err := chain.GenesisState(c.p)
	if err != nil {
		t.Fatal(err)
	}
	c.genesis = chain.GenesisBlock(c.p, st).Header.Hash()
	c.extend(n, chain.Address{0x85})
	return c
}

// state replays c.bs from genesis (test helper, independent of the ledger).
func (c *statsChain) state() *chain.State {
	st, _ := chain.GenesisState(c.p)
	for i := range c.bs {
		if err := st.ApplyBlock(c.p, pqc.DefaultPolicy(), &c.bs[i]); err != nil {
			c.t.Fatal(err)
		}
	}
	return st
}

func (c *statsChain) extend(n int, miner chain.Address) {
	st := c.state()
	for k := 0; k < n; k++ {
		prev := c.genesis
		if len(c.bs) > 0 {
			prev = c.bs[len(c.bs)-1].Header.Hash()
		}
		h := uint64(len(c.bs) + 1)
		b := chain.Block{Header: chain.Header{ChainID: c.p.ChainID, Height: h, Prev: prev, Time: c.p.GenesisTime + int64(h)*5000, Miner: miner}}
		if err := st.ApplyBlock(c.p, pqc.DefaultPolicy(), &b); err != nil {
			c.t.Fatal(err)
		}
		b.Header.StateRoot = st.Root()
		c.bs = append(c.bs, b)
	}
}

func (c *statsChain) rpc(op string, req, resp any) error {
	if op != "p2p.blocks_after" {
		return errors.New("unexpected op " + op)
	}
	c.calls++
	q := req.(map[string]any)
	start := 0
find:
	for _, h := range q["locator"].([]chain.Hash) {
		if h == c.genesis {
			break
		}
		for i := range c.bs {
			if c.bs[i].Header.Hash() == h {
				start = i + 1
				break find
			}
		}
	}
	out := c.bs[start:min(len(c.bs), start+q["max"].(int))]
	b, _ := json.Marshal(out)
	return json.Unmarshal(b, resp)
}

func newTestSupply(t *testing.T, c *statsChain) *WithSupply {
	t.Helper()
	ws, err := NewSupply(&SRN{rpcHook: c.rpc}, c.p)
	if err != nil {
		t.Fatal(err)
	}
	return ws
}

func checkView(t *testing.T, what string, c *statsChain, v *SupplyView, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("%s: %v", what, err)
	}
	st := c.state()
	last := c.bs[len(c.bs)-1]
	if v.Height != last.Header.Height || v.Hash != last.Header.Hash() || v.Supply != st.Supply() || v.Issued != st.Issued ||
		v.IssuedFloor != st.IssuedFloor || v.Burned != st.Burned || v.Genesis != 110_000_000_000 {
		t.Fatalf("%s: view %+v, want height %d supply %d issued %d", what, v, last.Header.Height, st.Supply(), st.Issued)
	}
	if v.Supply != v.Genesis+v.Issued-v.Burned {
		t.Fatalf("%s: supply does not add up", what)
	}
	var floor uint64
	for _, b := range v.Recent {
		floor += b.Floor
	}
	if len(v.Recent) == len(c.bs) && floor != st.IssuedFloor {
		t.Fatalf("%s: per-block rewards sum to %d, ledger says %d", what, floor, st.IssuedFloor)
	}
}

func TestSupplyReplay(t *testing.T) {
	c := newStatsChain(t, 100)
	ws := newTestSupply(t, c)
	v, err := ws.Supply()
	checkView(t, "initial replay", c, v, err)
	if c.calls != 2 { // 64 + 36 blocks
		t.Fatalf("initial replay took %d calls", c.calls)
	}
	if v.Recent[0].Floor == 0 || v.Recent[0].Txs != 0 || v.Recent[0].Miner != (chain.Address{0x85}) {
		t.Fatalf("block stat %+v", v.Recent[0])
	}

	c.extend(5, chain.Address{0x85})
	ws.l.syncAt = ws.l.syncAt.Add(-statsFresh)
	v, err = ws.Supply()
	checkView(t, "extension", c, v, err)

	// A 3-block reorg: the replayed tip leaves the node's chain, so the
	// replay starts again from genesis.
	c.bs = c.bs[:102]
	c.extend(4, chain.Address{0x99})
	ws.l.syncAt = ws.l.syncAt.Add(-statsFresh)
	v, err = ws.Supply()
	checkView(t, "reorg", c, v, err)
	if v.Recent[len(v.Recent)-1].Miner != (chain.Address{0x99}) {
		t.Fatal("reorg not followed")
	}
}

func TestSupplyRejectsWrongStateRoot(t *testing.T) {
	c := newStatsChain(t, 10)
	c.bs[6].Header.StateRoot[0] ^= 1 // a node (or a params file) that disagrees with the replay
	ws := newTestSupply(t, c)
	if v, err := ws.Supply(); err == nil {
		t.Fatalf("served %+v from an inconsistent chain", v)
	}
	calls := c.calls
	if _, err := ws.Supply(); err == nil || c.calls != calls {
		t.Fatal("a failed replay was retried at once")
	}
	if ws.l.snap.Load() != nil || ws.l.st.Height != 0 {
		t.Fatal("state from a failed replay kept")
	}
}

func TestSupplyJSON(t *testing.T) {
	c := newStatsChain(t, 30)
	s := newServer(newTestSupply(t, c), nil)
	resp, m := get(t, s, "/v1/supply")
	if resp.StatusCode != 200 {
		t.Fatalf("%d %v", resp.StatusCode, m)
	}
	st := c.state()
	bs, _ := m["blocks"].([]any)
	if m["genesis"] != "1100.00000000" || m["supply_atoms"] != itoa(st.Supply()) || len(bs) != ListBlocks ||
		m["avg_block_ms"] != float64(5000) || m["avg_over_blocks"] != float64(29) || m["height"] != float64(30) {
		t.Fatalf("shape: %v", m)
	}
	b0 := bs[0].(map[string]any)
	if b0["height"] != float64(30) || b0["txs"] != float64(0) || b0["reward_atoms"] != b0["mined_atoms"] || b0["tips_atoms"] != "0" {
		t.Fatalf("block: %v", b0)
	}
	// Backends without supply statistics answer 404.
	if resp, _ := get(t, newServer(newFake(), nil), "/v1/supply"); resp.StatusCode != 404 {
		t.Fatalf("plain backend: %d", resp.StatusCode)
	}
}

func itoa(u uint64) string { b, _ := json.Marshal(u); return string(b) }
