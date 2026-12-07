package chain

// Light client for SRN Names v0.2 (research/names-council.md §3; acceptance
// rule from the A8 audit, astra/A8-light-client.md; spec §5c.1).
//
// The bridge keeps a header chain from a checkpoint (the genesis of its
// local params file, or headers it trusted earlier and persisted) and checks
// every header exactly as a full node does (linkage, timestamps, ASERT
// target, Cuckoo-cycle PoW). A names Merkle proof is then checked against
// the state root of one header. What decides WHICH header is the
// acceptance rule:
//
//   - Two required validators: the operator-pinned full node and a
//     separately administered full validator with a different authenticated
//     peer id. Both must serve a valid header chain, and both must name the
//     same current best tip in a reply to one fresh 256-bit challenge
//     (chain.best_tip). Extra header sources (-header-source, role:chain
//     nodes from the DHT) only add headers: if one of them shows more work
//     than the agreed tip, the bridge refuses.
//   - The agreed tip must be at most MaxTipAgeSeconds old, the name's last
//     ownership change at least Confirm (69) blocks below it, and the answer
//     must be ready within the observation deadline (ObservationDeadline,
//     an availability parameter) counted from the challenge.
//   - The chainwork-rate rule is defence in depth only: a failing rate, or
//     no trusted checkpoint old enough to measure it, refuses; a passing
//     rate never authorizes a name by itself.
//
// Everything fails closed (the bridge answers 502 "SRN: name record not
// verifiable"), including an unreadable or corrupt checkpoint file.
//
// What this gives: if at least one of the two required validators is honest,
// fully validating and on the canonical chain, an accepted answer is the
// owner in that validator's current snapshot. One dishonest required
// validator can deny service. What SPV does not give: proof that the state
// behind a header is valid (a hash-power majority could commit a forged
// state root; council §3, strongest objection), or that ownership did not
// change after the observation.

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math/big"
	"os"
	"sort"
	"sync"
	"time"

	"srn/internal/fsx"
	"srn/internal/names"
)

// Light-client parameters (council §3 table, A8 recommendation).
const (
	MaxTipAgeSeconds = 1800 // agreed tip older than this: not verifiable
	// DefaultObservationDeadline bounds the time from issuing the tip
	// challenge to using the answer. It is an availability parameter: two
	// honest validators disagree when a block lands between their replies
	// (about 4 % of lookups at 5 s and 120 s blocks, A8), and the bridge then
	// retries with a fresh challenge, up to ObservationAttempts times.
	DefaultObservationDeadline = 5 * time.Second
	ObservationAttempts        = 3
	// The chainwork-rate rule (defence in depth): over the newest trusted
	// checkpoint at least RateWindow old, with E whole target intervals
	// elapsed since it and W_a the work of one block at its target,
	//     RateDen · ΔW ≥ RateNum · max(0, E − RateSlack) · W_a
	// in integers. At 120 s blocks: 55.5 W_a after 6 hours, 325.5 W_a after
	// 24 hours.
	RateNum           = 1
	RateDen           = 2
	DefaultRateWindow = 6 * time.Hour
	DefaultRateSlack  = 69 // target intervals
	MaxLightAnchors   = 16
	maxSyncRounds     = 64
)

// observationRetryPause separates observation attempts.
var observationRetryPause = 250 * time.Millisecond

// maxLightHeaders bounds the header store (a variable for tests).
var maxLightHeaders = 1 << 20

// ExtraSyncBudget bounds how long a lookup waits for the optional Extra
// header sources, which are synced concurrently after the two required
// validators; a slow Extra source never delays the answer past it (A9-M6).
var ExtraSyncBudget = 2 * time.Second

