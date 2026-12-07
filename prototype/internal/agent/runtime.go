package agent

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/bits"
	prand "math/rand/v2"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"srn/internal/chain"
	"srn/internal/dht"
	"srn/internal/evlog"
	"srn/internal/ident"
	"srn/internal/netx"
	"srn/internal/node"
	"srn/internal/p2p"
	"srn/internal/pay"
	"srn/internal/pqc"
	"srn/internal/relay"
	"srn/internal/transport"
	"srn/internal/walletsign"
	"srn/internal/web"
)

// Demo constants (testnet only).
const (
	Confirmations = 3   // k for channel opens in the local demo (production k: spec §6)
	ChannelLife   = 400 // blocks until expiry
	SegN          = 4096
)

// Keys derives a node's keys deterministically from its name (testnet only:
// lets genesis allocations and bootstrap ids be computed in advance).
type Keys struct {
	Root     *ident.Root
	Operator *ident.Root
	Wallet   pqc.Signer
	Scanner  pqc.Signer
}

// KeysDir holds per-run secret master seeds (<name>.seed, mode 0600) and public
// identities (<name>.pub.json). Seeds are random per run and the demo deletes the
// directory afterwards, so nobody can later re-sign a forged run. (Defect pass
// 2026-12-06: seeds were derived from public node names, so anyone could forge
// a VERIFIED log set.)
var KeysDir string

func masterSeed(name string) []byte {
	b, err := readMasterSeed(name)
	if err != nil {
		panic(err)
	}
	return b
}

func readMasterSeed(name string) ([]byte, error) {
	b, err := os.ReadFile(filepath.Join(KeysDir, name+".seed"))
	if err != nil || len(b) != 32 {
		return nil, errors.New("agent: wallet key missing or invalid (run srn keygen)")
	}
	return b, nil
}

func seed(label, name string) []byte {
	h := pqc.H("SRN-NODE-SEED", []byte(label), masterSeed(name))
	return h[:]
}

// RootSuite / WalletSuite used by the demo: production suites (hybrid root with
// SLH-DSA-SHAKE-256s, accounts with SLH-DSA-SHAKE-128s).
var RootSuite, WalletSuite = pqc.SigHybRoot, pqc.SigHyb1

func WalletSigner(master []byte) (pqc.Signer, error) {
	return walletsign.Signer(master, WalletSuite)
}

func DeriveKeys(name string) (*Keys, error) {
	master, err := readMasterSeed(name)
	if err != nil {
		return nil, err
	}
	derive := func(label string) []byte {
		h := pqc.H("SRN-NODE-SEED", []byte(label), master)
		return h[:]
	}
	r, err := ident.NewRoot(RootSuite, derive("root"))
	if err != nil {
		return nil, err
	}
	op, err := ident.NewRoot(RootSuite, derive("operator"))
	if err != nil {
		return nil, err
	}
	w, err := WalletSigner(master)
	if err != nil {
		return nil, err
	}
	sc, err := pqc.NewSigner(pqc.SigSession, derive("scanner"))
	if err != nil {
		return nil, err
	}
	return &Keys{r, op, w, sc}, nil
}

// PublicInfo is what other nodes may know in advance about a node.
type PublicInfo struct {
	RootID string        `json:"root_id"`
	Wallet chain.Address `json:"wallet"`
}

// ValidWalletLabel accepts portable filename components used by wallet commands.
func ValidWalletLabel(name string) bool {
	if len(name) == 0 || len(name) > 160 || strings.TrimRight(name, " .") != name || strings.ContainsAny(name, `/\:<>"|?*`) {
		return false
	}
	for _, ch := range name {
		if ch < 32 || ch == 127 {
			return false
		}
	}
	stem, _, _ := strings.Cut(strings.ToUpper(name), ".")
	stem = strings.TrimRight(stem, " ")
	if stem == "CON" || stem == "PRN" || stem == "AUX" || stem == "NUL" || stem == "CONIN$" || stem == "CONOUT$" {
		return false
	}
	if strings.HasPrefix(stem, "COM") || strings.HasPrefix(stem, "LPT") {
		suffix := []rune(stem[3:])
		if len(suffix) == 1 && strings.ContainsRune("123456789¹²³", suffix[0]) {
			return false
		}
	}
	return true
}

// Keygen creates a fresh random master seed and the public info for name. It
// never replaces an existing seed: that would destroy the wallet it controls.
// (On Windows the 0600 mode only clears the read-only bit; the file takes the
// directory's ACL, so keep KeysDir inside the user profile.)
func Keygen(name string) (*PublicInfo, error) {
	if !ValidWalletLabel(name) {
		return nil, fmt.Errorf("keygen: bad name %q", name)
	}
	if err := os.MkdirAll(KeysDir, 0o700); err != nil {
		return nil, err
	}
	m := make([]byte, 32)
	if _, err := rand.Read(m); err != nil {
		return nil, err
	}
	sp := filepath.Join(KeysDir, name+".seed")
	f, err := os.OpenFile(sp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return nil, fmt.Errorf("keygen: %s already exists; refusing to overwrite a wallet seed", sp)
		}
		return nil, err
	}
	_, err = f.Write(m)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(sp)
		return nil, err
	}
	k, err := DeriveKeys(name)
	if err != nil {
		return nil, err
	}
	pi := &PublicInfo{RootID: k.Root.ID().String(), Wallet: chain.AddressOf(k.Wallet.Suite(), k.Wallet.Public())}
	b, _ := json.MarshalIndent(pi, "", "  ")
	return pi, os.WriteFile(filepath.Join(KeysDir, name+".pub.json"), b, 0o644)
}

func readPublic(name string) (*PublicInfo, error) {
	b, err := os.ReadFile(filepath.Join(KeysDir, name+".pub.json"))
	if err != nil {
		return nil, err
	}
	var pi PublicInfo
	return &pi, json.Unmarshal(b, &pi)
}

func WalletAddress(name string) (chain.Address, error) {
	pi, err := readPublic(name)
	if err != nil {
		return chain.Address{}, err
	}
	return pi.Wallet, nil
}

func RootID(name string) (ident.ID, error) {
	pi, err := readPublic(name)
	if err != nil {
		return ident.ID{}, err
	}
	return ident.ParseID(pi.RootID)
}

// Config for one process.
type Config struct {
	WatchPoll       time.Duration // zero uses the one-second claim watcher interval
	ackLifetime     time.Duration
	paidWindow      time.Duration
	SessionLifetime time.Duration // zero selects 24 hours
	DHTCacheBytes   int64
	cardLifetime    time.Duration // test override for the 12-hour card lifetime

	Name         string
	Role         string // chain | relay | agent
	Listen       string
	Advertise    string // public host:port written into our card (default: listen address)
	DataDir      string // chain blocks + payee tokens; empty = memory only
	Mine         bool
	NAT          bool // no inbound listener: reachable only through relay-parked sessions
	WebDir       string
	WebUpstream  string
	WebApp       web.App       // web: answer requests in process (srn search -serve) instead of -dir/-upstream
	MineFor      time.Duration // stop mining after this long (0 = until shutdown); node keeps serving
	ParamsPath   string
	LogPath      string
	ChainDump    string
	SeedName     string // bootstrap node name (id read from the local key directory)
	SeedID       string // bootstrap node root id (hex); takes precedence over SeedName
	SeedEndpoint string
	Brain        string
	Model        string
	// agent client mode
	Task        string // topic for the client agent; empty = server-only
	Target      string // client: root id (hex) of the one service agent to call; empty = first found
	Capability  string
	Questions   int
	PricePerKiB uint64
	FreeWeb     *relay.WebLimits

	AllowPrivateRelays bool // local NAT setups only
}

type Node struct {
	Cfg    Config
	Keys   *Keys
	Log    *evlog.Log
	DHT    *dht.Node
	Params *chain.Params
	Brain  Brain
	ln     net.Listener
	obs    netx.WireObserver

	chainRPC *netx.Client
	Wallet   *node.Wallet
	claims   sync.Map     // open commitment -> *claimState (retryable until a claim confirms)
	payees   sync.Map     // cid -> *pay.Payee (one shared payee per channel: no token replay across sessions)
	watched  sync.Map     // open commitment -> true (Watch started)
	tokMu    sync.Mutex   // serializes sharedPayee: token file load, quarantine and restore (A9-M4)
	Chain    *chain.Chain // only on role=chain
	handlers map[string]netx.Handler
	mu       sync.Mutex

	identityMu    sync.Mutex
	natEndpoint   string // desired parking endpoint, including a transition awaiting signature
	nextSession   *ident.Session
	nextBinding   *ident.OperatorBinding
	activateAt    time.Time
	publicationMu sync.Mutex
	ackExpiry     time.Time
	publishedSeq  uint64
	acks          map[dht.Key]int
	ctx           context.Context
	cancel        context.CancelFunc
	queue         *auditQueue
	auditStop     chan string
	auditDone     chan struct{}
	closeOnce     sync.Once
	audit         chan struct{}
	publish       chan struct{}
	maintenance   sync.WaitGroup
	circuits      sync.WaitGroup
	relayHandler  func(*ident.Session, *transport.Conn, string, json.RawMessage) (any, error)
	webHandler    func(*ident.Session) netx.Handler
}

func LoadParams(path string) (*chain.Params, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var p chain.Params
	return &p, json.Unmarshal(b, &p)
}

