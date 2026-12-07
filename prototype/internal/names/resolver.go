package names

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
	"sync"
	"time"

	"srn/internal/fsx"
	"srn/internal/ident"
	"srn/internal/pqc"
)

// Resolution errors classified by the bridge.
var (
	ErrNotFound     = errors.New("names: name not found")
	ErrUnverifiable = errors.New("names: name record not verifiable")
	ErrLookupFailed = errors.New("names: directory lookup failed")
	// ErrNoRecord wraps ErrNotFound when the name is active on chain but
	// no record was found in the DHT: possibly only for now.
	ErrNoRecord = errors.New("no record published")
)

// Resolution is a verified name -> server binding.
type Resolution struct {
	Owner     [32]byte `json:"-"`
	Height    uint64   `json:"-"`
	Name      string
	Tier      string
	URN       string
	ServerID  ident.ID
	Endpoints []string
	Seq       uint64
	// Verified is true only when the top-level name is active on chain, the
	// record is signed by its current key at its current epoch, and the seq is
	// not lower than any seen before. Resolve never returns an unverified result.
	Verified bool
	Record   *Record
	Mode     string // "spv" or "pinned-node" (v0.2 entries; "" for v0.1)
	Pending  bool   // a transfer or recovery is pending on chain
}

// Fresh re-checks the record's lifetime at now (the bridge calls it right
// before it sends Srn-Verified-Name). Resolve always sets Record; a
// resolution without one (a test stub) has no lifetime to re-check.
func (res *Resolution) Fresh(now time.Time) error {
	if res == nil {
		return errors.New("names: no resolution")
	}
	if res.Record == nil {
		return nil
	}
	return res.Record.FreshV2(uint64(now.Unix()))
}

// Resolver resolves names with chain state and DHT records. Chain and Lookup
// are required (or their context-aware equivalents).
type Resolver struct {
	// Chain returns the chain's view of a top-level name (nil, nil = unknown).
	Chain func(top string) (*ChainEntry, error)
	// Lookup returns candidate records stored under a DHT key, unverified.
	Lookup        func(key [32]byte) []*Record
	ChainContext  func(context.Context, string) (*ChainEntry, error)
	LookupContext func(context.Context, [32]byte) ([]*Record, error)
	Policy        *pqc.Policy
	Now           func() time.Time
	TTL           time.Duration // cache lifetime of a resolution (default 60 s)
	// StatePath persists the v0.2 seq high-water marks (JSON, written
	// atomically on change) so a restarted bridge still refuses a lower seq.
	// "" keeps them in memory only.
	StatePath string

	mu         sync.Mutex
	cache      map[string]cached
	cacheBytes int               // sum of the serialized record sizes in cache
	seen       map[string]uint64 // name|key id -> highest valid seq ever accepted (v0.1)
	hw         map[string]HighWater
	tops       map[string]int // top-level name -> seq floors held for it and its subnames (seen + hw)
	loaded     bool
}

// HighWater is the persisted max seq and its record digest for one
// (chain, name, epoch, owner key).
type HighWater struct {
	Seq    uint64 `json:"seq"`
	Digest string `json:"digest"`
}

type cached struct {
	res   *Resolution
	until time.Time
	size  int
}

// MaxCacheBytes bounds the total serialized record size retained by one resolver.
const MaxCacheBytes = 64 << 20

// MaxSeen bounds each seq high-water-mark table (v0.1 in memory, v0.2
// persisted). A floor, once accepted, is never dropped: past the bound the
// resolver refuses names it holds no floor for (ErrUnverifiable), since it
// could not keep their rollback protection, and names it already tracks keep
// resolving.
const MaxSeen = 1 << 16

// MaxFloorsPerTop bounds the floors one top-level name and its subnames may
// hold. Subnames cost nothing on chain, so without it one registered name
// could fill the table and lock every new name out.
const MaxFloorsPerTop = 1024

// floorRoom refuses a new seq floor when its table or its top-level name's
// share is full.
func floorRoom(table int, perTop int, top string) error {
	if table >= MaxSeen {
		return fmt.Errorf("%w: the resolver's seq-floor table is full (%d): it cannot keep rollback protection for a new name", ErrUnverifiable, MaxSeen)
	}
	if perTop >= MaxFloorsPerTop {
		return fmt.Errorf("%w: %q and its subnames already hold %d seq floors in this resolver", ErrUnverifiable, top, MaxFloorsPerTop)
	}
	return nil
}

