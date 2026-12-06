package chain

import (
	"crypto/rand"
	"errors"
	"fmt"
	"math/big"
	"sync"
	"time"

	"srn/internal/pqc"
)

// Chain stores all known blocks, the post-state of each, and follows the
// heaviest (most cumulative work) valid chain. Reorgs switch the tip to the
// stored post-state of the new best block.
type Chain struct {
	P      *Params
	Policy *pqc.Policy

	mu      sync.RWMutex
	blocks  map[Hash]*Block
	states  map[Hash]*State
	work    map[Hash]*big.Int
	tip     Hash
	ties    uint64 // equal-work tips seen at the current best work (uniform tie-break)
	byH     []Hash // best chain by height
	mempool map[Hash]*Tx
	genesis Hash
	gHdr    Header       // immutable genesis header (read without the lock by NextTarget)
	posByH  map[Hash]int // best-chain height by hash
	// OnBlock is called (without lock) after the tip changes.
	// Install it with SetOnBlock/ChainOnBlock once the chain is shared.
	OnBlock func(b *Block, reorgDepth int)
	// OnAccept is called (without lock) for every newly stored valid block,
	// on any branch (persistence and gossip hook). Install with SetOnAccept.
	OnAccept func(b *Block)
}

// SetOnBlock installs the tip-change hook under the chain lock (AddBlock reads
// it under the same lock; re-review R-M2).
func (c *Chain) SetOnBlock(f func(b *Block, reorgDepth int)) {
	c.mu.Lock()
	c.OnBlock = f
	c.mu.Unlock()
}

// ChainOnBlock atomically adds f in front of the current tip-change hook.
func (c *Chain) ChainOnBlock(f func(b *Block, reorgDepth int)) {
	c.mu.Lock()
	defer c.mu.Unlock()
	prev := c.OnBlock
	c.OnBlock = func(b *Block, d int) {
		f(b, d)
		if prev != nil {
			prev(b, d)
		}
	}
}

// SetOnAccept installs the block-accepted hook under the chain lock.
func (c *Chain) SetOnAccept(f func(b *Block)) {
	c.mu.Lock()
	c.OnAccept = f
	c.mu.Unlock()
}

func GenesisBlock(p *Params, st *State) *Block {
	h := Header{ChainID: p.ChainID, Height: 0, TxRoot: TxRoot(nil), StateRoot: st.Root(), Time: p.GenesisTime, Target: p.InitialTarget}
	return &Block{Header: h}
}

func New(p *Params) (*Chain, error) {
	if p == nil {
		return nil, errors.New("params: missing")
	}
	if err := p.Validate(); err != nil {
		return nil, err
	}
	st, err := GenesisState(p)
	if err != nil {
		return nil, err
	}
	g := GenesisBlock(p, st)
	id := g.Header.Hash()
	c := &Chain{P: p, Policy: pqc.DefaultPolicy(), blocks: map[Hash]*Block{id: g}, states: map[Hash]*State{id: st},
		work: map[Hash]*big.Int{id: big.NewInt(0)}, tip: id, ties: 1, byH: []Hash{id}, mempool: map[Hash]*Tx{}, genesis: id}
	c.gHdr = g.Header
	c.posByH = map[Hash]int{id: 0}
	return c, nil
}

// NextTarget is integer ASERT (aserti3-2d adapted, Astra A2 §3): for a child of
// the block at height i with timestamp t_i, delta = t_i - t_0 - i*spacing and
// A_next = clamp(A_1 * 2^(delta/halflife)) with a cubic approximation of the
// fractional power. A = target + 1 is the acceptance count. Pure integer
// arithmetic, so every platform computes the same target.
func (c *Chain) NextTarget(parent *Header) *big.Int { return c.P.NextTarget(&c.gHdr, parent) }

// NextTarget is the ASERT target for a child of parent on the chain whose
// genesis header is g (light clients use it without a Chain).
func (p *Params) NextTarget(g, parent *Header) *big.Int {
	return ASERT(g.TargetInt(), parent.Time-g.Time-int64(parent.Height)*p.TargetSpacing, p.ASERTHalfLife)
}