// Start sets up keys, session, log, listener, card and DHT.
func Start(cfg Config) (*Node, error) {
	var brain Brain
	if cfg.Role == "agent" {
		var err error
		brain, err = NewBrain(cfg.Brain, cfg.Model)
		if err != nil {
			return nil, err
		}
	}
	keys, err := DeriveKeys(cfg.Name)
	if err != nil {
		return nil, err
	}
	if cfg.SessionLifetime == 0 {
		cfg.SessionLifetime = 24 * time.Hour
	}
	if cfg.SessionLifetime < 2*time.Second {
		return nil, errors.New("session lifetime must be at least 2s")
	}
	if cfg.ackLifetime == 0 {
		cfg.ackLifetime = 5 * time.Minute
	}
	if cfg.cardLifetime == 0 {
		cfg.cardLifetime = 12 * time.Hour
	}
	sess, err := ident.NewSession(keys.Root, cfg.SessionLifetime)
	if err != nil {
		return nil, err
	}
	var params *chain.Params
	if cfg.Role != "web" || cfg.ParamsPath != "" { // a website needs no chain params
		if params, err = LoadParams(cfg.ParamsPath); err != nil {
			return nil, err
		}
	}
	n := &Node{Cfg: cfg, Keys: keys, publish: make(chan struct{}, 1), audit: make(chan struct{}, 1), queue: newAuditQueue(), auditStop: make(chan string, 1), auditDone: make(chan struct{}), Log: evlog.New(cfg.LogPath, cfg.Name, sess), Params: params, handlers: map[string]netx.Handler{}}
	n.obs = func(dir, remote string, first []byte) {
		magic := netx.IsSRNMagic(first)
		bucket := "wire_other"
		if magic {
			bucket = "wire_srn"
		} else if len(first) == 0 {
			bucket = "wire_empty"
		}
		n.queue.submit("wire", bucket, map[string]any{"dir": dir, "remote": remote, "first_bytes": hex.EncodeToString(first), "srn_magic": magic})

	}
	if !cfg.NAT {
		n.ln, err = net.Listen("tcp", cfg.Listen)
		if err != nil {
			return nil, err
		}
	}
	walletAddr := chain.AddressOf(keys.Wallet.Suite(), keys.Wallet.Public())
	endpoint := "nat-pending"
	if n.ln != nil {
		endpoint = n.ln.Addr().String()
	}
	if cfg.Advertise != "" {
		endpoint = cfg.Advertise
	}
	card := &ident.AgentCard{Cert: sess.Cert.Encode(), Role: cfg.Role, Endpoint: endpoint, PayAddress: walletAddr.String(),
		PricePerKiB: cfg.PricePerKiB, Seq: uint64(time.Now().UnixNano()), Expiry: uint64(time.Now().Add(cfg.cardLifetime).Unix())}
	if cfg.Role == "agent" {
		n.Brain = brain
		card.Binding, err = ident.NewOperatorBinding(keys.Operator, sess.ID(), "operator-of-"+cfg.Name, hex.EncodeToString(seed("descriptor", cfg.Name)), 24*time.Hour)
		if err != nil {
			return nil, err
		}
		att := ident.NewModelAttestation(keys.Operator, sess.ID(), brain.Family(), brain.ModelID(), "provider:"+brain.Family()+"/"+brain.ModelID(), "srn-agent/0.1 via "+cfg.Brain+" CLI")
		// Model-integrity hook: hosted models give no weight access, so an llmscan-style
		// white-box scan cannot run. The scanner signs that fact rather than a pass verdict.
		if err := att.AddScan(keys.Scanner, "llmscan-hook/v0 (white-box causal scan)", hex.EncodeToString(seed("noscan", cfg.Name)), "not_run:hosted_model_no_weight_access"); err != nil {
			return nil, err
		}
		if err := att.SignBy(keys.Operator); err != nil {
			return nil, err
		}
		card.Attestation = att
		if cfg.Capability != "" && cfg.Task == "" {
			card.Capabilities = []ident.Capability{QACapability()}
		}
	}
	card.IDNonce = ident.SolveIDNonce(sess.ID(), ident.IDPoWBits)
	if err := card.SignWith(sess); err != nil {
		return nil, err
	}
	n.DHT = dht.New(sess, card, n.obs)
	n.DHT.Log = n.observe
	if cfg.Task == "" && cfg.DataDir != "" {
		n.DHT.ReplicaLimit = cfg.DHTCacheBytes
		if err := n.DHT.LoadReplicas(filepath.Join(cfg.DataDir, "dht")); err != nil {
			if n.ln != nil {
				n.ln.Close()
			}
			return nil, fmt.Errorf("load DHT replicas: %w", err)
		}
	}
	n.handlers["dht"] = n.DHT.Handle
	n.observe("node_start", map[string]any{"role": cfg.Role, "endpoint": card.Endpoint, "id": sess.ID().String(), "wallet": walletAddr, "card": card,
		"suites": map[string]string{"root": pqc.SuiteName(RootSuite), "wallet": pqc.SuiteName(WalletSuite), "session": pqc.SuiteName(pqc.SigSession), "kem": "ML-KEM-1024", "aead": "AES-256-GCM"}})
	ctx, cancel := context.WithCancel(context.Background())
	n.ctx, n.cancel = ctx, cancel
	if cfg.NAT && !cfg.AllowPrivateRelays {
		n.DHT.EndpointFilter = func(ep string) (string, error) { return web.PublicEndpointContext(ctx, ep) }
	}
	if n.ln != nil {
		n.ln = &ownedListener{Listener: n.ln, connections: make(map[*ownedConn]struct{})}
		go netx.ServeSessions(n.ln, n.selectSession, n.obs)
	}

	n.maintenance.Add(2)
	go n.maintainAudit()
	go n.maintainIdentity(ctx)
	go n.publishCards(ctx)
	if cfg.Task == "" {
		n.maintenance.Go(func() { n.DHT.Replicate(ctx, time.Hour) })
	}
	n.queuePublish()
	return n, nil
}

func (n *Node) dispatch(own *dht.Identity, conn *transport.Conn, op string, body json.RawMessage) (any, error) {
	pfx, _, _ := strings.Cut(op, ".")
	n.mu.Lock()
	h, ok := n.handlers[pfx]
	relayHandler := n.relayHandler
	if pfx == "web" && n.webHandler != nil {
		h, ok = n.webHandler(own.Session), true
	}
	n.mu.Unlock()
	if pfx == "relay" && relayHandler != nil {
		return relayHandler(own.Session, conn, op, body)
	}
	if !ok {
		return nil, fmt.Errorf("no service %q", pfx)
	}
	// A nil-body relay ping is the pre-payment quote on this authenticated socket.
	if op == "dht.ping" && own.Card.Role == "relay" && string(body) == "null" {
		card, err := n.connectionCard(own)
		if err != nil {
			return nil, err
		}
		return relayTerms{AgentCard: *card, SignedLegExpiry: true}, nil
	}
	return h(conn.Peer, op, body)
}

func (n *Node) Handle(prefix string, h netx.Handler) {
	n.mu.Lock()
	n.handlers[prefix] = h
	n.mu.Unlock()
}

// JoinNetwork bootstraps the DHT from the seed node and publishes our card.
func (n *Node) JoinNetwork() error {
	if n.Cfg.Role == "agent" && n.Cfg.Task != "" {
		// Start already queued bootstrap. Spend the task's single startup
		// budget in WaitForChain, including discovery of an unavailable seed.
		return nil
	}
	if err := n.bootstrap(n.ctx); err != nil {
		if n.ctx.Err() != nil {
			return n.ctx.Err()
		}
		n.observe("seed_refresh_failed", map[string]string{"error": err.Error()})
		n.queuePublish()
		return nil
	}
	if !n.publishOnce(n.ctx) {
		n.queuePublish()
	}
	return nil
}

func (n *Node) bootstrap(ctx context.Context) error {
	if n.Cfg.SeedEndpoint == "" {
		return nil
	}
	seed, err := n.pingSeed(ctx)
	if err != nil {
		return err
	}
	return n.DHT.BootstrapContext(ctx, seed)
}

func cardKeys(own *dht.Identity) []string {
	c := own.Card
	ks := []string{"role:" + c.Role, "node:" + own.Session.ID().String()}
	for _, cp := range c.Capabilities {
		ks = append(ks, cp.Name)
	}
	return ks
}

// WalletCallTimeout bounds every wallet RPC to the chain node, including
// queueing behind other calls and one redial (A7 Medium 2).
var WalletCallTimeout = 30 * time.Second

// ServiceCallTimeout bounds one call to a service agent; it covers the
// service's model answering (two tries of up to 240 s each, brain.go).
var ServiceCallTimeout = 10 * time.Minute

// ConnectChain finds the chain node via the DHT and opens a wallet RPC session.
func (n *Node) ConnectChain() error {
	var cards []*ident.AgentCard
	for i := 0; i < 20 && len(cards) == 0; i++ {
		cards = n.DHT.FindCapContext(n.ctx, "role:chain")
		if len(cards) == 0 {
			select {
			case <-n.ctx.Done():
				return n.ctx.Err()
			case <-time.After(500 * time.Millisecond):
			}
		}
	}
	if len(cards) == 0 {
		return errors.New("no chain node found in DHT")
	}
	// Try every advertised full node: one unreachable card (a node behind NAT, or
	// one that went away) must not stop a relay or agent from starting.
	var tc *transport.Conn
	var id ident.ID
	var ep string
	err := errors.New("no reachable chain node")
	for _, card := range cards {
		cert, cerr := ident.DecodeCert(card.Cert)
		if cerr != nil {
			continue
		}
		id, ep = cert.ID(), card.Endpoint
		if tc, err = netx.DialContext(n.ctx, ep, n.Identity().Session, &id, n.obs, netx.DialBudget); err == nil {
			break
		}
		n.observe("chain_unreachable", map[string]any{"chain_node": id.String(), "endpoint": ep, "error": err.Error()})
	}
	if err != nil {
		return err
	}
	n.chainRPC = &netx.Client{C: tc, Timeout: WalletCallTimeout, Redial: func() (*transport.Conn, error) {
		// the chain node closes idle sessions (netx.IdleTimeout): long-lived relays and agents redial
		tc, err := netx.DialContext(n.ctx, ep, n.Identity().Session, &id, n.obs, netx.DialBudget)
		if err == nil {
			n.observe("chain_reconnected", map[string]any{"chain_node": id.String(), "sid": hex.EncodeToString(tc.SID[:])})
		}
		return tc, err
	}}
	n.Wallet = node.NewWallet(n.Keys.Wallet, n.chainRPC, n.Params.ChainID)
	n.observe("chain_connected", map[string]any{"chain_node": id.String(), "sid": hex.EncodeToString(tc.SID[:])})
	return nil
}

// WaitForChain keeps a seeded daemon alive while discovery or its chain peer recovers.
func (n *Node) WaitForChain() error {
	return n.waitForChain(time.Minute)
}

