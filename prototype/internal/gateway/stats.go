package gateway

import (
	"errors"
	"fmt"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"srn/internal/chain"
	"srn/internal/pqc"
)

// Supply statistics for /v1/supply.
//
// The node's RPCs report only the total supply, not how it splits into
// genesis, issuance and burns. So the gateway keeps its own copy of the
// ledger: it fetches the pinned node's blocks (p2p.blocks_after), applies
// each one with the chain's own State.ApplyBlock, and requires the resulting
// state root to equal the root in that block's header. Every figure served is
// therefore the exact state the node's best chain commits to; a wrong params
// file or a node sending inconsistent blocks stops the replay instead of
// producing numbers.

// BlockStat is one replayed block.
type BlockStat struct {
	Height uint64
	Hash   chain.Hash
	Time   int64 // unix ms
	Miner  chain.Address
	Txs    int
	Floor  uint64 // newly minted floor issuance paid to the miner
	Tips   uint64 // sum of transaction tips paid to the miner
}

// SupplyView is the ledger totals at one block.
type SupplyView struct {
	Height       uint64
	Hash         chain.Hash
	Time         int64
	Genesis      uint64
	Issued       uint64 // IssuedFloor + IssuedSettle
	IssuedFloor  uint64
	IssuedSettle uint64
	Burned       uint64 // BurnedFees + BurnedSettle + BurnedNames
	BurnedFees   uint64
	BurnedSettle uint64
	BurnedNames  uint64
	Supply       uint64
	BaseFee      uint64
	Recent       []BlockStat // newest last, at most keepStats
	Events       []Event     // newest last, at most keepEvents (for /v1/network)
}

// Event is one transaction of a replayed block. For channel transactions From
// is the payer and To the payee; Amount is the transfer amount, the deposit of
// an open, the gross payment of a claim (units x unit, capped at the deposit)
// or the refunded deposit.
type Event struct {
	Height uint64
	Time   int64
	Kind   string // the chain tx type
	From   chain.Address
	To     chain.Address // zero for name transactions
	Amount uint64
	Units  uint64 // claims only
}

const (
	keepStats   = 120  // blocks kept for the average and the recent list
	keepEvents  = 1000 // transactions kept for /v1/network
	statsBatch  = 64   // blocks per p2p.blocks_after call (the node's cap)
	statsFresh  = 2 * time.Second
	statsBackof = 30 * time.Second // after a failed replay, before trying again
	// AvgBlocks is how many recent blocks the average block time spans.
	AvgBlocks = 100
	// ListBlocks is how many recent blocks /v1/supply lists.
	ListBlocks = 10
)

// WithSupply adds /v1/supply to an SRN backend.
type WithSupply struct {
	*SRN
	l   *ledger
	dir directory // network.go
}

// NewSupply prepares supply statistics for be on the chain p describes.
// Nothing is fetched until the first Supply call.
func NewSupply(be *SRN, p *chain.Params) (*WithSupply, error) {
	if err := p.Validate(); err != nil {
		return nil, err
	}
	l := &ledger{p: p, pol: pqc.DefaultPolicy(), call: be.call}
	if err := l.reset(); err != nil {
		return nil, err
	}
	return &WithSupply{SRN: be, l: l}, nil
}

// Supply syncs the replayed ledger with the node and returns its totals.
// While a long sync (the first replay) runs, other callers get the last
// complete snapshot, or "loading" before there is one.
func (w *WithSupply) Supply() (*SupplyView, error) { return w.l.supply() }

type ledger struct {
	p    *chain.Params
	pol  *pqc.Policy
	call func(op string, req, resp any) error

	mu      sync.Mutex // held for a sync
	st      *chain.State
	genesis chain.Hash
	tip     chain.Hash
	recent  []BlockStat
	events  []Event
	syncAt  time.Time
	failAt  time.Time
	failErr error

	snap atomic.Pointer[SupplyView]
}

var errSupplyLoading = apiErr{503, "supply statistics are still loading"}

// replayErr marks a block that could not be replayed; the ledger is then reset.
type replayErr struct{ error }

func (e replayErr) Unwrap() error { return e.error }