// ASERT returns the next target given the anchor target and schedule error delta (ms).
func ASERT(anchorTarget *big.Int, delta, halfLife int64) *big.Int {
	const R = 65536
	A1 := new(big.Int).Add(anchorTarget, big.NewInt(1))
	b := new(big.Int).Quo(new(big.Int).Mul(big.NewInt(R), big.NewInt(delta)), big.NewInt(halfLife)) // trunc toward 0
	k := new(big.Int).Div(b, big.NewInt(R))                                                         // floor
	if b.Sign() < 0 && new(big.Int).Mod(b, big.NewInt(R)).Sign() != 0 {
		// big.Int.Div is Euclidean: already floor for positive divisor
	}
	f := new(big.Int).Sub(b, new(big.Int).Mul(k, big.NewInt(R))).Int64() // 0 <= f < R
	poly := new(big.Int).Mul(big.NewInt(195766423245049), big.NewInt(f))
	poly.Add(poly, new(big.Int).Mul(big.NewInt(971821376), big.NewInt(f*f)))
	poly.Add(poly, new(big.Int).Mul(big.NewInt(5127), big.NewInt(f*f*f)))
	poly.Add(poly, new(big.Int).Lsh(big.NewInt(1), 47))
	poly.Rsh(poly, 48)
	F := poly.Add(poly, big.NewInt(R))
	maxA := new(big.Int).Lsh(big.NewInt(1), 256)
	A := new(big.Int).Mul(A1, F)
	kk := k.Int64()
	switch {
	case kk > 300:
		A = new(big.Int).Set(maxA)
	case kk < -300:
		A = big.NewInt(1)
	case kk >= 0:
		A.Lsh(A, uint(kk))
		A.Quo(A, big.NewInt(R))
	default:
		A.Quo(A, new(big.Int).Lsh(big.NewInt(R), uint(-kk)))
	}
	if A.Cmp(maxA) > 0 {
		A = maxA
	}
	if A.Sign() < 1 {
		A = big.NewInt(1)
	}
	return A.Sub(A, big.NewInt(1))
}

func (c *Chain) Tip() (*Block, *State) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.blocks[c.tip], c.states[c.tip]
}

// StateAtDepth returns the post-state of the best-chain block confs-1 below
// the tip (confs <= 1: the tip; deeper than genesis: genesis).
func (c *Chain) StateAtDepth(confs uint64) *State {
	c.mu.RLock()
	defer c.mu.RUnlock()
	i := uint64(len(c.byH) - 1)
	if confs > 1 {
		if confs-1 > i {
			i = 0
		} else {
			i -= confs - 1
		}
	}
	return c.states[c.byH[i]]
}

func (c *Chain) Height() uint64 {
	b, _ := c.Tip()
	return b.Header.Height
}

func (c *Chain) BlockAt(h uint64) *Block {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if h >= uint64(len(c.byH)) {
		return nil
	}
	return c.blocks[c.byH[h]]
}

// BestChain returns copies of the best chain's blocks from genesis.
func (c *Chain) BestChain() []*Block {
	c.mu.RLock()
	defer c.mu.RUnlock()
	out := make([]*Block, len(c.byH))
	for i, h := range c.byH {
		out[i] = c.blocks[h]
	}
	return out
}

// TxConfirmations returns (height included, confirmations) on the best chain, or ok=false.
func (c *Chain) TxConfirmations(id Hash) (uint64, uint64, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	for h := len(c.byH) - 1; h >= 0; h-- {
		for _, t := range c.blocks[c.byH[h]].Txs {
			if t.ID() == id {
				return uint64(h), uint64(len(c.byH) - h), true
			}
		}
	}
	return 0, 0, false
}

