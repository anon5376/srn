// Package pay implements both ends of an SRN hash-chain payment channel
// (spec §7): the payer releases preimages, the payee verifies each increment
// with one hash per unit and keeps the best claimable token.
package pay

import (
	"errors"
	"fmt"
	"sync"

	"srn/internal/chain"
	"srn/internal/pqc"
)

// Token is a cumulative payment: depth units into the segment starting at Base.
type Token struct {
	Cid        chain.Hash        `json:"cid"`
	Base       uint64            `json:"base"`
	Depth      uint64            `json:"depth"`
	Preimage   chain.Hash        `json:"preimage"`
	Checkpoint *chain.Checkpoint `json:"checkpoint,omitempty"`
}

func (t Token) Units() uint64 { return t.Base + t.Depth }

// Payer holds the secret chain segments.
type Payer struct {
	mu      sync.Mutex
	Cid     chain.Hash
	Unit    uint64
	Deposit uint64
	seg     *chain.HashChain
	cp      *chain.Checkpoint
	seed    []byte
	segN    uint64
	signer  pqc.Signer
	paid    uint64 // total units released
	chainID string
	open    chain.Hash
}

// Bind records the chain and open commitment that every checkpoint must carry.
func (p *Payer) Bind(chainID string, open chain.Hash) { p.chainID, p.open = chainID, open }

// NewPayer builds the first segment (base 0) for a channel about to be opened.
func NewPayer(cid chain.Hash, unit, deposit, segN uint64, seed []byte, signer pqc.Signer) *Payer {
	return &Payer{Cid: cid, Unit: unit, Deposit: deposit, seg: chain.NewHashChain(cid, 0, segN, seed), seed: seed, segN: segN, signer: signer}
}

func (p *Payer) Anchor() chain.Hash { return p.seg.Anchor() }
func (p *Payer) N() uint64          { return p.seg.N() }
func (p *Payer) Paid() uint64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.paid
}

// Pay releases k more units and returns the cumulative token.
func (p *Payer) Pay(k uint64) (Token, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.paid+k < p.paid || (p.paid+k) > p.Deposit/p.Unit+map[bool]uint64{true: 1, false: 0}[p.Deposit%p.Unit != 0] {
		return Token{}, errors.New("pay: channel deposit exhausted")
	}
	if p.paid+k > p.seg.Base+p.seg.N() {
		// new segment starting at the current total, committed by a hybrid-signed
		// checkpoint; clamped so base + n never exceeds ceil(D/u) (review M3)
		base := p.paid
		maxU := p.Deposit/p.Unit + map[bool]uint64{true: 1, false: 0}[p.Deposit%p.Unit != 0]
		n := min(p.segN, maxU-base)
		if k > n {
			return Token{}, errors.New("pay: payment larger than the remaining segment")
		}
		p.seg = chain.NewHashChain(p.Cid, base, n, append(append([]byte{}, p.seed...), byte(base), byte(base>>8), byte(base>>16), byte(base>>24)))
		cp := &chain.Checkpoint{ChainID: p.chainID, Open: p.open, Cid: p.Cid, Base: base, Anchor: p.seg.Anchor(), N: n}
		sig, err := p.signer.Sign(cp.SigningBytes())
		if err != nil {
			return Token{}, err
		}
		cp.Sig = sig
		p.cp = cp
	}
	p.paid += k
	d := p.paid - p.seg.Base
	return Token{Cid: p.Cid, Base: p.seg.Base, Depth: d, Preimage: p.seg.W[d], Checkpoint: p.cp}, nil
}

// Payee verifies tokens against the on-chain anchor.
type Payee struct {
	mu       sync.Mutex
	ChainID  string
	MaxDepth uint64 // consensus MaxCheckDepth: deeper tokens are unredeemable (A3 §3)
	Ch       chain.Channel
	PayerKey struct {
		Suite uint16
		Pub   []byte
	}
	best   Token
	has    bool
	closed bool
	// OnBest is called (under the payee lock) whenever the best token improves,
	// before the token is accepted, so the payee can persist it before
	// acknowledging service. An error rejects the token (never serve unsaved pay).
	OnBest func(Token) error
}