func (n *Node) waitForChain(taskTimeout time.Duration) (err error) {
	if n.Cfg.Role == "agent" && n.Cfg.Task != "" {
		// An expired one-shot invocation is finished. Cancelling the node
		// interrupts its bootstrap, discovery and any dial already in flight.
		timer := time.AfterFunc(taskTimeout, n.cancel)
		defer func() {
			if !timer.Stop() {
				err = fmt.Errorf("agent task timed out after %s waiting for a chain node via seed %q: %w", taskTimeout, n.Cfg.SeedEndpoint, context.DeadlineExceeded)
			}
		}()
	}
	for {
		err := n.ConnectChain()
		if err == nil || n.Cfg.SeedEndpoint == "" {
			return err
		}
		select {
		case <-n.ctx.Done():
			return n.ctx.Err()
		case <-time.After(time.Second):
		}
	}
}

// ---------------- chain node ----------------

func RunChainNode(n *Node, stop *atomic.Bool) error {
	c, err := chain.New(n.Params)
	if err != nil {
		return err
	}
	n.Chain = c
	var store *chain.Store
	if n.Cfg.DataDir != "" {
		os.MkdirAll(n.Cfg.DataDir, 0o700)
		s, loaded, err := chain.OpenStore(filepath.Join(n.Cfg.DataDir, "blocks.jsonl"), c)
		if err != nil {
			return err
		}
		store = s
		n.observe("chain_loaded", map[string]any{"blocks": loaded, "height": c.Height()})
	}
	pn := p2p.NewWithSession(c, func() *ident.Session { return n.Identity().Session }, n.obs, n.observe, func() []*ident.AgentCard { return n.DHT.FindCap("role:chain") })
	pn.Context = n.ctx
	n.Handle("p2p", pn.Handle)
	svc := &node.ChainService{C: c, Log: n.observe, OnNewTx: pn.BroadcastTx}
	n.Handle("chain", svc.Handle)
	c.SetOnAccept(func(b *chain.Block) {
		if store != nil {
			if err := store.Append(b); err != nil {
				n.observe("store_error", map[string]any{"error": err.Error()})
			}
		}
		pn.Broadcast(b)
	})
	if n.Cfg.SeedEndpoint != "" {
		if err := n.JoinNetwork(); err != nil {
			return err
		}
		// Before the miner starts: never mine on a stale tip while catching up. A
		// miner starts only after a sync was observed to succeed (a peer's tip
		// reached); until then it waits, logging sync_waiting (A7 Medium 3).
		synced := pn.InitialSync()
		for n.Cfg.Mine && !synced && !stop.Load() {
			n.observe("sync_waiting", map[string]any{"height": c.Height(), "reason": "no peer tip reached yet; miner not started"})
			for i := 0; i < 10 && !stop.Load(); i++ {
				time.Sleep(SyncRetry / 10)
			}
			synced = pn.InitialSync()
		}
		tb, _ := c.Tip()
		n.observe("initial_sync", map[string]any{"height": c.Height(), "tip": tb.Header.Hash(), "synced": synced})
	} else {
		n.queuePublish()
	}
	go pn.Run(stop.Load)
	addr := chain.AddressOf(n.Keys.Wallet.Suite(), n.Keys.Wallet.Public())
	c.SetOnBlock(func(b *chain.Block, d int) {
		if d > 0 {
			n.observe("reorg", map[string]any{"depth": d, "new_tip": b.Header.Hash()})
		}
	})
	if !n.Cfg.Mine {
		for !stop.Load() {
			time.Sleep(200 * time.Millisecond)
		}
		return DumpChain(c, n.Cfg.ChainDump)
	}
	mineStop := stop
	if n.Cfg.MineFor > 0 {
		var ms atomic.Bool
		mineStop = &ms
		go func() {
			deadline := time.Now().Add(n.Cfg.MineFor)
			for !stop.Load() && time.Now().Before(deadline) {
				time.Sleep(100 * time.Millisecond)
			}
			ms.Store(true)
			n.observe("mining_stopped", map[string]any{"height": c.Height()})
		}()
	}
	go node.Miner(c, addr, mineStop, func(b *chain.Block) {
		ids := []chain.Hash{}
		for _, t := range b.Txs {
			ids = append(ids, t.ID())
		}
		n.observe("block_mined", map[string]any{"height": b.Header.Height, "hash": b.Header.Hash(), "txs": ids})
	})
	for !stop.Load() {
		time.Sleep(200 * time.Millisecond)
	}
	return DumpChain(c, n.Cfg.ChainDump)
}

// SyncRetry is how long a seeded miner waits between initial sync attempts.
var SyncRetry = 2 * time.Second

type ChainDump struct {
	Params *chain.Params  `json:"params"`
	Blocks []*chain.Block `json:"blocks"`
}

func DumpChain(c *chain.Chain, path string) error {
	b, err := json.Marshal(ChainDump{c.P, c.BestChain()})
	if err != nil {
		return err
	}
	return os.WriteFile(path, b, 0o644)
}

// ---------------- channel helpers ----------------

// OpenChannel opens a hash-chain channel to payee and waits for k confirmations.
func (n *Node) OpenChannel(payee chain.Address, deposit, unit uint64, label string) (*pay.Payer, error) {
	return n.openChannel(payee, deposit, unit, label, time.Time{}, new(Opening))
}

func (n *Node) openChannel(payee chain.Address, deposit, unit uint64, label string, openBefore time.Time, record *Opening) (*pay.Payer, error) {
	acct, err := n.Wallet.Account()
	if err != nil {
		return nil, err
	}
	p, err := n.openAt(acct, payee, deposit, unit, label, openBefore, record)
	if !errors.Is(err, node.ErrNonceConflict) {
		return p, err
	}
	acct, err = n.Wallet.Account()
	if err != nil {
		return nil, err
	}
	return n.openAt(acct, payee, deposit, unit, label, openBefore, record)
}