// cacheUntil is when a resolution of rec accepted at now leaves the cache:
// after the TTL, and never after the record's or its delegation's expiry.
func (r *Resolver) cacheUntil(now time.Time, rec *Record) time.Time {
	until := now.Add(r.ttl())
	if t := time.Unix(int64(rec.ServeUntil()), 0); t.Before(until) {
		until = t
	}
	return until
}

func (r *Resolver) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

func (r *Resolver) pol() *pqc.Policy {
	if r.Policy != nil {
		return r.Policy
	}
	return pqc.DefaultPolicy()
}

func seenKey(name string, keyID [32]byte) string { return name + "|" + hex.EncodeToString(keyID[:]) }

// Resolve returns the verified binding for name, or an error wrapping
// ErrNotFound, ErrLookupFailed or ErrUnverifiable; a .self name gets ErrSelfReserved.
func (r *Resolver) Resolve(name string) (*Resolution, error) {
	return r.ResolveContext(context.Background(), name)
}

func (r *Resolver) ResolveContext(ctx context.Context, name string) (*Resolution, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	chain := func(top string) (*ChainEntry, error) {
		if r.ChainContext != nil {
			return r.ChainContext(ctx, top)
		}
		return r.Chain(top)
	}
	return r.resolve(ctx, name, chain, true)
}

