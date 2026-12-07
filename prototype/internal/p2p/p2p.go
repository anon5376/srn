// Package p2p turns single chain nodes into a network: full nodes find each
// other through the DHT (role:chain), flood new blocks and transactions over
// SRN sessions, and catch up with locator-based sync (late joiners, unknown
// parents, partition heals). Every received block and tx is fully validated
// by chain.AddBlock / SubmitTx before it is stored or forwarded.
package p2p

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"

	"srn/internal/chain"
	"srn/internal/ident"
	"srn/internal/netx"
)

const (
	MaxFails     = 3
	SyncBatch    = 64
	MaxPush      = 512 // longest own branch pushed to a peer that cannot pull it
	MaxPending   = 128 // txs per p2p.pending reply
	MaxPeers     = 16
	callTimeout  = 20 * time.Second
	refreshEvery = 4 * time.Second
)

// Peer eviction cooldowns (review R-H8): an evicted peer is not re-added from
// the DHT until its cooldown ends, so dead or misbehaving cards cannot refill the
// peer slots on every refresh.
var (
	DialCooldown = 30 * time.Second // unreachable or repeatedly failing peer
	BanTime      = 2 * time.Minute  // protocol violation (bad sync batch, fake tip)
	RotateAfter  = 2 * time.Minute  // full peer set: the least useful peer idle this long makes room
)

type Node struct {
	C       *chain.Chain
	Context context.Context
	session func() *ident.Session
	Obs     netx.WireObserver
	Log     func(string, any)
	Peers   func() []*ident.AgentCard // candidate full nodes (DHT lookup)

	mu      sync.Mutex
	clients map[ident.ID]*netx.Client
	cards   map[ident.ID]*ident.AgentCard
	syncing map[ident.ID]bool
	pushing map[ident.ID]bool
	fails   map[ident.ID]int // consecutive transport failures; evict at MaxFails (review H7)
	strikes map[ident.ID]int // sync misbehaviour not cleared by a working session (R-H8)
	banned  map[ident.ID]time.Time
	useful  map[ident.ID]time.Time // added, or last delivered a new block
	rotated time.Time              // last rotation (at most one per RotateAfter)
}

func New(c *chain.Chain, me *ident.Session, obs netx.WireObserver, log func(string, any), peers func() []*ident.AgentCard) *Node {
	return NewWithSession(c, func() *ident.Session { return me }, obs, log, peers)
}

func NewWithSession(c *chain.Chain, current func() *ident.Session, obs netx.WireObserver, log func(string, any), peers func() []*ident.AgentCard) *Node {
	return &Node{C: c, session: current, Obs: obs, Log: log, Peers: peers,
		clients: map[ident.ID]*netx.Client{}, cards: map[ident.ID]*ident.AgentCard{}, syncing: map[ident.ID]bool{}, pushing: map[ident.ID]bool{}, fails: map[ident.ID]int{},
		strikes: map[ident.ID]int{}, banned: map[ident.ID]time.Time{}, useful: map[ident.ID]time.Time{}}
}

// evictLocked drops peer id and keeps it out for d (caller holds n.mu).
func (n *Node) evictLocked(id ident.ID, reason string, d time.Duration) {
	if cl := n.clients[id]; cl != nil {
		cl.C.Close()
		delete(n.clients, id)
	}
	_, had := n.cards[id]
	delete(n.cards, id)
	delete(n.fails, id)
	delete(n.strikes, id)
	delete(n.useful, id)
	n.banned[id] = time.Now().Add(d)
	if had {
		n.log("peer_evicted", map[string]any{"peer": id.String(), "reason": reason, "cooldown_s": int(d.Seconds())})
	}
}

// misbehaved evicts and bans a peer that broke the sync protocol.
func (n *Node) misbehaved(id ident.ID, reason string) {
	n.mu.Lock()
	n.evictLocked(id, reason, BanTime)
	n.mu.Unlock()
}

// strike counts a softer offence (fake tip, error replies); MaxFails strikes ban.
func (n *Node) strike(id ident.ID, reason string) {
	n.mu.Lock()
	if _, ok := n.cards[id]; ok {
		if n.strikes[id]++; n.strikes[id] >= MaxFails {
			n.evictLocked(id, reason, BanTime)
		}
	}
	n.mu.Unlock()
}

