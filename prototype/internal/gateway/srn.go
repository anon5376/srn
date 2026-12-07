package gateway

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"srn/internal/agent"
	"srn/internal/chain"
	"srn/internal/ident"
	"srn/internal/names"
	"srn/internal/netx"
	"srn/internal/node"
	"srn/internal/transport"
)

// SRN is the Backend that talks to one chain node over SRN/0.1, pinned to its
// root id: chain.* and p2p.* RPCs on one kept session, and SRN names through
// the DHT plus that node (agent.Connect, like `srn fetch`).
type SRN struct {
	Addr, ID string // chain node host:port and root id (hex); also the DHT seed

	// Resolver reuses the browser bridge's configured name verification policy.
	Resolver *names.Resolver
	Snapshot func(context.Context, string) (*chain.NameView, *names.Resolution, error)

	mu   sync.Mutex
	net  *agent.Net
	rpc  *netx.Client
	born time.Time

	hmu    sync.Mutex
	hdrs   []chain.Header // newest last, at most keepHeaders
	hashes []chain.Hash   // hashes of hdrs
	tip    Tip
	tipAt  time.Time
	// noHeaderOp: the node predates p2p.headers_after (use p2p.blocks_after).
	noHeaderOp    bool
	rpcHook       func(op string, req, resp any) error // request-scoped wallet RPC, or fixture
	walletContext context.Context
}

const (
	keepHeaders = 64
	// maxSyncRounds bounds one header sync (A9-H5): 16384 rounds cover a
	// million blocks even at the 64 blocks per call of p2p.blocks_after.
	maxSyncRounds = 1 << 14
	// agent.Connect certifies a 12-hour session; rebuild before it lapses.
	sessionLife = 11 * time.Hour
	rpcTimeout  = 30 * time.Second
)

// conn returns the current SRN identity, resolver and RPC client.
func (s *SRN) conn() (*agent.Net, *netx.Client, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.net != nil && time.Since(s.born) < sessionLife {
		return s.net, s.rpc, nil
	}
	id, err := ident.ParseID(s.ID)
	if err != nil {
		return nil, nil, err
	}
	seedAddr, seedID := s.Addr, s.ID
	if s.Resolver != nil {
		seedAddr, seedID = "", "" // only a transport identity is needed
	}
	n, err := agent.Connect(seedAddr, seedID, "", "")
	if err != nil {
		return nil, nil, err
	}
	sess := n.Sess
	dial := func() (*transport.Conn, error) { return netx.DialTimeout(s.Addr, sess, &id, nil, 10*time.Second) }
	tc, err := dial()
	if err != nil {
		return nil, nil, err
	}
	if old := s.rpc; old != nil {
		go old.Close() // lets a call in flight finish instead of cutting it (A9-L1)
	}
	s.net, s.born = n, time.Now()
	s.rpc = &netx.Client{C: tc, Timeout: rpcTimeout, Redial: dial}
	return s.net, s.rpc, nil
}

func (s *SRN) call(op string, req, resp any) error {
	if s.rpcHook != nil {
		return s.rpcHook(op, req, resp)
	}
	_, c, err := s.conn()
	if err != nil {
		return err
	}
	err = c.Call(op, req, resp)
	if errors.Is(err, netx.ErrClientClosed) { // rotated between conn and Call
		if _, c, err = s.conn(); err != nil {
			return err
		}
		err = c.Call(op, req, resp)
	}
	return err
}

// Start connects once and syncs headers in the background, so the first
// wallet request does not wait for the initial header download.
func (s *SRN) Start() error {
	if _, _, err := s.conn(); err != nil {
		return err
	}
	go s.Tip()
	return nil
}

func (s *SRN) Account(a chain.Address) (node.AccountView, error) {
	var v node.AccountView
	err := s.call("chain.account", a, &v)
	return v, err
}

func (s *SRN) NameSnapshot(name string) (*chain.NameView, *names.Resolution, error) {
	ctx := s.walletContext
	if ctx == nil {
		ctx = context.Background()
	}
	if s.Snapshot != nil {
		return s.Snapshot(ctx, name)
	}
	n, _, err := s.conn()
	if err != nil {
		return nil, nil, err
	}
	if n.Names == nil {
		return nil, nil, errors.New("gateway: no name resolver")
	}
	return n.NameSnapshot(ctx, name)
}

func (s *SRN) Name(top string) (*chain.NameView, error) {
	var v chain.NameView
	if err := s.call("chain.name", node.NameQuery{Name: top}, &v); err != nil {
		return nil, err
	}
	return &v, nil
}

func (s *SRN) Resolve(name string) (*names.Resolution, error) {
	if s.Resolver != nil {
		if s.walletContext != nil {
			return s.Resolver.ResolveContext(s.walletContext, name)
		}
		return s.Resolver.Resolve(name)
	}
	n, _, err := s.conn()
	if err != nil {
		return nil, err
	}
	if n.Names == nil {
		return nil, errors.New("gateway: no name resolver")
	}
	return n.Names.Resolve(name)
}

func (s *SRN) Tx(id chain.Hash) (node.TxStatus, error) {
	var st node.TxStatus
	err := s.call("chain.tx_status", id, &st)
	return st, err
}