// Light-client failures (all map to "name record not verifiable").
var (
	ErrRequiredSource     = errors.New("light: a required validator (pinned node or full validator) did not answer with a valid chain")
	ErrSameValidator      = errors.New("light: the full validator must have a different peer id from the pinned node")
	ErrTipDisagreement    = errors.New("light: the pinned node and the full validator do not agree on the current tip")
	ErrObservationExpired = errors.New("light: the tip observation passed its deadline before the answer was ready")
	ErrStaleTip           = errors.New("light: agreed tip is older than 1,800 s")
	ErrChainworkRate      = errors.New("light: chain grew at less than half the expected work rate (possible slow fork)")
	ErrRateUnavailable    = errors.New("light: chainwork-rate check unavailable: no trusted checkpoint old enough on the agreed chain")
	ErrCheckpoint         = errors.New("light: header checkpoint file unusable")
	ErrUnconfirmedName    = errors.New("light: the name's last ownership change is not yet deep enough")
	ErrNoValidProof       = errors.New("light: no source returned a valid names proof for the tip")
	ErrNamesV2Inactive    = errors.New("light: names v0.2 is not active at the tip (no names proofs)")
)

// HeaderSource is one full node the light client asks (over an SRN session
// pinned to PeerID in practice: p2p.headers_after, chain.name_proof and
// chain.best_tip).
type HeaderSource interface {
	Name() string
	// PeerID is the authenticated identity behind the source. Entries with
	// the same id are one source, whatever their addresses.
	PeerID() string
	HeadersAfter(loc []Hash, max int) ([]Header, error)
	NameProof(name string, block Hash) (*NameProof, error)
	// BestTip returns the source's own current fully validated best tip, in
	// a reply bound to challenge.
	BestTip(challenge Hash) (Header, error)
}

// LightSources are the sources of one lookup.
type LightSources struct {
	Pinned    HeaderSource   // the operator-pinned full node (required)
	Validator HeaderSource   // a separately administered full validator, different peer id (required)
	Extra     []HeaderSource // optional header sources: headers only, never a vote
}

func (s LightSources) check() error {
	switch {
	case s.Pinned == nil:
		return fmt.Errorf("%w: no pinned node configured", ErrRequiredSource)
	case s.Validator == nil:
		return fmt.Errorf("%w: no full validator configured (-validator host:port@id)", ErrRequiredSource)
	case s.Pinned.PeerID() == s.Validator.PeerID():
		return fmt.Errorf("%w (both are %s)", ErrSameValidator, s.Pinned.PeerID())
	}
	return nil
}

func (s LightSources) all() []HeaderSource {
	return append([]HeaderSource{s.Pinned, s.Validator}, s.Extra...)
}

type lhdr struct {
	h     Header
	id    Hash
	work  *big.Int
	root  bool // checkpoint: parent not stored
	extra bool // only an optional Extra source served it (evictable)
}

// LightAnchor is a persisted trusted header with its cumulative work.
type LightAnchor struct {
	Header Header `json:"header"`
	Work   string `json:"work"` // decimal
}

// LightClient verifies names against a PoW header chain.
type LightClient struct {
	P                   *Params
	Now                 func() time.Time
	StatePath           string        // anchors file ("" = memory only)
	RateWindow          time.Duration // minimum checkpoint age for the rate rule; default DefaultRateWindow
	RateSlack           uint64        // target intervals; 0 = DefaultRateSlack
	ObservationDeadline time.Duration // default DefaultObservationDeadline

	mu      sync.Mutex
	init    bool
	genesis Header
	gid     Hash
	hdrs    map[Hash]*lhdr
	best    *lhdr
	anchors []LightAnchor
	busy    map[string]bool // Extra peer ids with a sync still running
}

func (lc *LightClient) now() time.Time {
	if lc.Now != nil {
		return lc.Now()
	}
	return time.Now()
}

func (lc *LightClient) window() time.Duration {
	if lc.RateWindow > 0 {
		return lc.RateWindow
	}
	return DefaultRateWindow
}

func (lc *LightClient) slack() uint64 {
	if lc.RateSlack > 0 {
		return lc.RateSlack
	}
	return DefaultRateSlack
}