// ResolveObserved bypasses the result cache so the caller can retain the
// precise chain view used for this response, including after a slow lookup.
func (r *Resolver) ResolveObserved(ctx context.Context, name string, observe func(string) (*ChainEntry, error)) (*Resolution, error) {
	return r.resolve(ctx, name, observe, false)
}
func (r *Resolver) resolve(ctx context.Context, name string, chain func(string) (*ChainEntry, error), cachedOK bool) (*Resolution, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if IsSelf(name) { // browser-internal: never a chain or DHT lookup, and not "not found"
		return nil, ErrSelfReserved
	}
	if err := Valid(name); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrNotFound, err)
	}
	now := r.now()
	r.mu.Lock()
	if c, ok := r.cache[name]; cachedOK && ok && now.Before(c.until) && (c.res.Record == nil || c.res.Record.FreshV2(uint64(now.Unix())) == nil) {
		r.mu.Unlock()
		return c.res, nil
	}
	r.mu.Unlock()

	ent, err := chain(Registrable(name))
	if err != nil {
		return nil, fmt.Errorf("%w: chain: %v", ErrUnverifiable, err)
	}
	if ent == nil || !ent.Active || len(ent.KeyPub) == 0 {
		return nil, ErrNotFound
	}
	keyID := pqc.KeyID(ent.KeySuite, ent.KeyPub)
	k := NameKey(name, keyID)
	var cands []*Record
	if r.LookupContext != nil {
		cands, err = r.LookupContext(ctx, k)
	} else {
		cands = r.Lookup(k)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrLookupFailed, err)
	}
	now = r.now() // the chain and DHT round trips can be slow: check freshness after them
	unix := uint64(now.Unix())
	// The owner may have changed while the DHT lookup ran (A9-M5). An SPV
	// observation is good until its deadline; past it, or without one (pinned
	// node), read the chain again and require the same owner key and epoch.
	if ent.Deadline.IsZero() || now.After(ent.Deadline) {
		again, err := chain(Registrable(name))
		if err != nil {
			return nil, fmt.Errorf("%w: chain: %v", ErrUnverifiable, err)
		}
		if again == nil || !again.Active || len(again.KeyPub) == 0 {
			return nil, ErrNotFound
		}
		if again.Owner != ent.Owner || again.ChainID != ent.ChainID || again.V2 != ent.V2 || again.Epoch != ent.Epoch ||
			pqc.KeyID(again.KeySuite, again.KeyPub) != keyID {
			return nil, fmt.Errorf("%w: the name's owner changed during the lookup", ErrUnverifiable)
		}
		ent = again
	}
	// Suite retirement applies at the chain height of the view (A9-M5).
	pol := *r.pol()
	pol.Height = max(pol.Height, ent.Height)
	var best *Record
	var lastErr error
	var conflict *Record // v0.2: a second, different valid record at best's seq
	for _, c := range cands {
		if c == nil {
			continue
		}
		if c.Name != name {
			lastErr = errors.New("record for another name")
			continue
		}
		if err := c.CheckFormat(unix, &pol); err != nil {
			lastErr = err
			continue
		}
		if err := c.CheckOwner(ent); err != nil {
			lastErr = err
			continue
		}
		if best != nil && c.Seq <= best.Seq {
			if ent.V2 && c.Seq == best.Seq && c.Digest() != best.Digest() && c.Verify(unix, &pol) == nil {
				conflict = c
			}
			continue // only the best candidate pays for a signature check
		}
		if err := c.Verify(unix, &pol); err != nil {
			lastErr = err
			continue
		}
		best = c
	}
	if best != nil && conflict != nil && conflict.Seq == best.Seq {
		return nil, fmt.Errorf("%w: two different records with seq %d", ErrUnverifiable, best.Seq)
	}
	if best == nil {
		if len(cands) == 0 {
			return nil, fmt.Errorf("%w: %w", ErrNotFound, ErrNoRecord)
		}
		return nil, fmt.Errorf("%w: %v", ErrUnverifiable, lastErr)
	}
	sk := seenKey(name, keyID)
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.seen == nil {
		r.seen = map[string]uint64{}
		r.cache = map[string]cached{}
	}
	if r.tops == nil {
		r.tops = map[string]int{}
	}
	if ent.V2 {
		return r.acceptV2(name, ent, keyID, best, now)
	}
	if hw, ok := r.seen[sk]; ok && best.Seq < hw {
		// Never accept a lower seq than one already seen for this key. A still
		// valid cached record with the higher seq keeps serving.
		if c, ok := r.cache[name]; ok && c.res.Seq >= hw && c.res.Record.CheckOwner(ent) == nil && c.res.Record.Expiry > unix {
			c.until = r.cacheUntil(now, c.res.Record)
			r.cache[name] = c
			checked := *c.res
			checked.Owner, checked.Height, checked.Pending = ent.Owner, ent.Height, ent.Pending
			return &checked, nil
		}
		return nil, fmt.Errorf("%w: record seq %d is below the seq %d already seen", ErrUnverifiable, best.Seq, hw)
	}
	if _, ok := r.seen[sk]; !ok {
		if err := floorRoom(len(r.seen), r.tops[Registrable(name)], Registrable(name)); err != nil {
			return nil, err
		}
		r.tops[Registrable(name)]++
	}
	r.seen[sk] = best.Seq
	id, _ := best.Server()
	res := &Resolution{Name: name, Owner: ent.Owner, Height: ent.Height, ServerID: id, Endpoints: append([]string(nil), best.Endpoints...), Seq: best.Seq, Verified: true, Record: best}
	r.cacheResolution(res, now)
	return res, nil
}

func (r *Resolver) ttl() time.Duration {
	if r.TTL > 0 {
		return r.TTL
	}
	return 60 * time.Second
}

// Forget drops the cached resolution of name (not its seq high-water mark).
func (r *Resolver) Forget(name string) {
	r.mu.Lock()
	r.cacheBytes -= r.cache[name].size
	delete(r.cache, name)
	r.mu.Unlock()
}

// cacheResolution only evicts cached records. The caller holds r.mu.
func (r *Resolver) cacheResolution(res *Resolution, now time.Time) {
	data, err := json.Marshal(res.Record)
	if err != nil {
		return // CheckFormat already checked serialization and per-record size.
	}
	old, replacing := r.cache[res.Name]
	r.cacheBytes -= old.size
	if r.cacheBytes+len(data) > MaxCacheBytes || !replacing && len(r.cache) >= MaxSeen {
		clear(r.cache)
		r.cacheBytes = 0
	}
	r.cache[res.Name] = cached{res: res, until: r.cacheUntil(now, res.Record), size: len(data)}
	r.cacheBytes += len(data)
}

func hwKey(e *ChainEntry, name string, keyID [32]byte) string {
	return fmt.Sprintf("%s|%s|%d|%s", e.ChainID, name, e.Epoch, hex.EncodeToString(keyID[:]))
}