// madeProgress records that peer id delivered a new block.
func (n *Node) madeProgress(id ident.ID) {
	n.mu.Lock()
	if _, ok := n.cards[id]; ok {
		n.useful[id] = time.Now()
		delete(n.strikes, id)
	}
	n.mu.Unlock()
}

func cardID(c *ident.AgentCard) ident.ID {
	if c == nil {
		return ident.ID{}
	}
	cert, err := ident.DecodeCert(c.Cert)
	if err != nil {
		return ident.ID{}
	}
	return cert.ID()
}

func (n *Node) log(t string, d any) {
	if n.Log != nil {
		n.Log(t, d)
	}
}

// client returns a cached session to peer id, dialling (pinned) if needed.
func (n *Node) client(id ident.ID) (*netx.Client, error) {
	n.mu.Lock()
	if cl, ok := n.clients[id]; ok {
		n.mu.Unlock()
		return cl, nil
	}
	card, ok := n.cards[id]
	n.mu.Unlock()
	if !ok {
		return nil, errors.New("p2p: unknown peer")
	}
	ctx := n.Context
	if ctx == nil {
		ctx = context.Background()
	}
	tc, err := netx.DialContext(ctx, card.Endpoint, n.session(), &id, n.Obs, callTimeout)
	if err != nil {
		return nil, err
	}
	// Install only if nothing changed while we dialled (A7 Medium 5): another
	// caller may have installed its own client (keep that one, the only one
	// eviction tracks), or the peer may have been evicted or re-carded.
	n.mu.Lock()
	defer n.mu.Unlock()
	if cl, ok := n.clients[id]; ok {
		tc.Close()
		return cl, nil
	}
	if cur, ok := n.cards[id]; !ok || cur.Endpoint != card.Endpoint {
		tc.Close()
		return nil, errPeerChanged
	}
	cl := &netx.Client{C: tc}
	n.clients[id] = cl
	return cl, nil
}

// errPeerChanged: the peer was evicted or re-carded during our dial. It is a
// local race, not the peer's fault.
var errPeerChanged = errors.New("p2p: peer changed during dial")

func (n *Node) call(id ident.ID, op string, req, resp any) error {
	cl, err := n.client(id)
	if errors.Is(err, errPeerChanged) {
		return err
	}
	if err != nil {
		// Unreachable peer: evict at once, so dead cards cannot hold the peer slots
		// (review H7), and keep it out for a cooldown so it cannot be re-added on
		// the next refresh (review R-H8).
		n.mu.Lock()
		n.evictLocked(id, "dial", DialCooldown)
		n.mu.Unlock()
		return err
	}
	done := make(chan error, 1)
	go func() { done <- cl.Call(op, req, resp) }()
	select {
	case err = <-done:
	case <-time.After(callTimeout):
		err = errors.New("p2p: call timeout")
		cl.C.Close()
	}
	if err != nil && !isRemote(err) {
		n.mu.Lock()
		if n.clients[id] == cl {
			delete(n.clients, id)
		}
		n.fails[id]++
		if n.fails[id] >= MaxFails {
			n.evictLocked(id, "transport", DialCooldown)
		}
		n.mu.Unlock()
		cl.C.Close()
	} else if err == nil {
		n.mu.Lock()
		delete(n.fails, id)
		n.mu.Unlock()
	}
	return err
}

// isRemote: an error string returned by the peer's handler (session still fine).
func isRemote(err error) bool {
	var re *netx.RemoteError
	return errors.As(err, &re)
}