// CheckHeader checks a header against its parent on the chain with genesis
// header g: chain id, linkage, increasing timestamp not beyond the future
// limit at nowMs, the ASERT target, and the PoW. Full nodes and light
// clients run exactly this.
func (p *Params) CheckHeader(g, parent, h *Header, nowMs int64) error {
	if h.ChainID != p.ChainID {
		return errors.New("block: wrong chain id")
	}
	if h.Height != parent.Height+1 || h.Prev != parent.Hash() {
		return errors.New("block: bad linkage")
	}
	if h.Time <= parent.Time {
		return errors.New("block: timestamp not increasing")
	}
	if h.Time > nowMs+p.MaxFutureMs() {
		return errors.New("block: timestamp too far in future")
	}
	want := p.NextTarget(g, parent)
	if h.TargetInt().Cmp(want) != 0 {
		return fmt.Errorf("block: wrong target")
	}
	// PoW first (cheap to verify, costly to fake), then the block body.
	ph := h.PoWHeaderHash()
	if err := p.PoW.VerifyCycle(ph, h.Nonce, h.Cycle); err != nil {
		return err
	}
	if PoWHash(ph, h.Nonce, h.Cycle).Cmp(want) > 0 {
		return errors.New("block: pow hash above target")
	}
	return nil
}

// ValidateHeader checks linkage, timestamp, target and PoW.
func (c *Chain) validateHeader(b *Block, parent *Block) error {
	h := &b.Header
	if err := c.P.CheckHeader(&c.gHdr, &parent.Header, h, time.Now().UnixMilli()); err != nil {
		return err
	}
	for _, t := range b.Txs {
		if t == nil {
			return errors.New("block: nil transaction")
		}
	}
	if h.TxRoot != TxRoot(b.Txs) {
		return errors.New("block: tx root mismatch")
	}
	return nil
}

// AddBlock validates b fully (header, PoW, every tx, state root) and updates the best chain.
func (c *Chain) AddBlock(b *Block) error {
	c.mu.Lock()
	id := b.Header.Hash()
	if _, ok := c.blocks[id]; ok {
		c.mu.Unlock()
		return nil
	}
	parent, ok := c.blocks[b.Header.Prev]
	if !ok {
		c.mu.Unlock()
		return errors.New("block: unknown parent")
	}
	if err := c.validateHeader(b, parent); err != nil {
		c.mu.Unlock()
		return err
	}
	st := c.states[b.Header.Prev].Clone()
	if err := st.ApplyBlock(c.P, c.Policy, b); err != nil {
		c.mu.Unlock()
		return err
	}
	if st.Root() != b.Header.StateRoot {
		c.mu.Unlock()
		return errors.New("block: state root mismatch")
	}
	w := new(big.Int).Add(c.work[b.Header.Prev], Work(b.Header.TargetInt(), c.P.PoW.CycleLen))
	c.blocks[id], c.states[id], c.work[id] = b, st, w
	reorg := -1
	cmp := w.Cmp(c.work[c.tip])
	// Heaviest chain; equal-work tips are chosen uniformly (A2 §3): the k-th
	// tip seen at the current best work replaces the tip with probability 1/k
	// (reservoir sampling), so k tips each end up with probability 1/k. A fixed
	// 1/2 gave 1/4, 1/4, 1/2 for three tips (Astra A8 PoW).
	switchTip := false
	switch {
	case cmp > 0:
		c.ties, switchTip = 1, true
	case cmp == 0:
		c.ties++
		switchTip = randBelow(c.ties) == 0
	}
	if switchTip {
		// Walk only the new suffix. A normal extension finds the old tip
		// immediately, regardless of chain height.
		suffix := []Hash{id}
		ancestor := b.Header.Prev
		for {
			if _, ok := c.posByH[ancestor]; ok {
				break
			}
			suffix = append(suffix, ancestor)
			ancestor = c.blocks[ancestor].Header.Prev
		}
		common := c.posByH[ancestor] + 1
		reorg = len(c.byH) - common
		// Transactions of abandoned blocks go back to the mempool; those of
		// newly connected blocks leave it.
		for _, h := range c.byH[common:] {
			delete(c.posByH, h)
			for _, t := range c.blocks[h].Txs {
				if len(c.mempool) < MaxMempool {
					c.mempool[t.ID()] = t
				}
			}
		}
		c.byH = c.byH[:common]
		for i := len(suffix) - 1; i >= 0; i-- {
			h := suffix[i]
			c.posByH[h] = len(c.byH)
			c.byH = append(c.byH, h)
			for _, t := range c.blocks[h].Txs {
				delete(c.mempool, t.ID())
			}
		}
		c.tip = id
	}
	cb, acc := c.OnBlock, c.OnAccept
	c.mu.Unlock()
	if reorg >= 0 {
		c.pruneMempool()
	}
	if acc != nil {
		acc(b)
	}
	if reorg >= 0 && cb != nil {
		cb(b, reorg)
	}
	return nil
}