func (lc *LightClient) deadline() time.Duration {
	if lc.ObservationDeadline > 0 {
		return lc.ObservationDeadline
	}
	return DefaultObservationDeadline
}

type lightFile struct {
	Genesis Hash          `json:"genesis"`
	Anchors []LightAnchor `json:"anchors"`
}

func (lc *LightClient) setup() error {
	if lc.init {
		return nil
	}
	st, err := GenesisState(lc.P)
	if err != nil {
		return err
	}
	lc.genesis = GenesisBlock(lc.P, st).Header
	lc.gid = lc.genesis.Hash()
	g := &lhdr{h: lc.genesis, id: lc.gid, work: big.NewInt(0), root: true}
	lc.hdrs = map[Hash]*lhdr{lc.gid: g}
	lc.best = g
	lc.anchors = nil
	if lc.StatePath != "" {
		if err := lc.loadAnchors(); err != nil {
			return err
		}
	}
	lc.init = true
	return nil
}

// loadAnchors restores the persisted checkpoints. Only a missing file means
// first use; a file that cannot be read or decoded, or that belongs to
// another genesis, fails closed instead of silently restarting from genesis.
func (lc *LightClient) loadAnchors() error {
	b, err := os.ReadFile(lc.StatePath)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("%w: %w", ErrCheckpoint, err)
	}
	bad := func(format string, a ...any) error {
		return fmt.Errorf("%w: %s: %s", ErrCheckpoint, lc.StatePath, fmt.Sprintf(format, a...))
	}
	var f lightFile
	if err := json.Unmarshal(b, &f); err != nil {
		return bad("%v", err)
	}
	if f.Genesis != lc.gid {
		return bad("written for genesis %s, the params give %s", f.Genesis, lc.gid)
	}
	var prev *lhdr
	for i, a := range f.Anchors {
		w, ok := new(big.Int).SetString(a.Work, 10)
		if !ok || w.Sign() <= 0 {
			return bad("anchor %d: bad work %q", i, a.Work)
		}
		if a.Header.ChainID != lc.P.ChainID {
			return bad("anchor %d: chain id %q", i, a.Header.ChainID)
		}
		if prev != nil && (a.Header.Height <= prev.h.Height || w.Cmp(prev.work) <= 0) {
			return bad("anchor %d: height and work do not increase", i)
		}
		x := &lhdr{h: a.Header, id: a.Header.Hash(), work: w, root: true}
		lc.hdrs[x.id] = x
		lc.anchors = append(lc.anchors, a)
		if w.Cmp(lc.best.work) > 0 {
			lc.best = x
		}
		prev = x
	}
	return nil
}

// locator lists best-chain hashes (tip, tip-1, ..., then doubling steps),
// then every checkpoint, newest first.
func (lc *LightClient) locator() []Hash {
	var out []Hash
	step, x := 1, lc.best
	for x != nil && !x.root {
		out = append(out, x.id)
		if len(out) >= 8 {
			step *= 2
		}
		for i := 0; i < step && x != nil && !x.root; i++ {
			x = lc.hdrs[x.h.Prev]
		}
	}
	var roots []*lhdr
	for _, h := range lc.hdrs {
		if h.root {
			roots = append(roots, h)
		}
	}
	sort.Slice(roots, func(i, j int) bool { return roots[i].h.Height > roots[j].h.Height })
	for _, r := range roots {
		out = append(out, r.id)
	}
	if len(out) > 120 {
		out = append(out[:119], lc.gid)
	}
	return out
}