// refresh updates the peer set from the DHT. Peers in cooldown are skipped. When
// the set is full and the DHT offers a peer we do not have, the peer that has
// gone longest without delivering a block (at least RotateAfter) is rotated out,
// so valid-but-useless peers cannot hold every slot either (review R-H8).
func (n *Node) refresh() {
	if n.Peers == nil {
		return
	}
	me := n.session().ID()
	now := time.Now()
	unix := uint64(now.Unix())
	n.mu.Lock()
	for id, until := range n.banned {
		if now.After(until) {
			delete(n.banned, id)
		}
	}
	// A peer whose card, session certificate or operator binding expired is
	// dropped; a renewed card brings it back (A9-H6).
	for id, c := range n.cards {
		if c.ValidUntil() <= unix {
			n.evictLocked(id, "card expired", 0)
		}
	}
	n.mu.Unlock()
	for _, c := range n.Peers() {
		id := cardID(c)
		if id == me || id == (ident.ID{}) || strings.HasPrefix(c.Endpoint, "relay:") || c.Endpoint == "nat-pending" || c.ValidUntil() <= unix {
			continue
		}
		n.mu.Lock()
		if _, ok := n.banned[id]; ok {
			n.mu.Unlock()
			continue
		}
		if _, ok := n.cards[id]; !ok && len(n.cards) >= MaxPeers && now.Sub(n.rotated) >= RotateAfter {
			var worst ident.ID
			var oldest time.Time
			for pid := range n.cards {
				if t := n.useful[pid]; oldest.IsZero() || t.Before(oldest) {
					worst, oldest = pid, t
				}
			}
			if now.Sub(oldest) >= RotateAfter {
				n.evictLocked(worst, "rotate", DialCooldown)
				n.rotated = now
			}
		}
		if old, ok := n.cards[id]; ok && c.Seq > old.Seq {
			n.cards[id] = c // newer card (e.g. new endpoint)
			if cl := n.clients[id]; cl != nil && old.Endpoint != c.Endpoint {
				cl.C.Close()
				delete(n.clients, id)
			}
		}
		if _, ok := n.cards[id]; !ok && len(n.cards) < MaxPeers {
			n.cards[id] = c
			n.useful[id] = now
			n.mu.Unlock()
			n.log("peer_added", map[string]any{"peer": id.String(), "endpoint": c.Endpoint})
			continue
		}
		n.mu.Unlock()
	}
}

func (n *Node) peerIDs() []ident.ID {
	n.mu.Lock()
	defer n.mu.Unlock()
	out := make([]ident.ID, 0, len(n.cards))
	for id := range n.cards {
		out = append(out, id)
	}
	return out
}

// Run refreshes peers and syncs periodically until stop() returns true.
func (n *Node) Run(stop func() bool) {
	for !stop() {
		n.refresh()
		for _, id := range n.peerIDs() {
			go func(id ident.ID) { n.SyncFrom(id); n.pullPending(id) }(id)
		}
		for i := 0; i < 20 && !stop(); i++ {
			time.Sleep(refreshEvery / 20)
		}
	}
}

// InitialSync pulls the chain from every known full node, synchronously. A joiner
// must call it before it starts mining: mining on genesis while the chain downloads
// yields nearly free blocks (ASERT has eased the target since genesis time) and
// floods the peers with a long fork. SyncFrom stops at the tip the peer advertised
// when it began, and a long download leaves that tip far behind, so passes repeat
// until one brings nothing new.
//
// It reports whether synchronization was observed to succeed: in the final
// pass at least one peer answered p2p.tip and we hold the tip it advertised.
// Empty discovery, failed tip queries and partial downloads return false, and
// the caller must not start mining (A7 Medium 3).
func (n *Node) InitialSync() bool {
	for pass := 0; pass < 32; pass++ {
		before, _ := n.C.Tip()
		n.refresh()
		caughtUp := false
		for _, id := range n.peerIDs() {
			if n.syncFrom(id) {
				caughtUp = true
			}
		}
		if after, _ := n.C.Tip(); after.Header.Hash() == before.Header.Hash() {
			return caughtUp
		}
	}
	return false
}

// Broadcast floods a newly accepted block to all peers. Peers that already
// have it return immediately, so flooding terminates.
func (n *Node) Broadcast(b *chain.Block) {
	for _, id := range n.peerIDs() {
		go func(id ident.ID) {
			if err := n.call(id, "p2p.block", b, nil); err != nil && isRemote(err) && err.Error() == "unknown parent" {
				n.SyncFrom(id)
				n.pushBranch(id)
			}
		}(id)
	}
}

// BroadcastTx floods a newly admitted transaction.
func (n *Node) BroadcastTx(t *chain.Tx) {
	for _, id := range n.peerIDs() {
		go n.call(id, "p2p.tx", t, nil)
	}
}