func (l *ledger) reset() error {
	st, err := chain.GenesisState(l.p)
	if err != nil {
		return err
	}
	l.st, l.recent, l.events = st, nil, nil
	l.genesis = chain.GenesisBlock(l.p, st).Header.Hash()
	l.tip = l.genesis
	return nil
}

func (l *ledger) supply() (*SupplyView, error) {
	if !l.mu.TryLock() {
		if v := l.snap.Load(); v != nil {
			return v, nil
		}
		return nil, errSupplyLoading
	}
	defer l.mu.Unlock()
	now := time.Now()
	if v := l.snap.Load(); v != nil && now.Sub(l.syncAt) < statsFresh {
		return v, nil
	}
	if l.failErr != nil && now.Sub(l.failAt) < statsBackof {
		return nil, l.failErr // a failed replay is not retried on every request
	}
	if err := l.sync(); err != nil {
		var bad replayErr
		if !errors.As(err, &bad) {
			return nil, err // the node did not answer: the replayed state is intact, retry next time
		}
		// A block did not apply or its state root differs: the state is
		// unusable. Start over, but not on every request.
		l.failAt, l.failErr = now, err
		if rerr := l.reset(); rerr != nil {
			return nil, rerr
		}
		l.snap.Store(nil) // never serve numbers from before a failed replay as current
		return nil, err
	}
	l.failErr = nil
	l.syncAt = now
	v := l.view()
	l.snap.Store(v)
	return v, nil
}

// sync applies the node's blocks after l.tip. If the node's best chain no
// longer contains l.tip (a reorg, or a node restarted from scratch), the
// node answers from height 1 and the replay starts again from genesis, once.
func (l *ledger) sync() error {
	restarted := false
	for round := 0; round < maxSyncRounds; round++ {
		loc := []chain.Hash{l.tip}
		if l.tip != l.genesis {
			loc = append(loc, l.genesis)
		}
		var bs []chain.Block
		if err := l.call("p2p.blocks_after", map[string]any{"locator": loc, "max": statsBatch}, &bs); err != nil {
			return err
		}
		if len(bs) == 0 {
			return nil
		}
		if len(bs) > statsBatch {
			return errors.New("gateway: node sent more blocks than asked for")
		}
		if bs[0].Header.Prev != l.tip {
			if bs[0].Header.Prev != l.genesis || restarted {
				return errors.New("gateway: node sent blocks that do not extend the replayed chain")
			}
			restarted = true
			if err := l.reset(); err != nil {
				return err
			}
		}
		for i := range bs {
			if err := l.apply(&bs[i]); err != nil {
				return replayErr{err}
			}
		}
		if len(bs) < statsBatch {
			return nil
		}
	}
	return errors.New("gateway: block replay did not finish")
}

func (l *ledger) apply(b *chain.Block) error {
	h := &b.Header
	if h.Prev != l.tip || h.Height != l.st.Height+1 {
		return fmt.Errorf("gateway: block %d does not follow the replayed tip at %d", h.Height, l.st.Height)
	}
	floor0 := l.st.IssuedFloor
	if err := l.st.ApplyBlock(l.p, l.pol, b); err != nil {
		return fmt.Errorf("gateway: replaying block %d: %w", h.Height, err)
	}
	if l.st.Root() != h.StateRoot {
		return fmt.Errorf("gateway: replayed state root differs from block %d's header (wrong params file?)", h.Height)
	}
	var tips uint64
	for _, t := range b.Txs {
		tips += t.Tip // ApplyBlock pays each valid tx's tip to the miner
	}
	l.tip = h.Hash()
	l.recent = append(l.recent, BlockStat{Height: h.Height, Hash: l.tip, Time: h.Time, Miner: h.Miner, Txs: len(b.Txs),
		Floor: l.st.IssuedFloor - floor0, Tips: tips})
	if n := len(l.recent); n > 2*keepStats {
		l.recent = append([]BlockStat(nil), l.recent[n-keepStats:]...)
	}
	for i := range b.Txs {
		l.events = append(l.events, l.event(h, b.Txs[i]))
	}
	if n := len(l.events); n > 2*keepEvents {
		l.events = append([]Event(nil), l.events[n-keepEvents:]...)
	}
	return nil
}