// Close stops the payee from accepting any further token. A payee closes before
// it claims, so the claimed token is final and nothing is served after the claim
// decision (re-review R-C5). Close is permanent.
func (p *Payee) Close() {
	p.mu.Lock()
	p.closed = true
	p.mu.Unlock()
}

func (p *Payee) Closed() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.closed
}

func NewPayee(chainID string, maxDepth uint64, ch chain.Channel, payerSuite uint16, payerPub []byte) *Payee {
	p := &Payee{ChainID: chainID, MaxDepth: maxDepth, Ch: ch}
	p.PayerKey.Suite, p.PayerKey.Pub = payerSuite, payerPub
	return p
}

// Accept verifies t and returns the number of new units it pays (relative to the best so far).
func (p *Payee) Accept(t Token) (uint64, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return 0, errors.New("pay: channel is closing (claimed or claim pending)")
	}
	if t.Cid != p.Ch.Cid {
		return 0, errors.New("pay: token for another channel")
	}
	if t.Depth > p.MaxDepth {
		return 0, errors.New("pay: token deeper than the on-chain verification cap (unredeemable)")
	}
	units := t.Base + t.Depth
	if units < t.Base || units > p.Ch.MaxUnits() {
		return 0, errors.New("pay: token exceeds deposit (or overflows)")
	}
	prev := uint64(0)
	if p.has {
		prev = p.best.Units()
	}
	if units <= prev {
		return 0, fmt.Errorf("pay: token does not increase payment (%d <= %d)", units, prev)
	}
	// Segment rules, checked on EVERY token (independent review C4/C5): the stored
	// best must always be claimable exactly as the chain checks claims.
	var anchor chain.Hash
	var n uint64
	if t.Base == 0 {
		if t.Checkpoint != nil {
			return 0, errors.New("pay: segment 0 tokens carry no checkpoint")
		}
		anchor, n = p.Ch.Anchor, p.Ch.N
	} else {
		cp := t.Checkpoint
		if cp == nil || cp.Cid != t.Cid || cp.Base != t.Base {
			return 0, errors.New("pay: missing checkpoint for segment")
		}
		if !(p.has && p.best.Checkpoint != nil && sameCheckpoint(cp, p.best.Checkpoint)) {
			if err := chain.CheckpointValid(cp, p.ChainID, &p.Ch, p.PayerKey.Suite, p.PayerKey.Pub); err != nil {
				return 0, fmt.Errorf("pay: %w", err)
			}
		}
		anchor, n = cp.Anchor, cp.N
	}
	if end := t.Base + n; end < t.Base || end > p.Ch.MaxUnits() {
		return 0, errors.New("pay: segment extends beyond the deposit")
	}
	if t.Depth > n {
		return 0, errors.New("pay: depth beyond segment length")
	}
	// Incremental verification inside the same verified segment, else full walk.
	if p.has && t.Base == p.best.Base && sameCheckpoint(t.Checkpoint, p.best.Checkpoint) {
		if chain.HCWalkRange(t.Cid, t.Base, t.Depth, p.best.Depth, t.Preimage) != p.best.Preimage {
			return 0, errors.New("pay: preimage does not extend previous token")
		}
	} else if chain.HCWalk(t.Cid, t.Base, t.Depth, t.Preimage) != anchor {
		return 0, errors.New("pay: preimage does not hash to segment anchor")
	}
	if p.OnBest != nil {
		if err := p.OnBest(t); err != nil {
			return 0, fmt.Errorf("pay: token not persisted: %w", err)
		}
	}
	p.best, p.has = t, true
	return units - prev, nil
}

func sameCheckpoint(a, b *chain.Checkpoint) bool {
	if a == nil || b == nil {
		return a == b
	}
	return string(a.SigningBytes()) == string(b.SigningBytes()) && string(a.Sig) == string(b.Sig)
}

// Value is what u units settle to on chain: min(u*unit, deposit), overflow-safe.
func (p *Payee) Value(u uint64) uint64 {
	if p.Ch.Unit != 0 && u > p.Ch.Deposit/p.Ch.Unit {
		return p.Ch.Deposit
	}
	return min(u*p.Ch.Unit, p.Ch.Deposit)
}

func (p *Payee) Best() (Token, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.best, p.has
}