// pushBranch sends peer id the blocks of our best branch that it lacks, oldest
// first. The peer answered "unknown parent" and would pull them with SyncFrom, but
// it cannot dial a node behind NAT, so without this a NAT miner's branch never
// reaches it once the two diverge by more than one block. Binary search over our
// last MaxPush blocks finds the oldest one the peer lacks: pushing a block whose
// parent it lacks fails cheaply, and every push that succeeds is a block it needed.
func (n *Node) pushBranch(id ident.ID) {
	n.mu.Lock()
	if n.pushing[id] {
		n.mu.Unlock()
		return
	}
	n.pushing[id] = true
	n.mu.Unlock()
	defer func() { n.mu.Lock(); delete(n.pushing, id); n.mu.Unlock() }()

	tip, _ := n.C.Tip()
	var anc []*chain.Block // anc[0] = tip, anc[i+1] = parent of anc[i]
	for b := tip; b != nil && b.Header.Height > 0 && len(anc) < MaxPush; b = n.C.Get(b.Header.Prev) {
		anc = append(anc, b)
	}
	push := func(b *chain.Block) (string, error) {
		var r string
		err := n.call(id, "p2p.block", b, &r)
		return r, err
	}
	// Invariant: pushing anc[i] fails with "unknown parent" for i < lo; anc[hi] is known
	// to the peer (hi = len(anc) means "older than our window").
	lo, hi := 0, len(anc)
	for lo < hi {
		mid := (lo + hi) / 2
		r, err := push(anc[mid])
		switch {
		case err == nil && r == "known":
			hi = mid
		case err == nil: // accepted: anc[mid] was the oldest block the peer lacked
			lo, hi = mid, mid
		case isRemote(err) && err.Error() == "unknown parent":
			lo = mid + 1
		default:
			return // transport error or rejected block
		}
	}
	if lo >= len(anc) {
		return // fork older than MaxPush blocks
	}
	sent := 0
	for i := lo; i >= 0; i-- {
		if r, err := push(anc[i]); err != nil {
			return
		} else if r == "ok" {
			sent++
		}
	}
	if sent > 0 {
		n.log("branch_pushed", map[string]any{"peer": id.String(), "blocks": sent, "height": tip.Header.Height})
	}
}

// pullPending fetches a peer's pending transactions into our mempool. Peers
// broadcast txs only by dialing card endpoints, so a node behind NAT (a home
// miner) never receives them; pulling them on each refresh lets it mine them.
// A peer running older code answers "unknown op", which is ignored.
func (n *Node) pullPending(id ident.ID) {
	var txs []*chain.Tx
	if err := n.call(id, "p2p.pending", nil, &txs); err != nil {
		return
	}
	if len(txs) > MaxPending {
		n.misbehaved(id, "oversized pending reply")
		return
	}
	for _, t := range txs {
		if t == nil || n.C.HasTx(t.ID()) {
			continue
		}
		if err := n.C.SubmitTx(t); errors.Is(err, chain.ErrBadSignature) {
			n.misbehaved(id, "bad tx signature")
			return
		}
	}
}

type tipInfo struct {
	Height uint64     `json:"height"`
	Hash   chain.Hash `json:"hash"`
}

// SyncFrom pulls blocks after our locator from peer id until caught up.
func (n *Node) SyncFrom(id ident.ID) { n.syncFrom(id) }