// addHeaders checks and stores headers. extra marks headers only an optional
// Extra source served: when the store is full, those not on the best chain
// and not below a required source's header are evicted, so an Extra source
// serving a long low-work side fork can never fill the store against the
// required validators (A9-M6).
func (lc *LightClient) addHeaders(hs []Header, extra bool) (int, error) {
	nowMs := lc.now().UnixMilli()
	added := 0
	for i := range hs {
		h := hs[i]
		id := h.Hash()
		if x, ok := lc.hdrs[id]; ok {
			if !extra {
				x.extra = false
			}
			continue
		}
		parent := lc.hdrs[h.Prev]
		if parent == nil {
			if h.Height <= lc.newestRootHeight() {
				continue // below a checkpoint: final for us
			}
			return added, fmt.Errorf("light: header %d has an unknown parent", h.Height)
		}
		if err := lc.P.CheckHeader(&lc.genesis, &parent.h, &h, nowMs); err != nil {
			return added, fmt.Errorf("light: header %d: %w", h.Height, err)
		}
		if len(lc.hdrs) >= maxLightHeaders {
			var protect *lhdr
			if !extra {
				protect = parent // a required source's branch stays whole
			}
			lc.evictExtra(protect)
			if len(lc.hdrs) >= maxLightHeaders {
				return added, errors.New("light: header store full")
			}
			if lc.hdrs[h.Prev] == nil { // the parent was an evicted side-fork header
				return added, fmt.Errorf("light: header %d: side fork evicted (store full)", h.Height)
			}
		}
		x := &lhdr{h: h, id: id, work: new(big.Int).Add(parent.work, Work(h.TargetInt(), lc.P.PoW.CycleLen)), extra: extra}
		lc.hdrs[id] = x
		added++
		if x.work.Cmp(lc.best.work) > 0 {
			lc.best = x
		}
	}
	return added, nil
}

// evictExtra drops every header that only Extra sources served, unless it is
// on the best chain, an ancestor of a header a required source served, or an
// ancestor of protect.
func (lc *LightClient) evictExtra(protect *lhdr) {
	keep := map[Hash]bool{}
	mark := func(x *lhdr) {
		for x != nil && !keep[x.id] {
			keep[x.id] = true
			if x.root {
				return
			}
			x = lc.hdrs[x.h.Prev]
		}
	}
	mark(lc.best)
	mark(protect)
	for _, x := range lc.hdrs {
		if !x.extra {
			mark(x)
		}
	}
	for id, x := range lc.hdrs {
		if x.extra && !keep[id] {
			delete(lc.hdrs, id)
		}
	}
}

func (lc *LightClient) newestRootHeight() uint64 {
	var m uint64
	for _, h := range lc.hdrs {
		if h.root && h.h.Height > m {
			m = h.h.Height
		}
	}
	return m
}

func (lc *LightClient) syncFrom(s HeaderSource) error {
	return lc.syncFromUntil(s, false, time.Time{})
}

// syncFromUntil syncs from s; with a deadline it starts no round after it.
func (lc *LightClient) syncFromUntil(s HeaderSource, extra bool, deadline time.Time) error {
	for round := 0; round < maxSyncRounds; round++ {
		if !deadline.IsZero() && round > 0 && time.Now().After(deadline) {
			return fmt.Errorf("%s: header sync budget spent", s.Name())
		}
		lc.mu.Lock()
		loc := lc.locator()
		lc.mu.Unlock()
		hs, err := s.HeadersAfter(loc, MaxHeadersPerCall)
		if err != nil {
			return fmt.Errorf("%s: %w", s.Name(), err)
		}
		if len(hs) > MaxHeadersPerCall {
			return fmt.Errorf("%s: too many headers", s.Name())
		}
		lc.mu.Lock()
		added, err := lc.addHeaders(hs, extra)
		lc.mu.Unlock()
		if err != nil {
			return fmt.Errorf("%s: %w", s.Name(), err)
		}
		if added == 0 || len(hs) < MaxHeadersPerCall {
			return nil
		}
	}
	return nil
}