func (n *Node) openAt(acct node.AccountView, payee chain.Address, deposit, unit uint64, label string, openBefore time.Time, record *Opening) (*pay.Payer, error) {
	cid := chain.ChannelID(n.Wallet.Addr, acct.Nonce)
	master, err := readMasterSeed(n.Cfg.Name)
	if err != nil {
		return nil, err
	}
	channelKey := pqc.H("SRN-NODE-SEED", []byte("chan"), master)
	chSeed := pqc.KDF("chan-seed", channelKey[:], 32, cid[:])
	segN := uint64(SegN)
	if maxU := deposit / unit; maxU < segN { // consensus: chain length <= ceil(deposit/unit)
		segN = maxU
	}
	p := pay.NewPayer(cid, unit, deposit, segN, chSeed, n.Keys.Wallet)
	a := p.Anchor()
	tx := &chain.Tx{Type: chain.TxChannelOpen, Payee: &payee, Deposit: deposit, Unit: unit, Anchor: &a, ChainN: p.N(), Expiry: acct.Height + ChannelLife}
	p.Bind(n.Params.ChainID, chain.OpenCommit(n.Params.ChainID, cid, n.Wallet.Addr, payee, deposit, unit, a, p.N(), tx.Expiry))
	*record = Opening{}
	id, err := n.Wallet.SendAt(tx, acct, func(signed *chain.Tx) error {
		if !openBefore.IsZero() && !time.Now().Before(openBefore) {
			return errShortCircuit
		}
		*record = Opening{signed.ID(), cid, signed.Expiry, n.Wallet.Addr, n.Params.ChainID}
		if err := n.saveOpening(*record); err != nil {
			*record = Opening{}
			return fmt.Errorf("save opening record: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", label, err)
	}
	n.observe("channel_open_submitted", map[string]any{"label": label, "cid": cid, "txid": id, "payee": payee, "deposit": deposit, "unit": unit, "anchor": a, "n": p.N(), "expiry": tx.Expiry, "tx_size": tx.Size()})
	st, err := n.Wallet.WaitConfs(id, Confirmations, 3*time.Minute)
	if err != nil {
		return nil, fmt.Errorf("confirmation pending: %s: %w", record, err)
	}
	n.observe("channel_open_confirmed", map[string]any{"label": label, "cid": cid, "height": st.Height, "confirmations": st.Confs})
	return p, nil
}

// PayeeFor loads an on-chain channel and checks it pays us with enough confirmations.
func (n *Node) PayeeFor(cidHex string) (*pay.Payee, error) {
	var cid chain.Hash
	if err := cid.UnmarshalJSON([]byte(`"` + cidHex + `"`)); err != nil {
		return nil, err
	}
	ch, err := n.Wallet.Channel(cid)
	if err != nil {
		return nil, err
	}
	me := n.Wallet.Addr
	if ch.Payee != me || ch.Closed {
		return nil, errors.New("channel does not pay this node or is closed")
	}
	acct, err := n.Wallet.Account()
	if err != nil {
		return nil, err
	}
	if !confirmed(acct.Height, ch.Opened) {
		return nil, errors.New("channel open not yet confirmed")
	}
	if pastCutoff(acct.Height, ClaimMargin, ch.Expiry) { // payee policy: never serve a channel we could not claim (review C8)
		return nil, errors.New("channel too close to expiry to accept payments")
	}
	if v, ok := n.payees.Load(cid); ok {
		p := v.(*pay.Payee) // shared high-water mark across sessions
		if n.openKey(&p.Ch) == n.openKey(ch) {
			if p.Closed() {
				return nil, errors.New("channel is being claimed")
			}
			return p, nil
		}
		// Same cid, other funding terms: a reorg replaced the opening this payee
		// was built for. Its tokens cannot settle on this branch (A7 High 2).
		n.retirePayee(p, "channel terms superseded")
	}
	var payer node.AccountView
	if err := n.chainRPC.Call("chain.account", ch.Payer, &payer); err != nil {
		return nil, err
	}
	p, err := n.sharedPayee(*ch, payer.Suite, payer.Pub)
	if err != nil {
		return nil, err
	}
	if p.Closed() {
		return nil, errors.New("channel is being claimed")
	}
	return p, nil
}

// sharedPayee returns the one payee for ch, creating it from the token saved on
// disk (if any) before it can accept anything: after a restart a replayed lower
// token is refused and never overwrites the saved higher one (re-review R-H12).
//
// The payee is bound to the channel's open commitment (cid plus funding
// terms): a payee or saved token for another opening of the same cid is never
// reused. Such a token is moved to tokens/superseded/, and restored if the
// best chain returns to its opening (A7 High 2).
func (n *Node) sharedPayee(ch chain.Channel, payerSuite uint16, payerPub []byte) (*pay.Payee, error) {
	n.tokMu.Lock()
	defer n.tokMu.Unlock()
	if v, ok := n.payees.Load(ch.Cid); ok {
		p := v.(*pay.Payee)
		if n.openKey(&p.Ch) == n.openKey(&ch) {
			return p, nil
		}
		n.retirePayee(p, "channel terms superseded")
	}
	p := pay.NewPayee(n.Params.ChainID, n.Params.MaxCheckDepth, ch, payerSuite, payerPub)
	st, err := n.loadToken(ch.Cid)
	if err != nil {
		return nil, err // unreadable saved token: refuse the channel rather than risk losing it
	}
	if st != nil && n.openKey(&st.Channel) != n.openKey(&ch) {
		if err := n.quarantineToken(st); err != nil {
			return nil, err
		}
		st = nil
	}
	restored := false
	if st == nil {
		if st, err = n.readSavedToken(n.supersededPath(ch.Cid, n.openKey(&ch))); err != nil {
			return nil, err
		}
		restored = st != nil
	}
	if st != nil {
		if st.Token.Cid != ch.Cid {
			return nil, fmt.Errorf("saved token %s is for another channel", n.tokenPath(ch.Cid))
		}
		if _, err := p.Accept(st.Token); err != nil {
			return nil, fmt.Errorf("saved token for %s rejected: %w", ch.Cid, err)
		}
		if restored {
			src := n.supersededPath(ch.Cid, n.openKey(&ch))
			if err := renameDurable(src, n.tokenPath(ch.Cid)); err != nil {
				return nil, err
			}
			n.observe("token_restored", map[string]any{"cid": ch.Cid, "open": n.openKey(&ch), "units": st.Token.Units()})
		}
	}
	n.persistTokens(p)
	v, _ := n.payees.LoadOrStore(ch.Cid, p)
	if got := v.(*pay.Payee); n.openKey(&got.Ch) != n.openKey(&ch) {
		return nil, errors.New("channel terms changed concurrently; retry")
	}
	return v.(*pay.Payee), nil
}

// openKey identifies one opening of a channel: its open commitment, over the
// cid and every funding term. Two branches can share a cid (payer + nonce) and
// disagree on the terms (A7 High 2).
func (n *Node) openKey(ch *chain.Channel) chain.Hash { return ch.Commit(n.Params.ChainID) }

// retirePayee stops a payee whose opening the best chain no longer has.
func (n *Node) retirePayee(p *pay.Payee, reason string) {
	p.Close()
	if n.payees.CompareAndDelete(p.Ch.Cid, p) {
		n.observe("payee_retired", map[string]any{"cid": p.Ch.Cid, "open": n.openKey(&p.Ch), "reason": reason})
	}
}

// supersededPath holds a saved token whose opening left the best chain.
func (n *Node) supersededPath(cid, open chain.Hash) string {
	return filepath.Join(n.Cfg.DataDir, "tokens", "superseded", cid.String()+"."+open.String()+".json")
}

// quarantineToken moves a saved token for another opening of its cid aside.
func (n *Node) quarantineToken(st *savedToken) error {
	open := n.openKey(&st.Channel)
	dst := n.supersededPath(st.Channel.Cid, open)
	if err := renameDurable(n.tokenPath(st.Channel.Cid), dst); err != nil {
		return err
	}
	n.observe("token_quarantined", map[string]any{"cid": st.Channel.Cid, "open": open, "units": st.Token.Units(), "path": dst})
	return nil
}

// renameDurable moves a token file between directories so that a power cut
// leaves it in one of them: create the destination directory durably, rename,
// then fsync the destination directory before the source directory (A9-M4).
func renameDurable(src, dst string) error {
	dir := filepath.Dir(dst)
	if _, err := os.Stat(dir); errors.Is(err, os.ErrNotExist) {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
		if err := syncDir(filepath.Dir(dir)); err != nil {
			return err
		}
	}
	if err := os.Rename(src, dst); err != nil {
		return err
	}
	if err := syncDir(dir); err != nil {
		return err
	}
	if sd := filepath.Dir(src); sd != dir {
		return syncDir(sd)
	}
	return nil
}

// ClaimMargin is the payee policy deadline (blocks before expiry). With DeltaSafe = 0
// the TLA+ model requires margin >= 2 + M + R*(Dr+1+M) (formal/tla/RESULTS.md); the
// demo uses a generous constant, production derives it from spec §7.
const ClaimMargin = 60

// pastCutoff reports height+margin >= expiry without wrapping: a sum past the
// word maximum is past every expiry (A8 P1: the unchecked sum wrapped to 59 at
// the top height and reopened an expired channel to payments).
func pastCutoff(height, margin, expiry uint64) bool {
	sum, carry := bits.Add64(height, margin, 0)
	return carry != 0 || sum >= expiry
}

// confirmed reports that an open at height opened has Confirmations blocks at
// height, without wrapping.
func confirmed(height, opened uint64) bool {
	need, carry := bits.Add64(opened, Confirmations-1, 0)
	return carry == 0 && height >= need
}

// Watch claims automatically at the policy deadline if nobody closed the
// channel first, and retries a failed claim with backoff until it confirms or
// the consensus claim deadline passes (A7 High 4). It keeps watching the
// opening until that deadline (A8 P1): when the opening leaves the best chain
// and returns, it restores the archived voucher and claims; when a confirmed
// claim's branch is replaced by one that has the opening but not the claim, it
// claims again. When the watcher exits, a later Watch re-arms the opening.
func (n *Node) Watch(p *pay.Payee, label string) {
	key := n.openKey(&p.Ch)
	if _, dup := n.watched.LoadOrStore(key, true); dup {
		return // one watcher per opening, however many sessions or circuits use it
	}
	poll := n.Cfg.WatchPoll
	if poll <= 0 {
		poll = time.Second
	}
	go func() {
		defer n.watched.Delete(key)
		n.watch(p, label, key, poll)
	}()
}

const ClaimRetryMax = 30 * time.Second

func (n *Node) watch(p *pay.Payee, label string, key chain.Hash, poll time.Duration) {
	var backoff time.Duration
	deadlineLogged := false
	// away: p is not the shared payee of an opening on the best chain (it was
	// superseded, or it was rebuilt from a saved token at startup).
	v, ok := n.payees.Load(p.Ch.Cid)
	away := !ok || v.(*pay.Payee) != p
	claimOnly := p.Closed() // a recovered copy: it never serves, it only claims
	for {
		time.Sleep(max(poll, backoff))
		acct, err := n.Wallet.Account()
		if err != nil {
			continue
		}
		ch, err := n.Wallet.Channel(p.Ch.Cid)
		present := err == nil && n.openKey(ch) == key
		if pastCutoff(acct.Height, n.Params.DeltaSafe, p.Ch.Expiry) {
			if _, ok := p.Best(); ok && !(present && ch.Closed) {
				n.observe("claim_abandoned", map[string]any{"label": label, "cid": p.Ch.Cid, "height": acct.Height, "expiry": p.Ch.Expiry, "on_best_chain": present, "reason": "past the consensus claim deadline"})
			}
			return
		}
		if !present {
			if err == nil && !away { // another opening of this cid is on the best chain
				n.retirePayee(p, "channel terms superseded")
				n.observe("claim_watch_waiting", map[string]any{"label": label, "cid": p.Ch.Cid, "reason": "channel terms superseded"})
				away = true
			}
			continue // the opening can return before its expiry
		}
		if ch.Closed {
			// Claimed; a reorg can still undo that before expiry. Checked before
			// the restore below, so a closed channel is never reinstalled as a
			// serving payee (A9-H4).
			continue
		}
		if away {
			// The opening is on the best chain again: restore its archived voucher
			// into the shared payee, and claim at once.
			q, err := n.sharedPayee(*ch, p.PayerKey.Suite, p.PayerKey.Pub)
			if err != nil {
				n.observe("claim_watch_restore_failed", map[string]any{"label": label, "cid": p.Ch.Cid, "error": err.Error()})
				continue
			}
			// The shared payee may hold less than p: a memory-only node has no
			// archived file, so q starts empty. Never drop p's voucher (A9-H4).
			if tok, ok := p.Best(); ok {
				if qt, qok := q.Best(); !qok || qt.Units() < tok.Units() {
					if _, err := q.Accept(tok); err != nil {
						q = p // q is closing: claim with p, which holds the voucher
					}
				}
			}
			if claimOnly {
				q.Close()
			}
			p, away = q, false
			n.claimAgain(key, false)
			n.observe("claim_watch_resumed", map[string]any{"label": label, "cid": p.Ch.Cid, "open": key})
		}
		n.claimAgain(key, true) // a claim we saw confirm is not on this branch
		if _, ok := p.Best(); !ok {
			continue
		}
		atDeadline := pastCutoff(acct.Height, ClaimMargin, p.Ch.Expiry)
		if !atDeadline && !n.claimFailed(key) {
			continue
		}
		if atDeadline && !deadlineLogged {
			n.observe("claim_deadline_reached", map[string]any{"label": label, "height": acct.Height, "expiry": p.Ch.Expiry})
			deadlineLogged = true
		}
		if err := n.Claim(p, label); err != nil {
			backoff = min(max(2*backoff, time.Second), ClaimRetryMax)
			n.observe("claim_failed", map[string]any{"label": label, "error": err.Error(), "retry_in_ms": backoff.Milliseconds()})
			continue
		}
		backoff = 0
	}
}

// claimState serializes claims of one opening. done: a claim confirmed (or the
// channel was found closed); failed: the last attempt failed and the watcher
// retries; txid: the last claim tx submitted, reconciled before resubmitting.
type claimState struct {
	mu     sync.Mutex
	done   bool
	failed bool
	txid   chain.Hash
}

func (n *Node) claimStateFor(p *pay.Payee) *claimState {
	v, _ := n.claims.LoadOrStore(n.openKey(&p.Ch), &claimState{})
	return v.(*claimState)
}

func (n *Node) claimFailed(key chain.Hash) bool {
	v, ok := n.claims.Load(key)
	if !ok {
		return false
	}
	cs := v.(*claimState)
	cs.mu.Lock()
	defer cs.mu.Unlock()
	return cs.failed && !cs.done
}

// claimAgain marks an opening's claim as due now. With onlyDone it acts only
// on a claim recorded as done: the caller saw the opening open on the best
// chain, so that claim is not on it (a reorg removed it). A claim in flight
// holds the lock and is left alone.
func (n *Node) claimAgain(key chain.Hash, onlyDone bool) {
	v, _ := n.claims.LoadOrStore(key, &claimState{})
	cs := v.(*claimState)
	if !cs.mu.TryLock() {
		return
	}
	defer cs.mu.Unlock()
	if onlyDone && !cs.done {
		return
	}
	if cs.done {
		n.observe("claim_reverted", map[string]any{"open": key, "txid": cs.txid})
	}
	cs.done, cs.failed = false, true
}

// Claim settles a channel at most once, but an empty session or a transient
// failure never blocks a later claim (independent review C7).
func (n *Node) Claim(p *pay.Payee, label string) error {
	cs := n.claimStateFor(p)
	cs.mu.Lock()
	defer cs.mu.Unlock()
	if cs.done {
		return nil
	}
	if _, ok := p.Best(); !ok {
		n.observe("claim_skipped", map[string]any{"label": label, "reason": "no payments received yet"})
		return nil
	}
	p.Close() // nothing is accepted (or served) after the claim decision (re-review R-C5)
	if err := n.claim(p, label, cs); err != nil {
		cs.failed = true
		return err
	}
	cs.done, cs.failed = true, false
	return nil
}

// AcceptingPayments reports whether the channel is still before our claim
// deadline, not being claimed by us, and still open on chain with the terms
// this payee was built for (re-review R-C5, A7 High 2).
func (n *Node) AcceptingPayments(p *pay.Payee) bool {
	if p.Closed() {
		return false
	}
	acct, err := n.Wallet.Account()
	if err != nil || pastCutoff(acct.Height, ClaimMargin, p.Ch.Expiry) {
		return false
	}
	ch, err := n.Wallet.Channel(p.Ch.Cid)
	if err != nil {
		return false
	}
	if n.openKey(ch) != n.openKey(&p.Ch) {
		n.retirePayee(p, "channel terms superseded")
		return false
	}
	if ch.Closed {
		p.Close()
		return false
	}
	return true
}

var errSuperseded = errors.New("claim: channel terms superseded on the best chain")

// claim submits (or resumes) the claim of the best token and waits for it to
// confirm. A previous attempt's tx is reconciled first: it may have been mined
// after we stopped waiting, and must not be submitted twice.
func (n *Node) claim(p *pay.Payee, label string, cs *claimState) error {
	tok, ok := p.Best()
	if !ok {
		n.observe("claim_skipped", map[string]any{"label": label, "reason": "no payments received"})
		return nil
	}
	before, _ := n.Wallet.Account()
	cid := tok.Cid
	id := cs.txid
	resumed := false
	if id != (chain.Hash{}) {
		st, err := n.Wallet.TxStatus(id)
		if err != nil {
			return err
		}
		resumed = st.Included
	}
	if !resumed {
		ch, err := n.Wallet.Channel(cid)
		if err != nil {
			return err
		}
		if n.openKey(ch) != n.openKey(&p.Ch) {
			return errSuperseded
		}
		if ch.Closed {
			n.observe("claim_reconciled", map[string]any{"label": label, "cid": cid, "reason": "channel already closed", "claimed_units": ch.ClaimedUnits, "closed_height": ch.ClosedHeight})
			return nil
		}
		pre := tok.Preimage
		tx := &chain.Tx{Type: chain.TxChannelClaim, Cid: &cid, Checkpoint: tok.Checkpoint, Depth: tok.Depth, Preimage: &pre}
		if id, err = n.Wallet.Send(tx); err != nil {
			return err
		}
		cs.txid = id
		n.observe("claim_submitted", map[string]any{"label": label, "cid": cid, "txid": id, "units": tok.Units(), "token": tok})
	}
	st, err := n.Wallet.WaitConfs(id, Confirmations, 3*time.Minute)
	if err != nil {
		return err
	}
	after, _ := n.Wallet.Account()
	ch, _ := n.Wallet.Channel(cid)
	n.observe("claim_confirmed", map[string]any{"label": label, "cid": cid, "txid": id, "height": st.Height, "balance_before": before.Balance, "balance_after": after.Balance, "channel": ch})
	return nil
}

// ---------------- relay ----------------

// RelayCallTimeout bounds the relay control RPCs (agent.inbound, relay.listen)
// so a silent peer cannot hang a handler or a NAT pool slot (re-review R-H9).
var RelayCallTimeout = 10 * time.Second

// parkedSess is one NAT session parked at this relay. A watcher goroutine reads
// from it while it is parked: a parked peer never sends, so any read result
// (EOF, reset, data) means the session is dead and it is dropped at once
// (re-review R-M6: a write probe succeeds into the kernel buffer after FIN).
type parkedSess struct {
	c        *transport.Conn
	webUntil uint64        // expiry of the web card verified for this session, zero for legacy parking
	taken    bool          // handed to a circuit; the watcher must not drop it
	done     chan struct{} // watcher exited
	err      error         // watcher's read result
}

func RunRelay(n *Node) error {
	// Parked NAT sessions: owned by this relay instance (review H9: was a package global).
	limits := relay.DefaultWebLimits()
	if n.Cfg.FreeWeb != nil {
		limits = *n.Cfg.FreeWeb
	}
	if err := limits.Validate(); err != nil {
		return err
	}
	var pmu sync.Mutex
	freeBySite := make(map[ident.ID]int)
	freeTotal := 0
	budget := relay.NewWebBudget(limits)
	parked := map[ident.ID][]*parkedSess{}
	reserved := map[ident.ID]int{} // slots promised to in-flight relay.listen calls
	totalParked, totalReserved := 0, 0
	// One live circuit per channel, keyed by the canonical channel id, never the
	// client's hex spelling (re-review R-H1).
	active := map[chain.Hash]bool{}
	// Per-opening byte/payment totals carried across sequential circuits: a
	// channel gets one credit window, not one per circuit (re-review R-H1).
	// Keyed by open commitment, so superseded terms start over (A7 High 2).
	used := map[chain.Hash]relayUsage{}
	// Across restarts (A7 High 3): with a data directory the meter persists a
	// byte reservation before it forwards; without one, a channel that was
	// already payable when this relay started may have used credit in an earlier
	// run that cannot be recovered, so it is refused.
	startHeight := ^uint64(0)
	if n.Cfg.DataDir == "" {
		for i := 0; i < 5; i++ {
			if acct, err := n.Wallet.Account(); err == nil {
				startHeight = acct.Height
				break
			}
			time.Sleep(time.Second)
		}
	}
	park := func(id ident.ID, c *transport.Conn, webUntil uint64) {
		ps := &parkedSess{c: c, webUntil: webUntil, done: make(chan struct{})}
		pmu.Lock()
		reserved[id]--
		if reserved[id] == 0 {
			delete(reserved, id)
		}
		totalReserved--
		parked[id] = append(parked[id], ps)
		totalParked++
		pmu.Unlock()
		n.observe("session_parked", map[string]any{"peer": id.String()})
		go func() {
			_, err := c.ReadRecord()
			pmu.Lock()
			ps.err = err
			if !ps.taken {
				for i, x := range parked[id] {
					if x == ps {
						parked[id] = append(parked[id][:i], parked[id][i+1:]...)
						totalParked--
						break
					}
				}
				if len(parked[id]) == 0 {
					delete(parked, id)
				}
				c.Close()
			}
			pmu.Unlock()
			close(ps.done)
		}()
	}
	takeParked := func(id ident.ID, wake string) *transport.Conn {
		for {
			pmu.Lock()
			// Keep a parked slot for paid circuits while serving free quote requests.
			pool := parked[id]
			// Reserve the longest-lived connection for paid traffic. Consuming
			// an older quote leg also lets the NAT service park a replacement.
			best := -1
			eligible := 0
			for i, p := range pool {
				if wake == "TERMS" && p.webUntil != 0 {
					continue
				}
				if wake == "WEB" && p.webUntil < uint64(time.Now().Unix()) {
					continue
				}
				eligible++
				if best < 0 || wake == "TERMS" && p.c.Expires().Before(pool[best].c.Expires()) || wake == "CIRCUIT" && p.c.Expires().After(pool[best].c.Expires()) {
					best = i
				}
			}
			if best < 0 || wake == "TERMS" && eligible < 2 {
				pmu.Unlock()
				return nil
			}
			ps := pool[best]
			parked[id] = append(pool[:best], pool[best+1:]...)
			if len(parked[id]) == 0 {
				delete(parked, id)
			}
			totalParked--
			ps.taken = true
			pmu.Unlock()
			// Stop the watcher (a parked peer sends nothing, so no record is cut).
			ps.c.SetReadDeadline(time.Now())
			<-ps.done
			ps.c.SetReadDeadline(time.Time{})
			ps.c.SetWriteDeadline(time.Now().Add(RelayCallTimeout))
			if errors.Is(ps.err, os.ErrDeadlineExceeded) && ps.c.WriteRecord([]byte(wake)) == nil {
				ps.c.SetWriteDeadline(time.Time{}) // wake the parked side
				return ps.c
			}
			ps.c.Close()
		}
	}
	n.mu.Lock()
	n.relayHandler = func(session *ident.Session, conn *transport.Conn, op string, body json.RawMessage) (any, error) {
		peer := conn.Peer
		if op == "relay.listen" {
			id := peer.ID()
			var webUntil uint64
			reply := "parked"
			if len(body) != 0 && string(body) != "null" {
				if len(body) > dht.MaxCardBytes {
					return nil, errors.New("relay: invalid parked web card")
				}
				card, err := netx.Decode[ident.AgentCard](body)
				if err != nil || card.Role != "web" || !card.IDPuzzleOK() || !bytes.Equal(card.Cert, peer.Encode()) ||
					card.Endpoint != "relay:"+session.ID().String()+"@"+n.Identity().Card.Endpoint {
					return nil, errors.New("relay: invalid parked web card")
				}
				if _, err := card.Verify(uint64(time.Now().Unix()), n.DHT.Pol); err != nil {
					return nil, errors.New("relay: invalid parked web card")
				}
				if limits.Total == 0 || limits.PerSite == 0 {
					return nil, errors.New("relay: free web circuit limit reached")
				}
				reply = webParkedReply
				webUntil = min(card.Expiry, peer.NotAfter)
			}
			pmu.Lock()
			if len(parked[id])+reserved[id] >= MaxParkedPerPeer || totalParked+totalReserved >= MaxParkedTotal {
				pmu.Unlock()
				return nil, errors.New("relay: too many parked sessions")
			}
			reserved[id]++ // reserve before replying: no check-then-act race
			totalReserved++
			pmu.Unlock()
			return netx.Hijack{Reply: reply, Take: func(c *transport.Conn) { park(id, c, webUntil) }}, nil
		}
		if op == "relay.terms" {
			q, err := netx.Decode[termsQuery](body)
			if err != nil {
				return nil, err
			}
			c := takeParked(q.Target, "TERMS")
			if c == nil {
				return nil, errors.New("service unavailable")
			}
			defer c.Close()
			var rep termsReply
			err = (&netx.Client{C: c, Timeout: RelayCallTimeout}).Call("agent.terms", q, &rep)
			return rep, err
		}
		if op == "relay.web" {
			req, err := netx.Decode[struct {
				TargetID string `json:"target_id"`
			}](body)
			if err != nil {
				return nil, err
			}
			target, err := ident.ParseID(req.TargetID)
			if err != nil {
				return nil, err
			}
			pmu.Lock()
			if freeTotal >= limits.Total || freeBySite[target] >= limits.PerSite {
				pmu.Unlock()
				return nil, errors.New("relay: free web circuit limit reached")
			}
			allowance := budget.Hold(target, relay.WebHandshakeReserve)
			if allowance == nil {
				pmu.Unlock()
				return nil, errors.New("relay: free web circuit limit reached")
			}
			freeTotal++
			freeBySite[target]++
			pmu.Unlock()
			release := func() {
				pmu.Lock()
				allowance.Close()
				freeTotal--
				freeBySite[target]--
				if freeBySite[target] == 0 {
					delete(freeBySite, target)
				}
				pmu.Unlock()
			}
			site := takeParked(target, "WEB")
			if site == nil {
				release()
				return nil, errors.New("relay: web site is not parked here")
			}
			if !n.beginCircuit() {
				site.Close()
				release()
				return nil, context.Canceled
			}
			conn.SetWriteDeadline(time.Now().Add(limits.Idle)) // bound the acknowledgement while the slot is reserved
			return netx.Hijack{Reply: "ok", Take: func(visitor *transport.Conn) {
				defer n.circuits.Done()
				defer release()
				visitor.SetWriteDeadline(time.Time{})
				relay.SpliceWeb(visitor, site, limits, allowance.Reserve)
			}}, nil
		}
		if op != "relay.open" {
			return nil, errors.New("relay: unknown op")
		}
		req, err := netx.Decode[relay.OpenReq](body)
		if err != nil {
			return nil, err
		}
		payee, err := n.PayeeFor(req.Cid)
		if err != nil {
			return nil, fmt.Errorf("relay: payment channel: %w", err)
		}
		cid, key := payee.Ch.Cid, n.openKey(&payee.Ch)
		tid, err := ident.ParseID(req.TargetID)
		if err != nil {
			return nil, err
		}
		pmu.Lock()
		if active[cid] {
			pmu.Unlock()
			return nil, errors.New("relay: channel already has an active circuit")
		}
		active[cid] = true
		prev, known := used[key]
		pmu.Unlock()
		if !known {
			// First circuit on this opening in this run: restore what earlier runs used.
			if prev, err = n.relayPriorUsage(payee, startHeight); err != nil {
				pmu.Lock()
				delete(active, cid)
				pmu.Unlock()
				return nil, err
			}
		}
		opened := false
		release := func() { pmu.Lock(); delete(active, cid); pmu.Unlock() }
		defer func() {
			if !opened {
				release()
			}
		}()
		var bconn *transport.Conn
		if strings.HasPrefix(req.TargetEndpoint, "relay:") {
			// Target is behind NAT and parked sessions with us: use one, never dial.
			bconn = takeParked(tid, "CIRCUIT")
			if bconn == nil {
				return nil, errors.New("relay: target has no parked session here")
			}
		} else {
			bconn, err = netx.DialContext(n.ctx, req.TargetEndpoint, n.Identity().Session, &tid, n.obs, netx.DialBudget)
			if err != nil {
				return nil, fmt.Errorf("relay: dial target: %w", err)
			}
			if err := (&netx.Client{C: bconn}).CallTimeout("agent.inbound", map[string]string{"relay": n.Identity().Session.ID().String()}, nil, RelayCallTimeout); err != nil {
				bconn.Close()
				return nil, err
			}
		}
		circuit := hex.EncodeToString(pqc.KDF("circuit", bconn.SID[:], 8))
		reply := relayOpenReply{Circuit: circuit}
		if req.WantLegExpiry {
			reply.Expires = bconn.Expires().Unix()
			reply.Signature, err = session.Sign("relay-leg-expiry", reply.message(conn.SID, req))
			if err != nil {
				bconn.Close()
				return nil, err
			}
		} else if time.Until(bconn.Expires()) < n.payerWindow() {
			bconn.Close()
			return nil, errShortCircuit
		}
		m := relay.NewMeter(n.Cfg.PricePerKiB, payee.Ch.Unit, 256<<10)
		m.Deposit = payee.Ch.Deposit
		m.Up, m.Down, m.PaidUnits, m.Reserved = prev.up, prev.down, prev.paid, prev.reserved
		if n.Cfg.DataDir != "" {
			m.Reserve = func(total uint64) error { return n.saveRelayUsage(payee, total) }
		}
		n.Watch(payee, "relay")
		if !n.beginCircuit() {
			bconn.Close()
			return nil, context.Canceled
		}
		opened = true
		return netx.Hijack{Reply: reply, Take: func(a *transport.Conn) {
			n.observe("circuit_open", map[string]any{"circuit": circuit, "payer_session": peer.ID().String(), "target": req.TargetID, "cid": cid.String(),
				"rb_sid": hex.EncodeToString(bconn.SID[:]), "price_per_kib": n.Cfg.PricePerKiB, "unit": payee.Ch.Unit, "credit_window": 256 << 10,
				"prior_bytes": prev.up + prev.down, "prior_paid_units": prev.paid})
			go func() {
				defer n.circuits.Done()
				defer release()
				suspended := relay.Splice(a, bconn, m, func(t pay.Token) (uint64, error) {
					if !n.AcceptingPayments(payee) {
						return 0, errors.New("channel past the claim deadline or closing")
					}
					return payee.Accept(t)
				}, n.observe)
				up, down, paid := m.Snapshot()
				pmu.Lock()
				used[key] = relayUsage{up, down, paid, m.ReservedBytes()}
				pmu.Unlock()
				n.observe("circuit_closed", map[string]any{"circuit": circuit, "bytes_up": up, "bytes_down": down, "paid_units": paid,
					"owed_units": relay.UnitsFor(up+down, n.Cfg.PricePerKiB, payee.Ch.Unit)})
				if suspended {
					return
				} // Watch still claims before the channel deadline.
				if err := n.Claim(payee, "relay"); err != nil {
					n.observe("claim_failed", map[string]any{"label": "relay", "error": err.Error()})
				}
				if payee.Closed() { // claimed: the channel can never open another circuit
					pmu.Lock()
					delete(used, key)
					pmu.Unlock()
				}
			}()
		}}, nil
	}
	n.mu.Unlock()
	<-n.ctx.Done()
	n.Close()
	return nil
}

// relayUsage is a relay's meter state for one channel opening.
type relayUsage struct{ up, down, paid, reserved uint64 }

// savedRelayUsage is the on-disk byte reservation for one opening: at least
// every byte the relay forwarded on it, written before the bytes moved.
type savedRelayUsage struct {
	Cid           chain.Hash `json:"cid"`
	Open          chain.Hash `json:"open"`
	ReservedBytes uint64     `json:"reserved_bytes"`
}

// relayUsagePath is the reservation file of one opening, keyed by its open
// commitment like the payee's archived tokens: two openings of a cid on
// different branches never share a record (A8 R2).
func (n *Node) relayUsagePath(cid, open chain.Hash) string {
	return filepath.Join(n.Cfg.DataDir, "relay-usage", cid.String()+"."+open.String()+".json")
}

// legacyRelayUsagePath is the pre-A8 record, one per cid; still read so an
// upgraded relay keeps counting what it reserved under the old layout.
func (n *Node) legacyRelayUsagePath(cid chain.Hash) string {
	return filepath.Join(n.Cfg.DataDir, "relay-usage", cid.String()+".json")
}

// saveRelayUsage durably records a byte reservation; a failed write or sync
// is a failed save, so the meter admits nothing on it (A8 R3).
func (n *Node) saveRelayUsage(p *pay.Payee, total uint64) error {
	open := n.openKey(&p.Ch)
	b, err := json.Marshal(savedRelayUsage{p.Ch.Cid, open, total})
	if err != nil {
		return err
	}
	return writeDurable(n.relayUsagePath(p.Ch.Cid, open), b)
}

// relayPriorUsage is the conservative meter state a relay starts from for an
// opening it has not served in this run (A7 High 3). With a data directory:
// the saved reservation for this opening counts as forwarded (it bounds what an
// earlier run forwarded), and paid units are the saved token's. Without one: a
// channel that could already be paid before this relay started (open confirmed
// at startHeight) is refused, since an earlier run may have spent its window.
func (n *Node) relayPriorUsage(p *pay.Payee, startHeight uint64) (relayUsage, error) {
	var u relayUsage
	if tok, ok := p.Best(); ok {
		u.paid = tok.Units()
	}
	if n.Cfg.DataDir == "" {
		if confirmed(startHeight, p.Ch.Opened) {
			return u, errors.New("relay: channel was payable before this relay started and its earlier usage is unrecoverable (no -data directory)")
		}
		return u, nil
	}
	open := n.openKey(&p.Ch)
	for _, path := range []string{n.relayUsagePath(p.Ch.Cid, open), n.legacyRelayUsagePath(p.Ch.Cid)} {
		b, err := os.ReadFile(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return u, fmt.Errorf("relay: usage record: %w", err)
		}
		var rec savedRelayUsage
		if err := json.Unmarshal(b, &rec); err != nil {
			return u, fmt.Errorf("relay: usage record %s: %w", path, err)
		}
		if rec.Cid != p.Ch.Cid {
			return u, fmt.Errorf("relay: usage record %s is for another channel", path)
		}
		if rec.Open == open { // a legacy record may hold another opening of this cid
			u.reserved = max(u.reserved, rec.ReservedBytes)
		}
	}
	u.up = u.reserved
	return u, nil
}

// writeDurable replaces path with b so that a power cut leaves either the old
// or the new content: write a temp file, fsync it, rename, fsync the directory.
// Any failure, including a failed sync, is returned (A8 R3).
func writeDurable(path string, b []byte) error {
	dir := filepath.Dir(path)
	if _, err := os.Stat(dir); errors.Is(err, os.ErrNotExist) {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
		if err := syncDir(filepath.Dir(dir)); err != nil {
			return err
		}
	}
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if err == nil {
		err = syncFile(f)
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		os.Remove(tmp)
		return err
	}
	return syncDir(dir)
}

// syncFile and syncDir are the durability barriers (replaceable in tests). On
// macOS (*os.File).Sync issues F_FULLFSYNC.
var (
	syncFile = func(f *os.File) error { return f.Sync() }
	syncDir  = func(dir string) error {
		d, err := os.Open(dir)
		if err != nil {
			return err
		}
		err = d.Sync()
		if cerr := d.Close(); err == nil {
			err = cerr
		}
		return err
	}
)

// QueryStatus dials a chain node (pinned to its identity, by name or hex id) with a
// throwaway identity and returns its tip and, optionally, an account balance.
func QueryStatus(name, idHex, addr, account string) (uint64, string, uint64, error) {
	var id ident.ID
	var err error
	if idHex != "" {
		id, err = ident.ParseID(idHex)
	} else {
		id, err = RootID(name)
	}
	if err != nil {
		return 0, "", 0, err
	}
	seed := make([]byte, 32)
	rand.Read(seed)
	r, err := ident.NewRoot(pqc.SigHybFast, seed)
	if err != nil {
		return 0, "", 0, err
	}
	s, err := ident.NewSession(r, time.Hour)
	if err != nil {
		return 0, "", 0, err
	}
	tc, err := netx.Dial(addr, s, &id, nil)
	if err != nil {
		return 0, "", 0, err
	}
	defer tc.Close()
	cl := &netx.Client{C: tc, Timeout: WalletCallTimeout}
	var tip struct {
		Height uint64     `json:"height"`
		Hash   chain.Hash `json:"hash"`
	}
	if err := cl.Call("p2p.tip", nil, &tip); err != nil {
		return 0, "", 0, err
	}
	var bal uint64
	if account != "" {
		var a chain.Address
		if err := a.UnmarshalJSON([]byte(`"` + account + `"`)); err != nil {
			return 0, "", 0, err
		}
		var v node.AccountView
		if err := cl.Call("chain.account", a, &v); err != nil {
			return 0, "", 0, err
		}
		bal = v.Balance
	}
	return tip.Height, tip.Hash.String(), bal, nil
}

// savedToken is what a payee stores per channel so a restart can still claim.
type savedToken struct {
	Channel    chain.Channel `json:"channel"`
	PayerSuite uint16        `json:"payer_suite"`
	PayerPub   []byte        `json:"payer_pub"`
	Token      pay.Token     `json:"token"`
}

func (n *Node) tokenPath(cid chain.Hash) string {
	return filepath.Join(n.Cfg.DataDir, "tokens", cid.String()+".json")
}

// persistTokens durably writes every improved token before the payee accepts
// it; a failed write or sync rejects the token, so nothing is served on it
// (A8 R3).
func (n *Node) persistTokens(p *pay.Payee) {
	if n.Cfg.DataDir == "" {
		return
	}
	p.OnBest = func(t pay.Token) error {
		b, err := json.Marshal(savedToken{p.Ch, p.PayerKey.Suite, p.PayerKey.Pub, t})
		if err != nil {
			return err
		}
		return writeDurable(n.tokenPath(p.Ch.Cid), b)
	}
}

// loadToken reads the saved token for cid; (nil, nil) when there is none.
func (n *Node) loadToken(cid chain.Hash) (*savedToken, error) {
	return n.readSavedToken(n.tokenPath(cid))
}

// readSavedToken reads a saved token file; (nil, nil) when there is none or the
// node keeps no data directory.
func (n *Node) readSavedToken(path string) (*savedToken, error) {
	if n.Cfg.DataDir == "" {
		return nil, nil
	}
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var st savedToken
	if err := json.Unmarshal(b, &st); err != nil {
		return nil, fmt.Errorf("saved token %s: %w", path, err)
	}
	return &st, nil
}

// RecoverClaims settles every channel we hold a saved token for that is still
// open on chain, and watches every saved opening until its claim deadline: the
// archived tokens of superseded openings too, since such an opening can return
// to the best chain, and claimed ones, since a reorg can undo a claim (A8 P1).
func (n *Node) RecoverClaims(label string) int {
	if n.Cfg.DataDir == "" {
		return 0
	}
	files, _ := filepath.Glob(filepath.Join(n.Cfg.DataDir, "tokens", "*.json"))
	archived, _ := filepath.Glob(filepath.Join(n.Cfg.DataDir, "tokens", "superseded", "*.json"))
	label += "-recovered"
	claimed := 0
	seen := map[chain.Hash]bool{} // open commitments
	for _, f := range append(files, archived...) {
		st, err := n.readSavedToken(f)
		if err != nil || st == nil {
			continue
		}
		open := n.openKey(&st.Channel)
		if seen[open] {
			continue
		}
		seen[open] = true
		ch, err := n.Wallet.Channel(st.Channel.Cid)
		if err != nil || n.openKey(ch) != open || ch.Closed {
			// Not claimable on the best chain now. Watch a detached copy: the
			// watcher restores and claims it if the opening returns or reopens.
			p := pay.NewPayee(n.Params.ChainID, n.Params.MaxCheckDepth, st.Channel, st.PayerSuite, st.PayerPub)
			if _, err := p.Accept(st.Token); err != nil {
				n.observe("recover_rejected", map[string]any{"cid": st.Channel.Cid, "path": f, "error": err.Error()})
				continue
			}
			p.Close() // never serves; only claims
			n.Watch(p, label)
			continue
		}
		// The shared payee: a session that opened this channel since the restart
		// stops accepting the moment the recovered claim starts (re-review R-H12).
		p, err := n.sharedPayee(*ch, st.PayerSuite, st.PayerPub)
		if err != nil {
			n.observe("recover_rejected", map[string]any{"cid": st.Channel.Cid, "error": err.Error()})
			continue
		}
		if _, ok := p.Best(); !ok {
			continue
		}
		n.observe("recover_claim", map[string]any{"cid": st.Channel.Cid, "units": st.Token.Units()})
		if err := n.Claim(p, label); err == nil {
			claimed++
		} else {
			// A transient failure here must not lose the settlement: the watcher
			// retries until the claim confirms or the deadline passes (A7 High 4).
			n.observe("claim_failed", map[string]any{"label": label, "error": err.Error()})
		}
		n.Watch(p, label)
	}
	return claimed
}

// MaxParkedPerPeer bounds parked NAT sessions a relay holds for one identity.
const MaxParkedPerPeer = 4

// MaxParkedTotal bounds parked sessions a relay holds across all identities.
const MaxParkedTotal = 1024

// parkNAT tries signed discovery cards in order. A candidate web card is
// private to the parking request until the relay acknowledges relay.web.
func (n *Node) parkNAT(relays []*ident.AgentCard) (*transport.Conn, *ident.AgentCard, ident.ID, error) {
	for _, r := range relays {
		cert, err := ident.DecodeCert(r.Cert)
		if err != nil || r.Role != "relay" {
			continue
		}
		addr := r.Endpoint
		if !n.Cfg.AllowPrivateRelays {
			if addr, err = web.PublicEndpointContext(n.ctx, addr); err != nil {
				continue
			}
		}
		rid := cert.ID()
		own := n.Identity()
		tc, err := netx.DialContext(n.ctx, addr, own.Session, &rid, n.obs, netx.DialBudget)
		if err != nil {
			continue
		}
		ep := "relay:" + rid.String() + "@" + r.Endpoint
		var card *ident.AgentCard
		if own.Card.Role == "web" {
			candidate := *own.Card
			candidate.Endpoint = ep
			if err := candidate.SignWith(own.Session); err != nil {
				tc.Close()
				return nil, nil, rid, err
			}
			card = &candidate
		}
		var reply string
		rpc := &netx.Client{C: tc, Timeout: RelayCallTimeout, MaxResponse: 1024}
		if err := rpc.Call("relay.listen", card, &reply); err != nil || card != nil && reply != webParkedReply {
			tc.Close()
			continue
		}
		if card != nil {
			tc.SetReadDeadline(time.Unix(int64(card.ValidUntil()), 0))
		}
		return tc, r, rid, nil
	}
	return nil, nil, ident.ID{}, errors.New("nat: no available compatible relay")
}

const webParkedReply = "parked:relay.web"

// The two workers share a retry deadline. A second failure in the same
// cooling-off period does not advance the exponent a second time.
type natRetry struct {
	delay time.Duration
	next  time.Time
}

func (r *natRetry) failed(now time.Time) {
	if now.Before(r.next) {
		return
	}
	r.delay = min(time.Minute, max(time.Second, 2*r.delay))
	r.next = now.Add(r.delay - time.Duration(prand.Int64N(int64(r.delay/4))))
}

// natEndpointSigned reports whether both the renewal target and the signed card
// already carry endpoint, so re-advertising it would change nothing.
func (n *Node) natEndpointSigned(endpoint string) bool {
	n.identityMu.Lock()
	defer n.identityMu.Unlock()
	return n.natEndpoint == endpoint && n.Identity().Card.Endpoint == endpoint
}

func (n *Node) setNATEndpoint(endpoint string) error {
	own, err := n.refreshIdentity(false, endpoint)
	if err != nil {
		n.observe("identity_refresh_failed", map[string]any{"error": err.Error()})
		return err
	}
	n.queuePublish()
	n.observe("nat_endpoint", map[string]any{"endpoint": endpoint, "card": own.Card})
	return nil
}

// Both legs park at the same endpoint. The dial lock covers discovery and
// connection setup. A lost leg can withdraw its endpoint while a dial is pending.
func (n *Node) enableNAT(serve func(*transport.Conn, ident.ID)) error {
	var dialMu, mu sync.Mutex
	var selected *ident.AgentCard
	var selectedID ident.ID
	var legs int
	var retry natRetry
	reset := make(chan struct{}, 1) // wakes a worker waiting on a retry deadline that was just cleared
	advertise := func(endpoint string) error {
		if n.natEndpointSigned(endpoint) {
			return nil
		}
		return n.setNATEndpoint(endpoint)
	}

	dial := func(rediscover, occupied bool) (*transport.Conn, *ident.AgentCard, ident.ID, error) {
		if selected != nil && (occupied || !rediscover) && selected.ValidUntil() > uint64(time.Now().Unix()) {
			tc, card, rid, err := n.parkNAT([]*ident.AgentCard{selected})
			if err == nil || occupied {
				return tc, card, rid, err
			}
		}
		cards := n.DHT.FindCapContext(n.ctx, "role:relay")
		for i, c := range cards {
			cert, err := ident.DecodeCert(c.Cert)
			if err != nil || cert.ID() != selectedID {
				continue
			}
			if occupied && c.Endpoint == selected.Endpoint {
				return n.parkNAT(cards[i : i+1])
			}
			// On rediscovery, prefer the last relay at its latest address.
			copy(cards[1:i+1], cards[:i])
			cards[0] = c
			break
		}
		if occupied {
			return nil, nil, ident.ID{}, errors.New("nat: waiting for remaining leg at previous endpoint")
		}
		return n.parkNAT(cards)
	}
	park := func(rediscover bool) (*transport.Conn, ident.ID, error) {
		dialMu.Lock()
		defer dialMu.Unlock()
		mu.Lock()
		for time.Now().Before(retry.next) {
			wait := time.Until(retry.next)
			mu.Unlock()
			select {
			case <-n.ctx.Done():
				return nil, ident.ID{}, n.ctx.Err()
			case <-time.After(wait):
			case <-reset:
			}
			mu.Lock()
		}
		occupied := legs > 0
		mu.Unlock()

		tc, card, rid, err := dial(rediscover, occupied)
		mu.Lock()
		defer mu.Unlock()
		if err == nil && legs == 0 {
			if err = advertise("relay:" + rid.String() + "@" + card.Endpoint); err != nil {
				tc.Close()
			}
		}
		if err != nil {
			retry.failed(time.Now())
			if legs == 0 {
				// No leg is parked anywhere: stop advertising a relay that can't reach us.
				advertise("nat-pending")
			}
			return nil, rid, err
		}
		legs++
		selected, selectedID = card, rid
		return tc, rid, nil
	}
	unpark := func(since time.Time, failed bool) {
		mu.Lock()
		defer mu.Unlock()
		if time.Since(since) >= 30*time.Second {
			retry = natRetry{}
			select {
			case reset <- struct{}{}:
			default:
			}
		}
		if failed {
			retry.failed(time.Now())
		}
		legs--
		// A leg handed to a visitor or a paid call leaves the relay usable, so the
		// endpoint stays advertised (live terms keep matching the quoted relay).
		// Only a lost leg withdraws it.
		if legs == 0 && failed {
			advertise("nat-pending")
		}
	}
	ready := make(chan struct{})
	markReady := sync.OnceFunc(func() { close(ready) })
	for range 2 {
		if !n.beginCircuit() {
			return n.ctx.Err()
		}
		go func() {
			defer n.circuits.Done()
			rediscover := false
			for n.ctx.Err() == nil {
				tc, rid, err := park(rediscover)
				if err != nil {
					rediscover = true
					continue
				}
				since := time.Now()
				markReady()
				rec, err := tc.ReadRecord()
				for err == nil && string(rec) == "PING" {
					rec, err = tc.ReadRecord()
				}
				terms := n.Cfg.Role != "web" && string(rec) == "TERMS"
				circuit := string(rec) == "CIRCUIT" || n.Cfg.Role == "web" && string(rec) == "WEB"
				rediscover = err != nil || !terms && !circuit
				unpark(since, rediscover)
				if err == nil && terms {
					timer := time.AfterFunc(RelayCallTimeout, func() { tc.Close() })
					responded := false
					netx.ServeRPC(tc, func(_ *ident.SessionCert, op string, body json.RawMessage) (any, error) {
						if responded || op != "agent.terms" {
							return nil, netx.ErrDropSession
						}
						responded = true
						q, err := netx.Decode[termsQuery](body)
						if err != nil {
							return nil, err
						}
						return n.quoteTerms(q)
					})
					timer.Stop()
					tc.Close()
					continue
				}
				if err != nil || !circuit {
					tc.Close()
					continue
				}
				tc.SetReadDeadline(time.Time{})
				n.observe("inbound_circuit", map[string]any{"relay": rid.String(), "via": "parked-session"})
				go serve(tc, rid)
			}
		}()
	}
	select {
	case <-ready:
		return nil
	case <-n.ctx.Done():
		return n.ctx.Err()
	}
}

// Transfer sends coins from this key directory's wallet `from` to address `to`
// through any chain node reachable at addr (pinned to nodeID).
func Transfer(params *chain.Params, from, addr, nodeID, to, coins string, wait bool) (string, error) {
	var dest chain.Address
	if err := dest.UnmarshalJSON([]byte(`"` + to + `"`)); err != nil {
		return "", err
	}
	amount, err := walletsign.ParseCoins(coins)
	if err != nil {
		return "", err
	}
	return SendTx(params, from, addr, nodeID, &chain.Tx{Type: chain.TxTransfer, To: &dest, Amount: amount}, wait)
}

// Ephemeral returns a throwaway post-quantum client identity and, if a seed is
// given, a resolver that finds a node's endpoint through the DHT (srn:// URLs).
func Ephemeral(seedAddr, seedIDHex string) (*ident.Session, func(ident.ID) (string, error), error) {
	n, err := Connect(seedAddr, seedIDHex, "", "")
	if err != nil {
		return nil, nil, err
	}
	return n.Sess, n.ResolveID, nil
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}

// A web.open handler owns the connection after its RPC returns.
type parkedWebLeg struct {
	*transport.Conn
	release func()
}

func (leg *parkedWebLeg) Close() error {
	defer leg.release()
	return leg.Conn.Close()
}

// RunWeb serves HTTP over SRN/0.1 ("web.open") until stopped.
func RunWeb(n *Node, stop *atomic.Bool) error {
	if set := btoi(n.Cfg.WebDir != "") + btoi(n.Cfg.WebUpstream != "") + btoi(n.Cfg.WebApp != nil); set != 1 {
		return errors.New("web: set exactly one of -dir or -upstream")
	}
	if n.Cfg.WebDir != "" {
		if st, err := os.Stat(n.Cfg.WebDir); err != nil || !st.IsDir() {
			return fmt.Errorf("web: -dir %q is not a directory", n.Cfg.WebDir)
		}
	}
	// Sess signs every response (Srn-Content-Sig): it is the session the
	// handshake presents, so a client checks the signature against the
	// certificate it just authenticated.
	var srv *web.Server
	n.mu.Lock()
	n.webHandler = func(session *ident.Session) netx.Handler {
		// Called under n.mu. Keep the manifest cache across requests in a generation.
		if srv == nil || srv.Sess != session {
			srv = &web.Server{Dir: n.Cfg.WebDir, Upstream: n.Cfg.WebUpstream, App: n.Cfg.WebApp, HostName: web.HostID(session.ID()) + ".srn", Sess: session, Log: n.observe}
		}
		return srv.Handle
	}
	n.mu.Unlock()
	if n.Cfg.NAT {
		var active atomic.Int64
		if err := n.enableNAT(func(leg *transport.Conn, _ ident.ID) {
			if !admitCircuit(&active) {
				leg.Close()
				return
			}
			bounded := &parkedWebLeg{leg, sync.OnceFunc(func() { active.Add(-1) })}
			own := n.Identity()
			inner, err := serveHandshake(bounded, own.Session)
			if err != nil {
				bounded.Close()
				return
			}
			n.mu.Lock()
			handler := n.webHandler(own.Session)
			n.mu.Unlock()
			netx.ServeRPC(inner, handler)
		}); err != nil {
			return err
		}
	}
	own := n.Identity()
	host := web.HostID(own.Session.ID())
	url := "srn://" + host + "/"
	if n.Cfg.NAT {
		fmt.Printf("serving %s through %s\n", url, own.Card.Endpoint)
	} else {
		hinted := "srn://" + host + "@" + own.Card.Endpoint + "/"
		fmt.Printf("serving %s  (with host hint: %s)\n", url, hinted)
		url = hinted
	}
	n.observe("web_ready", map[string]any{"url": url, "dir": n.Cfg.WebDir, "upstream": n.Cfg.WebUpstream})
	for !stop.Load() {
		time.Sleep(200 * time.Millisecond)
	}
	return nil
}