// pruneMempool drops pending txs that are no longer valid on the current tip
// (e.g. nonce already used by a block). Signature checks hit the verify cache.
func (c *Chain) pruneMempool() {
	_, st := c.Tip()
	tmp := st.Clone()
	tmp.AdvanceTo(c.P, st.Height+1)
	_, _, rest := c.applyPending(tmp, 0)
	var bad []Hash
	for _, t := range rest {
		bad = append(bad, t.ID())
	}
	c.mu.Lock()
	for _, id := range bad {
		delete(c.mempool, id)
	}
	c.mu.Unlock()
}

// applyPending applies pending txs to work until a fixed point: a tx may depend
// on another sender's pending tx, so one ordered pass is not enough (review M1,
// re-review R-M3). maxBytes > 0 caps the total size of applied txs. Returns the
// state with every applicable tx applied, the applied txs in order, and the rest.
func (c *Chain) applyPending(work *State, maxBytes uint64) (*State, []*Tx, []*Tx) {
	var applied []*Tx
	var size uint64
	rest := c.pendingOrdered()
	for progress := true; progress && len(rest) > 0; {
		progress = false
		var next []*Tx
		for _, t := range rest {
			if maxBytes > 0 && size+t.Size() > maxBytes {
				continue
			}
			trial := work.Clone()
			if _, err := trial.ApplyTx(c.P, c.Policy, t); err != nil {
				next = append(next, t)
				continue
			}
			work, progress = trial, true
			applied = append(applied, t)
			size += t.Size()
		}
		rest = next
	}
	return work, applied, rest
}

// MaxFutureMs is the future-timestamp tolerance: min(2 min, half-life/4), so a
// miner cannot collapse difficulty by stamping blocks far ahead (review M2).
func (c *Chain) MaxFutureMs() int64 { return c.P.MaxFutureMs() }

// MaxFutureMs is the future-timestamp tolerance of these params.
func (p *Params) MaxFutureMs() int64 { return min(int64(2*60*1000), p.ASERTHalfLife/4) }

// Has reports whether a block is stored (any branch).
func (c *Chain) Has(id Hash) bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	_, ok := c.blocks[id]
	return ok
}

// Get returns a stored block (any branch).
func (c *Chain) Get(id Hash) *Block {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.blocks[id]
}

// Locator lists best-chain hashes at heights tip, tip-1, tip-2, tip-4, ... genesis.
func (c *Chain) Locator() []Hash {
	c.mu.RLock()
	defer c.mu.RUnlock()
	var out []Hash
	step := 1
	for h := len(c.byH) - 1; h > 0; h -= step {
		out = append(out, c.byH[h])
		if len(out) >= 8 {
			step *= 2
		}
	}
	return append(out, c.genesis)
}