// syncAll downloads headers from each distinct peer id once (the first
// entry for an id wins) and returns the ids that served a valid chain.
func (lc *LightClient) syncAll(srcs []HeaderSource) (map[string]bool, []error, error) {
	lc.mu.Lock()
	err := lc.setup()
	lc.mu.Unlock()
	if err != nil {
		return nil, nil, err
	}
	ok, tried := map[string]bool{}, map[string]bool{}
	var errs []error
	for _, s := range srcs {
		if s == nil || tried[s.PeerID()] {
			continue
		}
		tried[s.PeerID()] = true
		if err := lc.syncFrom(s); err != nil {
			errs = append(errs, err)
			continue
		}
		ok[s.PeerID()] = true
	}
	return ok, errs, nil
}

// syncSources syncs the two required validators, then every distinct Extra
// source concurrently, waiting at most ExtraSyncBudget for them: a tarpit
// Extra source costs a lookup that budget once, and is skipped while its
// earlier sync still runs (A9-M6). It returns the peer ids that served a
// valid chain in time.
func (lc *LightClient) syncSources(s LightSources) (map[string]bool, []error, error) {
	ok, errs, err := lc.syncAll([]HeaderSource{s.Pinned, s.Validator})
	if err != nil {
		return nil, nil, err
	}
	type res struct {
		id  string
		err error
	}
	deadline := time.Now().Add(ExtraSyncBudget)
	done := make(chan res, len(s.Extra))
	started := 0
	lc.mu.Lock()
	if lc.busy == nil {
		lc.busy = map[string]bool{}
	}
	tried := map[string]bool{s.Pinned.PeerID(): true, s.Validator.PeerID(): true}
	for _, src := range s.Extra {
		if src == nil || tried[src.PeerID()] || lc.busy[src.PeerID()] {
			continue
		}
		id := src.PeerID()
		tried[id], lc.busy[id] = true, true
		started++
		go func() {
			err := lc.syncFromUntil(src, true, deadline)
			lc.mu.Lock()
			delete(lc.busy, id)
			lc.mu.Unlock()
			done <- res{id, err}
		}()
	}
	lc.mu.Unlock()
	t := time.NewTimer(ExtraSyncBudget)
	defer t.Stop()
	for ; started > 0; started-- {
		select {
		case r := <-done:
			if r.err != nil {
				errs = append(errs, r.err)
			} else {
				ok[r.id] = true
			}
		case <-t.C:
			errs = append(errs, fmt.Errorf("%d extra header source(s) did not finish within %s", started, ExtraSyncBudget))
			return ok, errs, nil
		}
	}
	return ok, errs, nil
}

// Sync downloads headers from every source and returns how many distinct
// authenticated peer ids answered with a valid chain (a source that sends an
// invalid header does not count; two entries with one id count once). A
// checkpoint file that cannot be loaded is returned as the only error.
func (lc *LightClient) Sync(srcs []HeaderSource) (int, []error) {
	ok, errs, err := lc.syncAll(srcs)
	if err != nil {
		return 0, []error{err}
	}
	return len(ok), errs
}

// Tip returns the most-work header known.
func (lc *LightClient) Tip() Header {
	lc.mu.Lock()
	defer lc.mu.Unlock()
	if lc.best == nil {
		return Header{}
	}
	return lc.best.h
}

// ancestorAt walks back from x to height h (nil if a checkpoint is reached first).
func (lc *LightClient) ancestorAt(x *lhdr, h uint64) *lhdr {
	for x != nil && x.h.Height > h {
		if x.root {
			return nil
		}
		x = lc.hdrs[x.h.Prev]
	}
	if x != nil && x.h.Height == h {
		return x
	}
	return nil
}

// onChain reports whether c is tip or one of its ancestors. Checkpoints are
// final: once the walk from tip reaches a checkpoint, every older checkpoint
// counts as an ancestor (genesis and the persisted anchors form one trusted
// sequence), so a restart keeps the older comparison points.
func (lc *LightClient) onChain(tip, c *lhdr) bool {
	x := tip
	for x != nil && x.h.Height > c.h.Height {
		if x.root {
			return c.root
		}
		x = lc.hdrs[x.h.Prev]
	}
	return x != nil && x.id == c.id
}