// event describes t after its block was applied, so a claim reads the settled channel.
func (l *ledger) event(h *chain.Header, t *chain.Tx) Event {
	e := Event{Height: h.Height, Time: h.Time, Kind: t.Type, From: t.From}
	switch t.Type {
	case chain.TxTransfer:
		if t.To != nil {
			e.To = *t.To
		}
		e.Amount = t.Amount
	case chain.TxChannelOpen:
		if t.Payee != nil {
			e.To = *t.Payee
		}
		e.Amount = t.Deposit
	case chain.TxChannelClaim, chain.TxChannelRefund:
		if t.Cid == nil {
			break
		}
		ch := l.st.Channels[*t.Cid]
		if ch == nil {
			break
		}
		e.From, e.To = ch.Payer, ch.Payee
		if t.Type == chain.TxChannelRefund {
			e.Amount = ch.Refunded
			break
		}
		e.Units, e.Amount = ch.ClaimedUnits, ch.Deposit-ch.Refunded
	}
	return e
}

func (l *ledger) view() *SupplyView {
	s := l.st
	v := &SupplyView{Height: s.Height, Hash: l.tip, Genesis: s.Genesis, Issued: s.Issued, IssuedFloor: s.IssuedFloor,
		IssuedSettle: s.IssuedRelay, Burned: s.Burned, BurnedFees: s.BurnedFees, BurnedSettle: s.BurnedSettle,
		BurnedNames: s.BurnedNames, Supply: s.Supply(), BaseFee: s.BaseFee}
	r := l.recent[max(len(l.recent)-keepStats, 0):]
	v.Recent = append([]BlockStat(nil), r...)
	v.Events = append([]Event(nil), l.events[max(len(l.events)-keepEvents, 0):]...)
	if len(r) > 0 {
		v.Time = r[len(r)-1].Time
	} else {
		v.Time = l.p.GenesisTime
	}
	return v
}

// ---------------- /v1/supply ----------------

type supplyBackend interface {
	Supply() (*SupplyView, error)
}

func atomsJSON(m map[string]any, key string, a uint64) {
	m[key+"_atoms"] = strconv.FormatUint(a, 10)
	m[key] = FormatAtoms(a)
}

func (s *Server) supply() (any, error) {
	be, ok := s.cfg.Backend.(supplyBackend)
	if !ok {
		return nil, apiErr{404, "supply statistics are not enabled on this gateway"}
	}
	v, err := be.Supply()
	if err != nil {
		return nil, err
	}
	m := map[string]any{"height": v.Height, "hash": v.Hash.String(), "time_ms": v.Time, "coin": coinJSON(), "source": s.source(),
		"method": "every block replayed with the chain's own rules; each state root checked against its header"}
	atomsJSON(m, "supply", v.Supply)
	atomsJSON(m, "genesis", v.Genesis)
	atomsJSON(m, "issued", v.Issued)
	atomsJSON(m, "issued_mining", v.IssuedFloor)
	atomsJSON(m, "issued_settlement", v.IssuedSettle)
	atomsJSON(m, "burned", v.Burned)
	atomsJSON(m, "burned_fees", v.BurnedFees)
	atomsJSON(m, "burned_settlement", v.BurnedSettle)
	atomsJSON(m, "burned_names", v.BurnedNames)
	m["base_fee_atoms"] = strconv.FormatUint(v.BaseFee, 10)
	if n := min(len(v.Recent), AvgBlocks+1); n >= 2 {
		r := v.Recent[len(v.Recent)-n:]
		m["avg_block_ms"] = (r[n-1].Time - r[0].Time) / int64(n-1)
		m["avg_over_blocks"] = n - 1
	}
	blocks := make([]map[string]any, 0, ListBlocks)
	for i := len(v.Recent) - 1; i >= 0 && len(blocks) < ListBlocks; i-- {
		b := v.Recent[i]
		e := map[string]any{"height": b.Height, "hash": b.Hash.String(), "time_ms": b.Time, "miner": b.Miner.String(), "txs": b.Txs,
			"mined_atoms": strconv.FormatUint(b.Floor, 10), "tips_atoms": strconv.FormatUint(b.Tips, 10)}
		atomsJSON(e, "reward", b.Floor+b.Tips)
		blocks = append(blocks, e)
	}
	m["blocks"] = blocks
	return m, nil
}