// Tip follows the header chain (p2p.headers_after with a locator of recent
// hashes, re-synced from genesis after a reorg deeper than keepHeaders) for
// the tip's time, and reads supply and base fee with chain.tip.
func (s *SRN) Tip() (Tip, error) {
	s.hmu.Lock()
	defer s.hmu.Unlock()
	if time.Since(s.tipAt) < 2*time.Second {
		return s.tip, nil
	}
	var t Tip
	for try := 0; try < 2; try++ {
		if err := s.syncHeaders(); err != nil {
			return Tip{}, err
		}
		if len(s.hdrs) == 0 {
			return Tip{}, errors.New("gateway: node has no blocks after genesis")
		}
		last := s.hdrs[len(s.hdrs)-1]
		t = Tip{ChainID: last.ChainID, Height: last.Height, Hash: s.hashes[len(s.hashes)-1], Time: last.Time}
		if n := len(s.hdrs); n > 1 {
			t.SpacingMs = (last.Time - s.hdrs[0].Time) / int64(n-1)
		}
		var ct struct {
			Height  uint64     `json:"height"`
			Hash    chain.Hash `json:"hash"`
			Supply  uint64     `json:"supply"`
			BaseFee uint64     `json:"base_fee"`
		}
		if err := s.call("chain.tip", nil, &ct); err != nil {
			return Tip{}, err
		}
		if ct.Hash == t.Hash {
			t.Supply, t.BaseFee, t.HasSupply = ct.Supply, ct.BaseFee, true
			break
		}
	}
	s.tip, s.tipAt = t, time.Now()
	return t, nil
}

// Recent returns up to n of the newest headers and their hashes, newest last,
// after the same header sync Tip runs.
func (s *SRN) Recent(n int) ([]chain.Header, []chain.Hash, error) {
	if _, err := s.Tip(); err != nil {
		return nil, nil, err
	}
	s.hmu.Lock()
	defer s.hmu.Unlock()
	k := max(len(s.hdrs)-n, 0)
	return slices.Clone(s.hdrs[k:]), slices.Clone(s.hashes[k:]), nil
}

// syncHeaders runs at most maxSyncRounds rounds, and every batch must move
// the tip: a node that keeps answering with headers that change nothing (the
// same height-1 header, a batch ending at the current tip) or that sends the
// sync back to genesis twice is refused instead of looping forever while the
// caller holds hmu (A9-H5).
func (s *SRN) syncHeaders() error {
	restarts := 0
	for round := 0; round < maxSyncRounds; round++ {
		loc := slices.Clone(s.hashes)
		slices.Reverse(loc)
		var before chain.Hash
		if n := len(s.hashes); n > 0 {
			before = s.hashes[n-1]
		}
		hs, max, err := s.headersAfter(loc)
		if err != nil {
			return err
		}
		if len(hs) == 0 {
			return nil
		}
		if len(hs) > max {
			return errors.New("gateway: node sent more headers than asked for")
		}
		if len(s.hashes) == 0 && hs[0].Height != 1 {
			return errors.New("gateway: node answered an empty locator with a header past height 1")
		}
		if hs[0].Height == 1 {
			if len(s.hashes) > 0 {
				if restarts++; restarts > 1 {
					return errors.New("gateway: node restarted the header sync from genesis twice")
				}
			}
			s.hdrs, s.hashes = nil, nil // no locator hash on the best chain: from genesis
		} else if i := slices.Index(s.hashes, hs[0].Prev); i >= 0 {
			s.hdrs, s.hashes = s.hdrs[:i+1], s.hashes[:i+1]
		} else {
			if restarts++; restarts > 1 {
				return errors.New("gateway: node sent headers off the locator twice")
			}
			s.hdrs, s.hashes = nil, nil
			continue
		}
		for i := range hs {
			if len(s.hashes) > 0 && hs[i].Prev != s.hashes[len(s.hashes)-1] {
				return errors.New("gateway: node sent unlinked headers")
			}
			s.hdrs = append(s.hdrs, hs[i])
			s.hashes = append(s.hashes, hs[i].Hash())
		}
		if n := len(s.hdrs); n > keepHeaders {
			s.hdrs = slices.Clone(s.hdrs[n-keepHeaders:])
			s.hashes = slices.Clone(s.hashes[n-keepHeaders:])
		}
		if s.hashes[len(s.hashes)-1] == before {
			return errors.New("gateway: node sent headers that do not move the tip")
		}
	}
	return errors.New("gateway: header sync did not finish")
}

// headersAfter asks for headers past the locator. Nodes built before
// p2p.headers_after existed (names v0.1 builds) still serve p2p.blocks_after,
// 64 blocks a call, and the headers are taken from those blocks.
// The second result is the batch size asked for.
func (s *SRN) headersAfter(loc []chain.Hash) ([]chain.Header, int, error) {
	req := map[string]any{"locator": loc, "max": chain.MaxHeadersPerCall}
	if !s.noHeaderOp {
		var hs []chain.Header
		err := s.call("p2p.headers_after", req, &hs)
		var re *netx.RemoteError
		if !errors.As(err, &re) || !strings.Contains(re.Error(), "unknown op") {
			return hs, chain.MaxHeadersPerCall, err
		}
		s.noHeaderOp = true
	}
	req["max"] = 64
	var bs []chain.Block
	if err := s.call("p2p.blocks_after", req, &bs); err != nil {
		return nil, 64, err
	}
	hs := make([]chain.Header, len(bs))
	for i := range bs {
		hs[i] = bs[i].Header
	}
	return hs, 64, nil
}

// BindWallet scopes a leased backend to one request. Its header cursor survives
// between leases. Only the request owns the socket, so cancellation can close it.
func (s *SRN) BindWallet(ctx context.Context, dial func(context.Context) (*netx.Client, error)) func() {
	var rpc *netx.Client
	s.walletContext = ctx
	s.rpcHook = func(op string, req, resp any) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if rpc == nil {
			var err error
			rpc, err = dial(ctx)
			if err != nil {
				return err
			}
		}
		return rpc.Call(op, req, resp)
	}
	return func() {
		if rpc != nil {
			rpc.Close()
		}
		s.rpcHook = nil
		s.walletContext = nil
	}
}