// checkRate is the chainwork-rate rule, kept as DEFENCE IN DEPTH only (A8):
// the acceptance rule is the two validators' agreement. It refuses a chain
// that grew at less than RateNum/RateDen of the work expected at the
// anchor's difficulty, and refuses when no trusted checkpoint old enough is
// on the agreed chain. Passing it authorizes nothing.  Its
// parameters have not been tested against real hash-rate swings: if real
// hash power halves, bridges fail closed; A8 found no support for the
// council's 2^-20 error target at q = 25 %.
func (lc *LightClient) checkRate(tip *lhdr, now time.Time) error {
	if lc.P.TargetSpacing <= 0 {
		return fmt.Errorf("%w (target spacing %d ms)", ErrRateUnavailable, lc.P.TargetSpacing)
	}
	var cands []*lhdr
	for _, h := range lc.hdrs {
		if h.root {
			cands = append(cands, h)
		}
	}
	for _, a := range lc.anchors {
		if x := lc.hdrs[a.Header.Hash()]; x != nil && !x.root {
			cands = append(cands, x)
		}
	}
	sort.Slice(cands, func(i, j int) bool { return cands[i].h.Height > cands[j].h.Height })
	var a *lhdr
	for _, c := range cands {
		if now.Sub(time.UnixMilli(c.h.Time)) >= lc.window() && lc.onChain(tip, c) {
			a = c
			break
		}
	}
	if a == nil {
		return fmt.Errorf("%w (none of %d checkpoints is %s old and below tip %d)", ErrRateUnavailable, len(cands), lc.window(), tip.h.Height)
	}
	e := (now.UnixMilli() - a.h.Time) / lc.P.TargetSpacing // whole target intervals
	intervals := new(big.Int).Sub(big.NewInt(e), new(big.Int).SetUint64(lc.slack()))
	if intervals.Sign() <= 0 {
		return nil
	}
	have := new(big.Int).Sub(tip.work, a.work)
	lhs := new(big.Int).Mul(have, big.NewInt(RateDen))
	rhs := new(big.Int).Mul(intervals, big.NewInt(RateNum))
	rhs.Mul(rhs, Work(a.h.TargetInt(), lc.P.PoW.CycleLen))
	if lhs.Cmp(rhs) < 0 {
		return fmt.Errorf("%w: work %s since height %d (%d intervals ago), need %d/%d × %s intervals × %s", ErrChainworkRate,
			have, a.h.Height, e, RateNum, RateDen, intervals, Work(a.h.TargetInt(), lc.P.PoW.CycleLen))
	}
	return nil
}

// remember persists the header confirm blocks below the tip as an anchor.
//
// The stored anchors always form one chain ending at an ancestor of the
// agreed tip, with strictly increasing height and work, so the file written
// here is one loadAnchors accepts (A9-H2): anchors that are not ancestors of
// the new anchor (left behind by a reorg) are dropped first. Older anchors
// are frozen; only the newest one slides forward while it is less than
// RateWindow/4 newer than the frozen anchor before it, so a frozen anchor
// eventually ages past RateWindow for the rate rule. The new list is written
// durably first and kept in memory only after the write succeeded, so a
// failed write fails every retry too (A9-H1).
func (lc *LightClient) remember(tip *lhdr, confirm uint64) error {
	if tip.h.Height < confirm {
		return nil
	}
	x := lc.ancestorAt(tip, tip.h.Height-confirm)
	if x == nil || x.root {
		return nil
	}
	next := make([]LightAnchor, 0, len(lc.anchors)+1)
	for _, a := range lc.anchors {
		c := lc.hdrs[a.Header.Hash()]
		if c != nil && c.h.Height <= x.h.Height && c.work.Cmp(x.work) <= 0 && lc.onChain(x, c) {
			next = append(next, a)
		}
	}
	if n := len(next); n == 0 || next[n-1].Header.Hash() != x.id {
		a := LightAnchor{Header: x.h, Work: x.work.String()}
		if n >= 2 && time.UnixMilli(x.h.Time).Sub(time.UnixMilli(next[n-2].Header.Time)) < lc.window()/4 {
			next[n-1] = a // slide the newest anchor; next[n-2] stays frozen
		} else {
			next = append(next, a)
		}
	}
	if len(next) > MaxLightAnchors {
		next = next[len(next)-MaxLightAnchors:]
	}
	if sameAnchors(next, lc.anchors) {
		return nil
	}
	if lc.StatePath != "" {
		b, err := json.MarshalIndent(lightFile{Genesis: lc.gid, Anchors: next}, "", " ")
		if err != nil {
			return fmt.Errorf("%w: %w", ErrCheckpoint, err)
		}
		if err := fsx.WriteDurable(lc.StatePath, b); err != nil {
			return fmt.Errorf("%w: %w", ErrCheckpoint, err)
		}
	}
	lc.anchors = next
	return nil
}