// BlocksAfter returns up to max best-chain blocks following the first locator
// hash that is on our best chain (the common ancestor).
func (c *Chain) BlocksAfter(loc []Hash, max int) []*Block {
	c.mu.RLock()
	defer c.mu.RUnlock()
	start := 1 // never resend genesis
	for _, h := range loc {
		if i, ok := c.posByH[h]; ok && i < len(c.byH) && c.byH[i] == h {
			start = i + 1
			break
		}
	}
	var out []*Block
	budget := 0
	for i := start; i < len(c.byH) && len(out) < max; i++ {
		b := c.blocks[c.byH[i]]
		sz := 512
		for _, t := range b.Txs {
			sz += int(t.Size())*2 + 256 // JSON + base64 overhead estimate
		}
		if len(out) > 0 && budget+sz > MaxSyncBytes {
			break // always at least one block; keep responses under the RPC line cap
		}
		budget += sz
		out = append(out, b)
	}
	return out
}

// MaxHeadersPerCall bounds a headers_after answer.
const MaxHeadersPerCall = 2000

// HeadersAfter is BlocksAfter for headers only (light clients).
func (c *Chain) HeadersAfter(loc []Hash, max int) []Header {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if max <= 0 || max > MaxHeadersPerCall {
		max = MaxHeadersPerCall
	}
	start := 1
	for _, h := range loc {
		if i, ok := c.posByH[h]; ok && i < len(c.byH) && c.byH[i] == h {
			start = i + 1
			break
		}
	}
	var out []Header
	for i := start; i < len(c.byH) && len(out) < max; i++ {
		out = append(out, c.blocks[c.byH[i]].Header)
	}
	return out
}

// StateOf returns the stored post-state of a block (any branch), or nil.
func (c *Chain) StateOf(id Hash) *State {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.states[id]
}

// Genesis returns the genesis header.
func (c *Chain) Genesis() Header { return c.gHdr }

// HasTx reports whether a tx is pending in the mempool.
func (c *Chain) HasTx(id Hash) bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	_, ok := c.mempool[id]
	return ok
}

// MaxSyncBytes bounds a blocks_after response (the RPC line cap is 16 MiB).
var MaxSyncBytes = 8 << 20 // var so tests can lower it

// Mempool returns pending txs (for gossip to new peers).
func (c *Chain) Mempool() []*Tx { return c.pendingOrdered() }

// ErrTxIncluded reports that the exact transaction (same txid) is already in
// the best chain. A wallet resubmitting after a lost reply treats it as success
// (A7 Medium 1); gossip must not re-flood it.
var ErrTxIncluded = errors.New("tx: already included in the best chain")

// SubmitTx checks a tx against the tip state and adds it to the mempool. A tx
// already on the best chain returns ErrTxIncluded instead of the validation
// error its replay would give (spent nonce, registered key).
func (c *Chain) SubmitTx(t *Tx) error {
	c.mu.RLock()
	_, pending := c.mempool[t.ID()]
	c.mu.RUnlock()
	if pending {
		return nil // idempotent: gossip re-delivers the same tx
	}
	_, st := c.Tip()
	tmp := st.Clone()
	tmp.AdvanceTo(c.P, st.Height+1)
	// Every applicable pending tx goes first (fixed point over cross-sender
	// dependencies, re-review R-M3), so a chained follow-up tx sees its funding.
	tmp, _, _ = c.applyPending(tmp, 0)
	if _, err := tmp.ApplyTx(c.P, c.Policy, t); err != nil {
		// Only a spent nonce can mean "already included": the chain scan runs
		// for replays, not for every invalid tx a peer gossips.
		if a := st.Accounts[t.From]; a != nil && t.Nonce < a.Nonce {
			if _, _, in := c.TxConfirmations(t.ID()); in {
				return ErrTxIncluded
			}
		}
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.mempool) >= MaxMempool {
		return errors.New("mempool full")
	}
	c.mempool[t.ID()] = t
	return nil
}

// MaxMempool bounds pending transactions (memory and re-validation cost).
const MaxMempool = 4096

func (c *Chain) pendingOrdered() []*Tx {
	c.mu.RLock()
	defer c.mu.RUnlock()
	var out []*Tx
	for _, t := range c.mempool {
		out = append(out, t)
	}
	// nonce order within sender; stable by (from, nonce)
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && (string(out[j].From[:]) < string(out[j-1].From[:]) || (out[j].From == out[j-1].From && out[j].Nonce < out[j-1].Nonce)); j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}