// syncFrom is SyncFrom; it reports whether the peer answered p2p.tip and we
// hold that tip afterwards (false if a sync with id was already running).
func (n *Node) syncFrom(id ident.ID) (caughtUp bool) {
	n.mu.Lock()
	if n.syncing[id] {
		n.mu.Unlock()
		return false
	}
	n.syncing[id] = true
	n.mu.Unlock()
	defer func() { n.mu.Lock(); delete(n.syncing, id); n.mu.Unlock() }()
	var tip tipInfo
	if err := n.call(id, "p2p.tip", nil, &tip); err != nil {
		if isRemote(err) {
			n.strike(id, "tip error")
		}
		return false
	}
	if n.C.Has(tip.Hash) {
		return true
	}
	got := 0
	transportFailed := false
	defer func() {
		caughtUp = n.C.Has(tip.Hash)
		if got > 0 {
			n.madeProgress(id)
		} else if !caughtUp && !transportFailed {
			// Advertised a tip we lack but delivered nothing new (review R-H8).
			// A transport failure is not a contradictory reply: call() already
			// counted it toward a DialCooldown eviction (A7 Medium 4).
			n.strike(id, "no progress toward advertised tip")
		}
	}()
	var cursor []chain.Hash // last block received from this peer: lets us walk a side branch
	for round := 0; round < 10000; round++ {
		var blocks []*chain.Block
		loc := append(append([]chain.Hash{}, cursor...), n.C.Locator()...)
		if len(loc) > 128 {
			loc = loc[:128]
		}
		if err := n.call(id, "p2p.blocks_after", map[string]any{"locator": loc, "max": SyncBatch}, &blocks); err != nil || len(blocks) == 0 {
			transportFailed = err != nil && !isRemote(err)
			break
		}
		if len(blocks) > SyncBatch {
			n.log("sync_reject", map[string]any{"peer": id.String(), "error": "oversized batch"})
			n.misbehaved(id, "oversized batch")
			return false
		}
		for _, b := range blocks {
			if b == nil {
				n.log("sync_reject", map[string]any{"peer": id.String(), "error": "nil block"})
				n.misbehaved(id, "nil block")
				return false
			}
		}
		cursor = []chain.Hash{blocks[len(blocks)-1].Header.Hash()}
		progress := false
		for _, b := range blocks {
			if n.C.Has(b.Header.Hash()) {
				continue
			}
			if err := n.C.AddBlock(b); err != nil {
				n.log("sync_reject", map[string]any{"peer": id.String(), "height": b.Header.Height, "error": err.Error()})
				n.misbehaved(id, "invalid block")
				return false
			}
			got++
			progress = true
		}
		if n.C.Has(tip.Hash) || !progress { // no new block in a full batch: stop (review H4)
			break
		}
	}
	if got > 0 {
		h := n.C.Height()
		n.log("synced", map[string]any{"peer": id.String(), "blocks": got, "height": h})
	}
	return // caughtUp is set by the deferred check
}

// Handle serves p2p.* ops.
func (n *Node) Handle(peer *ident.SessionCert, op string, body json.RawMessage) (any, error) {
	switch op {
	case "p2p.block":
		var b chain.Block
		if err := json.Unmarshal(body, &b); err != nil {
			return nil, err
		}
		if n.C.Has(b.Header.Hash()) {
			return "known", nil
		}
		if !n.C.Has(b.Header.Prev) {
			n.mu.Lock()
			_, known := n.cards[peer.ID()]
			n.mu.Unlock()
			if known {
				go n.SyncFrom(peer.ID())
			}
			return nil, errors.New("unknown parent")
		}
		if err := n.C.AddBlock(&b); err != nil {
			return nil, err
		}
		n.madeProgress(peer.ID())
		return "ok", nil
	case "p2p.tx":
		var t chain.Tx
		if err := json.Unmarshal(body, &t); err != nil {
			return nil, err
		}
		if n.C.HasTx(t.ID()) {
			return "known", nil
		}
		if err := n.C.SubmitTx(&t); err != nil {
			if errors.Is(err, chain.ErrBadSignature) {
				return nil, netx.ErrDropSession
			}
			return nil, err
		}
		n.BroadcastTx(&t)
		return "ok", nil
	case "p2p.pending":
		txs := n.C.Mempool()
		if len(txs) > MaxPending {
			txs = txs[:MaxPending]
		}
		return txs, nil
	case "p2p.tip":
		b, _ := n.C.Tip()
		return tipInfo{b.Header.Height, b.Header.Hash()}, nil
	case "p2p.blocks_after":
		var req struct {
			Locator []chain.Hash `json:"locator"`
			Max     int          `json:"max"`
		}
		if err := json.Unmarshal(body, &req); err != nil {
			return nil, err
		}
		if req.Max <= 0 || req.Max > SyncBatch {
			req.Max = SyncBatch
		}
		if len(req.Locator) > 128 {
			return nil, errors.New("locator too long")
		}
		return n.C.BlocksAfter(req.Locator, req.Max), nil
	case "p2p.headers_after":
		// Light clients (names v0.2 bridges) follow the header chain only.
		var req struct {
			Locator []chain.Hash `json:"locator"`
			Max     int          `json:"max"`
		}
		if err := json.Unmarshal(body, &req); err != nil {
			return nil, err
		}
		if len(req.Locator) > 128 {
			return nil, errors.New("locator too long")
		}
		return n.C.HeadersAfter(req.Locator, req.Max), nil
	}
	return nil, errors.New("p2p: unknown op")
}