func sameAnchors(a, b []LightAnchor) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Header.Hash() != b[i].Header.Hash() {
			return false
		}
	}
	return true
}

// LightName is a verified names-tree leaf at the agreed tip.
type LightName struct {
	Tip      Header
	Leaf     *NameState // nil: the name is not registered
	Sources  int        // distinct peer ids that served a valid chain
	Observed time.Time  // when the tip challenge was issued
	Deadline time.Time  // Observed + the observation deadline: do not reuse the answer after it
}

// VerifyName runs one observation (see the package comment) and retries
// with a fresh challenge, up to ObservationAttempts times, when the two
// required validators disagree or the deadline passes.
func (lc *LightClient) VerifyName(name string, s LightSources) (*LightName, error) {
	if err := s.check(); err != nil {
		return nil, err
	}
	var err error
	for i := 0; i < ObservationAttempts; i++ {
		if i > 0 {
			time.Sleep(observationRetryPause)
		}
		var v *LightName
		if v, err = lc.observe(name, s); err == nil {
			return v, nil
		}
		if !errors.Is(err, ErrTipDisagreement) && !errors.Is(err, ErrObservationExpired) {
			return nil, err
		}
	}
	return nil, err
}

func (lc *LightClient) observe(name string, s LightSources) (*LightName, error) {
	ok, errs, err := lc.syncSources(s)
	if err != nil {
		return nil, err
	}
	required := []HeaderSource{s.Pinned, s.Validator}
	for _, r := range required {
		if !ok[r.PeerID()] {
			return nil, fmt.Errorf("%w: %s (%v)", ErrRequiredSource, r.Name(), errs)
		}
	}
	var ch Hash
	if _, err := rand.Read(ch[:]); err != nil {
		return nil, err
	}
	start := lc.now()
	var tips [2]Header
	for i, r := range required {
		if tips[i], err = r.BestTip(ch); err != nil {
			return nil, fmt.Errorf("%w: %s: best tip: %v", ErrRequiredSource, r.Name(), err)
		}
	}
	id := tips[0].Hash()
	if tips[1].Hash() != id {
		return nil, fmt.Errorf("%w: %s reports %d %s, %s reports %d %s", ErrTipDisagreement,
			s.Pinned.Name(), tips[0].Height, id, s.Validator.Name(), tips[1].Height, tips[1].Hash())
	}
	lc.mu.Lock()
	x := lc.hdrs[id]
	lc.mu.Unlock()
	if x == nil { // a block landed after the sync: fetch it from the two validators
		for _, r := range required {
			if err := lc.syncFrom(r); err != nil {
				return nil, fmt.Errorf("%w: %v", ErrRequiredSource, err)
			}
		}
		lc.mu.Lock()
		x = lc.hdrs[id]
		lc.mu.Unlock()
		if x == nil {
			return nil, fmt.Errorf("%w: agreed tip %d %s is not on a valid header chain they served", ErrTipDisagreement, tips[0].Height, id)
		}
	}
	now := lc.now()
	lc.mu.Lock()
	if lc.best.work.Cmp(x.work) > 0 {
		b := lc.best.h.Height
		lc.mu.Unlock()
		return nil, fmt.Errorf("%w: a header source showed more work (height %d) than the agreed tip %d", ErrTipDisagreement, b, x.h.Height)
	}
	confirm := lc.P.NameRulesV2().Confirm
	if !lc.P.NamesV2Active(x.h.Height) {
		lc.mu.Unlock()
		return nil, ErrNamesV2Inactive // before the fork: callers fall back to v0.1 rules
	}
	if age := now.Sub(time.UnixMilli(x.h.Time)); age > MaxTipAgeSeconds*time.Second {
		lc.mu.Unlock()
		return nil, fmt.Errorf("%w (tip %d is %s old)", ErrStaleTip, x.h.Height, age.Round(time.Second))
	}
	if err := lc.checkRate(x, now); err != nil {
		lc.mu.Unlock()
		return nil, err
	}
	lc.mu.Unlock()
	var leaf *NameState
	lastErr := errors.New("no source")
	found := false
	for _, src := range s.all() {
		if src == nil {
			continue
		}
		pr, err := src.NameProof(name, x.id)
		if err != nil {
			lastErr = fmt.Errorf("%s: %w", src.Name(), err)
			continue
		}
		if pr == nil || pr.Name != name {
			lastErr = fmt.Errorf("%s: proof for another name", src.Name())
			continue
		}
		if leaf, err = pr.Verify(x.h.StateRoot); err != nil {
			lastErr = fmt.Errorf("%s: %w", src.Name(), err)
			continue
		}
		found = true
		break
	}
	if !found {
		return nil, fmt.Errorf("%w: %v", ErrNoValidProof, lastErr)
	}
	if el := lc.now().Sub(start); el > lc.deadline() {
		return nil, fmt.Errorf("%w (%s > %s)", ErrObservationExpired, el.Round(time.Millisecond), lc.deadline())
	}
	lc.mu.Lock()
	err = lc.remember(x, confirm)
	lc.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return &LightName{Tip: x.h, Leaf: leaf, Sources: len(ok), Observed: start, Deadline: start.Add(lc.deadline())}, nil
}