// loadHW reads the persisted seq floors once. Only a missing file means
// first use: a file that cannot be read or decoded fails closed, every time,
// instead of silently forgetting the floors (A9-H3).
func (r *Resolver) loadHW() error {
	if r.loaded {
		return nil
	}
	hw := map[string]HighWater{}
	if r.StatePath != "" {
		b, err := os.ReadFile(r.StatePath)
		switch {
		case errors.Is(err, fs.ErrNotExist):
		case err != nil:
			return fmt.Errorf("%w: seq floor file %s: %v", ErrUnverifiable, r.StatePath, err)
		default:
			if err := json.Unmarshal(b, &hw); err != nil {
				return fmt.Errorf("%w: seq floor file %s is corrupt: %v", ErrUnverifiable, r.StatePath, err)
			}
			if hw == nil {
				hw = map[string]HighWater{}
			}
		}
	}
	if r.tops == nil {
		r.tops = map[string]int{}
	}
	for k := range hw {
		if p := strings.Split(k, "|"); len(p) >= 4 { // chain|name|epoch|key id (hwKey)
			r.tops[Registrable(p[len(p)-3])]++
		}
	}
	r.hw, r.loaded = hw, true
	return nil
}

// saveHW writes the floors durably (temp file, fsync, rename, directory fsync).
func (r *Resolver) saveHW() error {
	if r.StatePath == "" {
		return nil
	}
	b, err := json.Marshal(r.hw)
	if err != nil {
		return err
	}
	return fsx.WriteDurable(r.StatePath, b)
}

// acceptV2 applies the v0.2 high-water rule (called with r.mu held): a
// lower seq than the persisted max for (chain, name, epoch, owner key), or
// the same seq with a different record, is not verifiable.
func (r *Resolver) acceptV2(name string, ent *ChainEntry, keyID [32]byte, best *Record, now time.Time) (*Resolution, error) {
	if err := r.loadHW(); err != nil {
		return nil, err
	}
	k := hwKey(ent, name, keyID)
	dg := best.Digest()
	dgs := hex.EncodeToString(dg[:])
	unix := uint64(now.Unix())
	if hw, ok := r.hw[k]; ok {
		if best.Seq < hw.Seq {
			if c, ok := r.cache[name]; ok && c.res.Seq >= hw.Seq && c.res.Record.CheckOwner(ent) == nil && c.res.Record.FreshV2(unix) == nil {
				c.until = r.cacheUntil(now, c.res.Record)
				r.cache[name] = c
				checked := *c.res
				checked.Owner, checked.Height, checked.Pending = ent.Owner, ent.Height, ent.Pending
				return &checked, nil
			}
			return nil, fmt.Errorf("%w: record seq %d is below the seq %d already seen (persisted)", ErrUnverifiable, best.Seq, hw.Seq)
		}
		if best.Seq == hw.Seq && hw.Digest != dgs {
			return nil, fmt.Errorf("%w: two different records with seq %d", ErrUnverifiable, best.Seq)
		}
	}
	if old, ok := r.hw[k]; !ok || old.Seq != best.Seq {
		if !ok {
			if err := floorRoom(len(r.hw), r.tops[Registrable(name)], Registrable(name)); err != nil {
				return nil, err
			}
		}
		// Persist first; the in-memory floor changes only once the file has
		// it, so a failed write fails every retry too (A9-H3).
		r.hw[k] = HighWater{Seq: best.Seq, Digest: dgs}
		if err := r.saveHW(); err != nil {
			if ok {
				r.hw[k] = old
			} else {
				delete(r.hw, k)
			}
			return nil, fmt.Errorf("%w: cannot persist the seq high-water mark: %v", ErrUnverifiable, err)
		}
		if !ok {
			r.tops[Registrable(name)]++
		}
	}
	id, _ := best.Server()
	res := &Resolution{Name: name, Owner: ent.Owner, Height: ent.Height, ServerID: id, Endpoints: append([]string(nil), best.Endpoints...), Seq: best.Seq, Verified: true, Record: best,
		Mode: ent.Mode, Pending: ent.Pending, Tier: Tier(name)}
	if res.Tier != "" {
		res.URN, _ = FormatURN(name) // checked by CheckFormat
	}
	r.cacheResolution(res, now)
	return res, nil
}
