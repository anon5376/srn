// Package dht is a Kademlia-style discovery layer over SRN sessions.
// Node ids are root identity digests; values are signed AgentCards stored
// under SHA3-256("cap", name) keys. Storers can drop records, never forge them:
// every card is verified end to end by the reader.
package dht

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math/bits"
	"sort"
	"strings"
	"sync"
	"time"

	"srn/internal/ident"
	"srn/internal/names"
	"srn/internal/netx"
	"srn/internal/pqc"
)

const K = 8

type Key [32]byte

func (k Key) String() string { return hex.EncodeToString(k[:]) }

func CapKey(name string) Key { return Key(pqc.H("SRN-DHT", []byte("cap"), []byte(name))) }

func dist(a, b [32]byte) (d [32]byte) {
	for i := range a {
		d[i] = a[i] ^ b[i]
	}
	return
}

func less(a, b [32]byte) bool {
	for i := range a {
		if a[i] != b[i] {
			return a[i] < b[i]
		}
	}
	return false
}

func bucketOf(self, other [32]byte) int {
	d := dist(self, other)
	for i, x := range d {
		if x != 0 {
			return i*8 + bits.LeadingZeros8(x)
		}
	}
	return 255
}

type Node struct {
	Me   *ident.Session
	Card *ident.AgentCard
	Pol  *pqc.Policy
	Obs  netx.WireObserver
	Log  func(typ string, data any)
	// EndpointFilter, if set, vets every contact endpoint before it is
	// dialed and returns the address to dial (the crawler refuses private
	// addresses with web.PublicEndpoint). An error skips the contact.
	EndpointFilter func(endpoint string) (string, error)

	mu      sync.Mutex
	buckets [256][]*ident.AgentCard
	store   map[Key]map[string]*ident.AgentCard // key -> author id -> card
	nbytes  int                                 // total serialized name bytes, protected by mu
	nstore  map[Key]storedName                  // NameKey(name, key id) -> highest-seq record
}

func New(me *ident.Session, card *ident.AgentCard, obs netx.WireObserver) *Node {
	return &Node{Me: me, Card: card, Pol: pqc.DefaultPolicy(), Obs: obs, store: map[Key]map[string]*ident.AgentCard{}, nstore: map[Key]storedName{}}
}

func now() uint64 { return uint64(time.Now().Unix()) }

// AddContact verifies a card and inserts it into the routing table.
// DHT resource caps (memory DoS).
const (
	MaxRecords       = 10000 // total stored records per node
	MaxKeysPerAuthor = 18    // role + node id + up to 16 capabilities
	MaxCapsPerCard   = 16
)

var ErrPuzzle = errors.New("dht: node-ID puzzle not solved")

// CallTimeout bounds every DHT RPC (a silent peer cannot hang lookups, review H6).
var CallTimeout = 3 * time.Second

// MaxCardBytes bounds a card's serialized size (review H10).
const MaxCardBytes = 256 << 10 // real agent cards carry 3 hybrid signatures (~150 KB as JSON)

// MaxValueBytes bounds the cards one dht.find_value reply carries. With the K
// "closer" cards (<= K*MaxCardBytes) the reply stays far below netx's 16 MiB
// line cap, so padded records cannot make a key unreadable (review R-H6).
const MaxValueBytes = 4 << 20

// Alpha is the number of DHT peers queried concurrently in one lookup round.
const Alpha = 3

func cardTooBig(c *ident.AgentCard) bool {
	b, err := json.Marshal(c)
	return err != nil || len(b) > MaxCardBytes
}