// NameEntry is the resolver's chain oracle in SPV mode: nil, nil for an
// unregistered name; an inactive entry for grace or released names; an
// error (fail closed) when the name's epoch changed less than Confirm
// blocks below the agreed tip or anything in VerifyName fails.
func (lc *LightClient) NameEntry(name string, s LightSources) (*names.ChainEntry, error) {
	v, err := lc.VerifyName(name, s)
	if err != nil {
		return nil, err
	}
	if v.Leaf == nil {
		return nil, nil
	}
	e, err := LeafEntry(lc.P, v.Leaf, v.Tip.Height, "spv")
	if e != nil {
		e.Deadline = v.Deadline
	}
	return e, err
}

// LeafEntry converts a verified leaf at tip height h into a resolver entry.
func LeafEntry(p *Params, l *NameState, h uint64, mode string) (*names.ChainEntry, error) {
	np := p.NameRulesV2()
	e := &names.ChainEntry{Owner: l.Owner, ChainID: p.ChainID, Active: l.StatusV2(&np, h) == NameActive, V2: true, Epoch: l.Epoch, MinSeq: l.MinSeq,
		Pending: l.Pending != nil, Height: h, Mode: mode}
	if l.Policy != nil {
		e.KeySuite, e.KeyPub = l.Policy.CurSuite, l.Policy.CurPub
	}
	if e.Active && h < satAdd(l.EpochHeight, np.Confirm) {
		return nil, fmt.Errorf("%w: epoch changed at height %d, tip %d, need %d confirmations", ErrUnconfirmedName, l.EpochHeight, h, np.Confirm)
	}
	return e, nil
}