// BuildTemplate assembles a block on the tip with valid mempool txs, stamped
// max(now, parent+1). When the parent sits at the future-timestamp limit,
// parent+1 would fail our own validateHeader, so BuildTemplate first sleeps
// until the wall clock admits it (re-review R-M4); node.Miner does that wait
// stop-aware before calling here, so the sleep is only a backstop.
func (c *Chain) BuildTemplate(miner Address, now int64) *Block {
	parent, st := c.Tip()
	if d := c.TemplateReady(parent.Header.Time+1, time.Now().UnixMilli()); d > 0 {
		time.Sleep(d)
	}
	work := st.Clone()
	work.AdvanceTo(c.P, parent.Header.Height+1)
	_, txs, _ := c.applyPending(work, c.P.MaxBlockBytes)
	if now <= parent.Header.Time {
		now = parent.Header.Time + 1
	}
	b := &Block{Header: Header{ChainID: c.P.ChainID, Height: parent.Header.Height + 1, Prev: parent.Header.Hash(), TxRoot: TxRoot(txs),
		Time: now, Target: c.NextTarget(&parent.Header).Text(16), Miner: miner}, Txs: txs}
	final := st.Clone()
	if err := final.ApplyBlock(c.P, c.Policy, b); err != nil {
		// Never crash on mempool content: fall back to an empty block.
		b.Txs, b.Header.TxRoot = nil, TxRoot(nil)
		final = st.Clone()
		if err2 := final.ApplyBlock(c.P, c.Policy, b); err2 != nil {
			b.Header.StateRoot = Hash{}
			return b
		}
	}
	b.Header.StateRoot = final.Root()
	return b
}

// TemplateReady reports how long to wait (0 = now) until a block stamped t
// passes the future-timestamp check at wall-clock time now (ms).
func (c *Chain) TemplateReady(t, now int64) time.Duration {
	if lag := t - (now + c.MaxFutureMs()); lag > 0 {
		return time.Duration(lag) * time.Millisecond
	}
	return 0
}

// Mine searches nonces for the template until a solution is found or stop() returns true.
func (c *Chain) Mine(b *Block, startNonce uint64, stop func() bool) bool {
	ph := b.Header.PoWHeaderHash()
	target := b.Header.TargetInt()
	for n := startNonce; ; n++ {
		if n%16 == 0 && stop() {
			return false
		}
		for _, cyc := range c.P.PoW.FindCycles(ph, n) {
			if PoWHash(ph, n, cyc).Cmp(target) <= 0 {
				b.Header.Nonce, b.Header.Cycle = n, cyc
				return true
			}
		}
	}
}

// Replay independently re-validates a sequence of blocks from genesis (used by verify-log).
func Replay(p *Params, blocks []*Block) (*State, error) {
	c, err := New(p)
	if err != nil {
		return nil, err
	}
	// A damaged archive can decode to nil entries: reject them, never panic (A7 Low 1).
	for i, b := range blocks {
		if b == nil {
			return nil, fmt.Errorf("replay: block entry %d is null", i)
		}
	}
	if len(blocks) == 0 || blocks[0].Header.Hash() != c.genesis {
		return nil, errors.New("replay: genesis mismatch")
	}
	for _, b := range blocks[1:] {
		if err := c.AddBlock(b); err != nil {
			return nil, fmt.Errorf("replay: block %d: %w", b.Header.Height, err)
		}
	}
	_, st := c.Tip()
	return st, nil
}

// randBelow returns a uniform integer in [0, n) from crypto/rand (n ≥ 1).
func randBelow(n uint64) uint64 {
	v, err := rand.Int(rand.Reader, new(big.Int).SetUint64(n))
	if err != nil {
		panic("chain: crypto/rand failed: " + err.Error())
	}
	return v.Uint64()
}