func (n *Node) AddContact(c *ident.AgentCard) error {
	if !c.IDPuzzleOK() {
		return ErrPuzzle
	}
	if cardTooBig(c) {
		return errors.New("dht: card too large")
	}
	cert, err := c.Verify(now(), n.Pol)
	if err != nil {
		return err
	}
	id := cert.ID()
	if id == n.Me.ID() {
		return nil
	}
	if strings.HasPrefix(c.Endpoint, "relay:") || c.Endpoint == "nat-pending" {
		return nil // not directly dialable: keep out of the routing table (records still stored)
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	b := bucketOf(n.Me.ID(), id)
	for i, x := range n.buckets[b] {
		xc, _ := ident.DecodeCert(x.Cert)
		if xc.ID() == id {
			if c.Seq >= x.Seq {
				n.buckets[b][i] = c
			}
			return nil
		}
	}
	if len(n.buckets[b]) < K {
		n.buckets[b] = append(n.buckets[b], c)
	} // full bucket: keep old contacts (Kademlia's preference for long-lived nodes)
	return nil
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

func (n *Node) closest(target [32]byte, k int) []*ident.AgentCard {
	n.mu.Lock()
	var all []*ident.AgentCard
	t := now()
	for i, b := range n.buckets {
		// Drop contacts whose signed card, session certificate or operator
		// binding has expired: they must not be advertised to other nodes or
		// used for routing (Astra A8 DHT, A9-H6).
		live := b[:0]
		for _, c := range b {
			if c != nil && c.ValidUntil() > t {
				live = append(live, c)
			}
		}
		for j := len(live); j < len(b); j++ {
			b[j] = nil
		}
		n.buckets[i] = live
		all = append(all, live...)
	}
	n.mu.Unlock()
	sort.Slice(all, func(i, j int) bool {
		return less(dist(cardID(all[i]), target), dist(cardID(all[j]), target))
	})
	if len(all) > k {
		all = all[:k]
	}
	return all
}

// Handle serves dht.* RPC ops.
func (n *Node) Handle(peer *ident.SessionCert, op string, body json.RawMessage) (any, error) {
	switch op {
	case "dht.ping":
		var c ident.AgentCard
		if json.Unmarshal(body, &c) == nil && c.Cert != nil {
			if id := cardID(&c); id == (ident.ID{}) || id != peer.ID() {
				return nil, errors.New("dht: ping card is not the caller's")
			}
			n.AddContact(&c)
		}
		return n.Card, nil
	case "dht.find_node":
		req, err := netx.Decode[struct{ Target Key }](body)
		if err != nil {
			return nil, err
		}
		return n.closest(req.Target, K), nil
	case "dht.store":
		req, err := netx.Decode[struct {
			Key  Key
			Card *ident.AgentCard
		}](body)
		if err != nil {
			return nil, err
		}
		if req.Card == nil {
			return nil, errors.New("dht: missing card")
		}
		if !req.Card.IDPuzzleOK() {
			return nil, ErrPuzzle
		}
		if len(req.Card.Capabilities) > MaxCapsPerCard {
			return nil, errors.New("dht: too many capabilities")
		}
		if cardTooBig(req.Card) {
			return nil, errors.New("dht: card too large")
		}
		cert, err := req.Card.Verify(now(), n.Pol)
		if err != nil {
			return nil, err
		}
		if !cardHasCap(req.Card, req.Key) {
			return nil, errors.New("dht: card does not advertise that key")
		}
		n.mu.Lock()
		// purge expired records first, so stale entries never hold capacity (review H10)
		for k, m := range n.store {
			for a, c := range m {
				if c.ValidUntil() <= now() {
					delete(m, a)
				}
			}
			if len(m) == 0 {
				delete(n.store, k)
			}
		}
		total, author := 0, 0
		for _, m := range n.store {
			total += len(m)
			if _, ok := m[cert.ID().String()]; ok {
				author++
			}
		}
		if _, exists := n.store[req.Key][cert.ID().String()]; !exists && (total >= MaxRecords || author >= MaxKeysPerAuthor) {
			n.mu.Unlock()
			return nil, errors.New("dht: store full")
		}
		m := n.store[req.Key]
		if m == nil {
			m = map[string]*ident.AgentCard{}
			n.store[req.Key] = m
		}
		if old, ok := m[cert.ID().String()]; !ok || req.Card.Seq >= old.Seq {
			m[cert.ID().String()] = req.Card
		}
		n.mu.Unlock()
		return "ok", nil
	case "dht.find_value":
		req, err := netx.Decode[struct{ Key Key }](body)
		if err != nil {
			return nil, err
		}
		n.mu.Lock()
		type sized struct {
			c *ident.AgentCard
			n int
		}
		var cand []sized
		for _, c := range n.store[req.Key] {
			if c.ValidUntil() > now() {
				b, _ := json.Marshal(c)
				cand = append(cand, sized{c, len(b)})
			}
		}
		n.mu.Unlock()
		// Smallest cards first under a byte budget: padding a record only pushes
		// the padder's own records out of the reply (review R-H6).
		sort.Slice(cand, func(i, j int) bool { return cand[i].n < cand[j].n })
		var vals []*ident.AgentCard
		budget := MaxValueBytes
		for _, x := range cand {
			if x.n > budget {
				break
			}
			budget -= x.n
			vals = append(vals, x.c)
		}
		return map[string]any{"values": vals, "closer": n.closest(req.Key, K)}, nil
	case "dht.store_name":
		req, err := netx.Decode[struct {
			Key    Key
			Record *names.Record
		}](body)
		if err != nil {
			return nil, err
		}
		return n.storeName(req.Key, req.Record)
	case "dht.find_name":
		req, err := netx.Decode[struct{ Key Key }](body)
		if err != nil {
			return nil, err
		}
		return map[string]any{"record": n.localName(req.Key), "closer": n.closest(req.Key, K)}, nil
	}
	return nil, errors.New("dht: unknown op")
}

// MaxNameRecords bounds stored name records per node (memory DoS).
const MaxNameRecords = 10000
const MaxNameStoreBytes = 256 << 20

// Keep the exact bytes charged to the budget. Callers cannot mutate a stored
// record through the value they published or a local lookup result.
type storedName struct {
	data   []byte
	epoch  uint64
	seq    uint64
	expiry uint64
}

func (n *Node) localName(k Key) *names.Record {
	n.mu.Lock()
	stored := n.nstore[k]
	n.mu.Unlock()
	if stored.expiry <= now() {
		return nil
	}
	var rec names.Record
	if json.Unmarshal(stored.data, &rec) != nil || rec.FreshV2(now()) != nil {
		return nil
	}
	return &rec
}

// nameRecordOK runs the storer-side and reader-side checks of a name record
// found under key k: format and size caps, the key slot belongs to the
// record's own signing key and name, and the signature. Ownership on chain is
// checked by the resolver (names.Resolver), which knows the chain.
func (n *Node) nameRecordOK(k Key, r *names.Record) error {
	if err := r.CheckFormat(now(), n.Pol); err != nil {
		return err
	}
	if Key(names.NameKey(r.Name, r.SlotKeyID())) != k {
		return errors.New("dht: name record does not belong under that key")
	}
	return r.Verify(now(), n.Pol)
}

func (n *Node) storeName(k Key, r *names.Record) (any, error) {
	if r == nil {
		return nil, errors.New("dht: missing record")
	}
	if err := r.CheckFormat(now(), n.Pol); err != nil {
		return nil, err
	}
	if Key(names.NameKey(r.Name, r.SlotKeyID())) != k {
		return nil, errors.New("dht: name record does not belong under that key")
	}
	data, err := json.Marshal(r)
	if err != nil {
		return nil, err
	}
	// A live slot already authenticated these exact bytes.
	n.mu.Lock()
	old := n.nstore[k]
	n.mu.Unlock()
	if old.expiry > now() && !newerRecord(r, old) {
		if bytes.Equal(data, old.data) {
			return "ok", nil
		}
		return nil, errors.New("dht: name record (epoch, seq) not above the stored one")
	}
	if err := r.Verify(now(), n.Pol); err != nil {
		return nil, err
	}
	expiry := r.ServeUntil()
	n.mu.Lock()
	defer n.mu.Unlock()
	at := now()
	if expiry <= at {
		return nil, errors.New("dht: name record or credential expired")
	}
	for key, x := range n.nstore {
		if x.expiry <= at {
			n.nbytes -= len(x.data)
			delete(n.nstore, key)
		}
	}
	cur, exists := n.nstore[k]
	if exists && !newerRecord(r, cur) { // raced with another store
		if bytes.Equal(data, cur.data) {
			return "ok", nil
		}
		return nil, errors.New("dht: name record (epoch, seq) not above the stored one")
	}
	total := n.nbytes - len(cur.data) + len(data)
	if total > MaxNameStoreBytes || !exists && len(n.nstore) >= MaxNameRecords {
		return nil, errors.New("dht: store full")
	}
	n.nbytes = total
	n.nstore[k] = storedName{data: data, epoch: r.Epoch, seq: r.Seq, expiry: expiry}
	return "ok", nil
}

// newerRecord orders records under one key by (epoch, seq): a new epoch
// (recovery-key rotation or re-registration with the same owner key) starts
// its seq again from the epoch's MinSeq, so a lower seq at a higher epoch is
// newer, and no seq at an older epoch can block it (A9-M3).
func newerRecord(r *names.Record, old storedName) bool {
	if r.Epoch != old.epoch {
		return r.Epoch > old.epoch
	}
	return r.Seq > old.seq
}

// PublishName stores a name record locally and at the K closest nodes to its
// key; it returns the number of remote nodes that accepted it, and the local
// store's error (a record this node would not store is not published).
func (n *Node) PublishName(r *names.Record) (int, error) {
	k := Key(names.NameKey(r.Name, r.SlotKeyID()))
	if _, err := n.storeName(k, r); err != nil {
		return 0, err
	}
	n.lookup(context.Background(), k, false)
	stored := 0
	for _, c := range n.closest(k, K) {
		if n.call(c, "dht.store_name", map[string]any{"Key": k, "Record": r}, nil) == nil {
			stored++
		}
	}
	return stored, nil
}

// FindName returns the verified-by-signature records stored under a name key
// (local store included). Chain ownership is not checked here.
func (n *Node) FindName(k [32]byte) []*names.Record {
	return n.FindNameContext(context.Background(), k)
}

func (n *Node) FindNameContext(ctx context.Context, k [32]byte) []*names.Record {
	var mu sync.Mutex
	found := map[string]*names.Record{}
	add := func(r *names.Record, from string) {
		if r == nil {
			return
		}
		if err := n.nameRecordOK(Key(k), r); err != nil {
			if n.Log != nil {
				n.Log("dht_rejected_name_record", map[string]any{"from": from, "reason": err.Error()})
			}
			return
		}
		mu.Lock()
		found[string(r.Sig)] = r
		mu.Unlock()
	}
	add(n.localName(Key(k)), "local")
	n.rounds(ctx, k, func(c *ident.AgentCard) []*ident.AgentCard {
		var r struct {
			Record *names.Record      `json:"record"`
			Closer []*ident.AgentCard `json:"closer"`
		}
		if err := n.callContext(ctx, c, "dht.find_name", map[string]any{"Key": Key(k)}, &r); err != nil {
			return nil
		}
		add(r.Record, cardID(c).String())
		return r.Closer
	})
	out := make([]*names.Record, 0, len(found))
	for _, r := range found {
		out = append(out, r)
	}
	return out
}

// NodeKey is the DHT key under which a node's card is found by its identity
// (resolves srn://<id> addresses without a host hint).
func NodeKey(id ident.ID) Key { return CapKey("node:" + id.String()) }

// ReservedCapName reports whether a capability name lies in a namespace the DHT
// derives from the card itself ("role:<Role>", "node:<own id>"). A capability may
// not claim such a name: otherwise any card could be stored under another node's
// NodeKey or under role:chain / role:relay (review R-H6).
func ReservedCapName(name string) bool {
	return strings.HasPrefix(name, "role:") || strings.HasPrefix(name, "node:")
}

// cardHasCap reports whether card c may be stored and returned under key k.
// Checked on store and again by every reader, so records planted on old nodes
// are dropped too.
func cardHasCap(c *ident.AgentCard, k Key) bool {
	if CapKey("role:"+c.Role) == k || NodeKey(cardID(c)) == k {
		return true
	}
	for _, cp := range c.Capabilities {
		if !ReservedCapName(cp.Name) && CapKey(cp.Name) == k {
			return true
		}
	}
	return false
}

// call runs one DHT RPC with CallTimeout as the end-to-end budget: TCP connect,
// SRN handshake and the RPC itself (review R-H9: a handshake tarpit used to get
// netx.Dial's 20 s on top of CallTimeout).
func (n *Node) call(c *ident.AgentCard, op string, req, resp any) error {
	return n.callContext(context.Background(), c, op, req, resp)
}

func (n *Node) callContext(ctx context.Context, c *ident.AgentCard, op string, req, resp any) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	id := cardID(c)
	start := time.Now()
	ep := c.Endpoint
	if n.EndpointFilter != nil {
		var err error
		if ep, err = n.EndpointFilter(ep); err != nil {
			return err
		}
	}
	tc, err := netx.DialContext(ctx, ep, n.Me, &id, n.Obs, CallTimeout)
	if err != nil {
		return err
	}
	defer tc.Close()
	left := CallTimeout - time.Since(start)
	if left <= 0 {
		return errors.New("dht: call timeout")
	}
	cl := &netx.Client{C: tc}
	return cl.CallTimeout(op, req, resp, left)
}

// Bootstrap pings a known node (by card) and then looks up our own id.
func (n *Node) Bootstrap(seed *ident.AgentCard) error {
	if err := n.AddContact(seed); err != nil {
		return err
	}
	var back ident.AgentCard
	if err := n.call(seed, "dht.ping", n.Card, &back); err != nil {
		return err
	}
	n.lookup(context.Background(), n.Me.ID(), false)
	return nil
}

// lookup runs an iterative Kademlia lookup; with value=true it returns cards found at key.
// Each round queries the unseen closest peers Alpha at a time, so a round costs
// about ceil(K/Alpha) * CallTimeout even when every peer is a tarpit (review R-H9).
func (n *Node) lookup(ctx context.Context, target [32]byte, value bool) []*ident.AgentCard {
	var fmu sync.Mutex
	found := map[ident.ID]*ident.AgentCard{}
	query := func(c *ident.AgentCard) {
		id := cardID(c)
		var closer []*ident.AgentCard
		if value {
			var r struct {
				Values []*ident.AgentCard `json:"values"`
				Closer []*ident.AgentCard `json:"closer"`
			}
			if err := n.callContext(ctx, c, "dht.find_value", map[string]any{"Key": Key(target)}, &r); err != nil {
				return
			}
			for _, v := range r.Values {
				if v == nil || !v.IDPuzzleOK() || cardTooBig(v) {
					continue
				}
				if cert, err := v.Verify(now(), n.Pol); err == nil && cardHasCap(v, Key(target)) {
					fmu.Lock()
					if old, ok := found[cert.ID()]; !ok || v.Seq > old.Seq {
						found[cert.ID()] = v
					}
					fmu.Unlock()
				} else if n.Log != nil {
					n.Log("dht_rejected_record", map[string]any{"from": id.String(), "reason": errString(err)})
				}
			}
			closer = r.Closer
		} else {
			if err := n.callContext(ctx, c, "dht.find_node", map[string]any{"Target": Key(target)}, &closer); err != nil {
				return
			}
		}
		for _, cc := range closer {
			if cc != nil {
				n.AddContact(cc)
			}
		}
	}
	n.rounds(ctx, target, func(c *ident.AgentCard) []*ident.AgentCard { query(c); return nil })
	var out []*ident.AgentCard
	for _, c := range found {
		out = append(out, c)
	}
	return out
}

// rounds runs the iterative lookup schedule toward target: each round queries
// the unseen closest known peers, Alpha at a time; query returns the "closer"
// cards a peer sent, which join the routing table.
func (n *Node) rounds(ctx context.Context, target [32]byte, query func(c *ident.AgentCard) []*ident.AgentCard) {
	seen := map[ident.ID]bool{}
	for round := 0; round < 8 && ctx.Err() == nil; round++ {
		var batch []*ident.AgentCard
		for _, c := range n.closest(target, K) {
			if id := cardID(c); !seen[id] {
				seen[id] = true
				batch = append(batch, c)
			}
		}
		if len(batch) == 0 {
			break
		}
		var wg sync.WaitGroup
		sem := make(chan struct{}, Alpha)
		for _, c := range batch {
			select {
			case <-ctx.Done():
				wg.Wait()
				return
			case sem <- struct{}{}:
			}
			wg.Add(1)
			go func() {
				defer func() { <-sem; wg.Done() }()
				for _, cc := range query(c) {
					if cc != nil {
						n.AddContact(cc)
					}
				}
			}()
		}
		wg.Wait()
	}
}

func errString(err error) string {
	if err == nil {
		return "card does not advertise key"
	}
	return err.Error()
}

// Publish stores our card at the K closest nodes to each capability key (and locally).
func (n *Node) Publish() int {
	keys := []Key{CapKey("role:" + n.Card.Role), NodeKey(cardID(n.Card))}
	for _, c := range n.Card.Capabilities {
		if !ReservedCapName(c.Name) { // never accepted by storers
			keys = append(keys, CapKey(c.Name))
		}
	}
	stored := 0
	for _, k := range keys {
		n.Handle(n.Me.Cert, "dht.store", mustJSON(map[string]any{"Key": k, "Card": n.Card}))
		n.lookup(context.Background(), k, false)
		for _, c := range n.closest(k, K) {
			if n.call(c, "dht.store", map[string]any{"Key": k, "Card": n.Card}, nil) == nil {
				stored++
			}
		}
	}
	return stored
}

// FindCap returns verified cards advertising capability name.
func (n *Node) FindCap(name string) []*ident.AgentCard {
	return n.FindCapContext(context.Background(), name)
}

func (n *Node) FindCapContext(ctx context.Context, name string) []*ident.AgentCard {
	return n.lookup(ctx, CapKey(name), true)
}

func mustJSON(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}
