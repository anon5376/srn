package agent

// SRN Names client side: the chain oracle, the DHT-backed resolver, and the
// wallet operations behind `srn name ...`.

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"srn/internal/chain"
	"srn/internal/dht"
	"srn/internal/ident"
	"srn/internal/names"
	"srn/internal/netx"
	"srn/internal/node"
	"srn/internal/pqc"
	"srn/internal/web"
)

// NameConfirmations is how deep a name's chain state must be before the
// resolver uses it (reorg safety; same k as channel opens in the demo).
var NameConfirmations uint64 = Confirmations

// Net is a throwaway client identity joined to the DHT through a pinned seed,
// with a name resolver whose chain oracle is a pinned full node.
type Net struct {
	Sess             *ident.Session // initial identity for short-lived callers
	sessionMu        sync.Mutex
	root             *ident.Root
	current          *ident.Session
	nameView         func(context.Context, string) (*chain.NameView, time.Time, error)
	DHT              *dht.Node // nil without a seed
	ResolveIDContext func(context.Context, ident.ID) (string, error)
	ResolveID        func(ident.ID) (string, error)
	Names            *names.Resolver    // nil without a chain node
	Light            *chain.LightClient // SPV mode (names v0.2, ConnectWith with params); nil = pinned node
	// EndpointFilter, if set, vets endpoints taken from the DHT before they
	// are dialed (SPV header sources); DHT contacts use DHT.EndpointFilter.
	EndpointFilter func(string) (string, error)
}

// Session renews the bridge identity on demand, including after sleep.
func (n *Net) Session() (*ident.Session, error) {
	n.sessionMu.Lock()
	defer n.sessionMu.Unlock()
	s := n.current
	if s == nil {
		s = n.Sess
	}
	if n.root == nil || time.Until(time.Unix(int64(s.Cert.NotAfter), 0)) > 6*time.Hour {
		return s, nil
	}
	next, err := ident.NewSession(n.root, 12*time.Hour)
	if err != nil {
		return nil, err
	}
	if n.DHT != nil {
		card := *n.DHT.Identity().Card
		card.Cert = next.Cert.Encode()
		card.Seq++
		card.Expiry = next.Cert.NotAfter
		if err := card.SignWith(next); err != nil {
			return nil, err
		}
		n.DHT.SetIdentity(next, &card)
	}
	n.current = next
	return next, nil
}

// ChainName asks the full node at addr (pinned to id) for a name's state.
func ChainName(sess *ident.Session, addr string, id ident.ID, name string, confs uint64) (*chain.NameView, error) {
	return chainNameContext(context.Background(), sess, addr, id, name, confs)
}

func chainNameContext(ctx context.Context, sess *ident.Session, addr string, id ident.ID, name string, confs uint64) (*chain.NameView, error) {
	tc, err := netx.DialContext(ctx, addr, sess, &id, nil, 10*time.Second)
	if err != nil {
		return nil, err
	}
	defer tc.Close()
	var v chain.NameView
	if err := (&netx.Client{C: tc}).CallTimeout("chain.name", node.NameQuery{Name: name, Confs: confs}, &v, 10*time.Second); err != nil {
		return nil, err
	}
	return &v, nil
}

// Connect builds a Net. The chain oracle defaults to the seed: name
// verification trusts that pinned full node's view of the chain (there are no
// light-client state proofs yet), never an unpinned role:chain card.
func Connect(seedAddr, seedIDHex, chainAddr, chainIDHex string) (*Net, error) {
	return ConnectContext(context.Background(), seedAddr, seedIDHex, chainAddr, chainIDHex)
}

func ConnectContext(ctx context.Context, seedAddr, seedIDHex, chainAddr, chainIDHex string) (*Net, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	seed := make([]byte, 32)
	rand.Read(seed)
	root, err := ident.NewRoot(pqc.SigHybFast, seed)
	if err != nil {
		return nil, err
	}
	sess, err := ident.NewSession(root, 12*time.Hour)
	if err != nil {
		return nil, err
	}
	n := &Net{Sess: sess, root: root}
	if seedAddr == "" {
		return n, nil
	}
	card := &ident.AgentCard{Cert: sess.Cert.Encode(), Role: "client", Endpoint: "nat-pending", Seq: 1, Expiry: uint64(time.Now().Add(12 * time.Hour).Unix())}
	card.IDNonce, err = ident.SolveIDNonceContext(ctx, sess.ID(), ident.IDPoWBits)
	if err != nil {
		return nil, err
	}
	if err := card.SignWith(sess); err != nil {
		return nil, err
	}
	sid, err := ident.ParseID(seedIDHex)
	if err != nil {
		return nil, err
	}
	dn := dht.New(sess, card, nil)
	tc, err := netx.DialContext(ctx, seedAddr, sess, &sid, nil, netx.DialBudget)
	if err != nil {
		return nil, err
	}
	var seedCard ident.AgentCard
	err = (&netx.Client{C: tc}).CallTimeout("dht.ping", card, &seedCard, dht.CallTimeout)
	tc.Close()
	if err != nil {
		return nil, err
	}
	if err := dn.AddContact(&seedCard); err != nil {
		return nil, err
	}
	n.DHT = dn
	n.ResolveIDContext = func(ctx context.Context, id ident.ID) (string, error) {
		if _, err := n.Session(); err != nil {
			return "", err
		}
		for _, c := range dn.FindCapContext(ctx, "node:"+id.String()) {
			if cert, err := ident.DecodeCert(c.Cert); err == nil && cert.ID() == id {
				return c.Endpoint, nil
			}
		}
		return "", errors.New("srn: identity not found in the DHT")
	}
	n.ResolveID = func(id ident.ID) (string, error) { return n.ResolveIDContext(context.Background(), id) }
	if chainAddr == "" {
		chainAddr, chainIDHex = seedAddr, seedIDHex
	}
	cid, err := ident.ParseID(chainIDHex)
	if err != nil {
		return nil, fmt.Errorf("chain node id: %w", err)
	}
	n.nameView = func(ctx context.Context, top string) (*chain.NameView, time.Time, error) {
		sess, err := n.Session()
		if err != nil {
			return nil, time.Time{}, err
		}
		v, err := chainNameContext(ctx, sess, chainAddr, cid, top, NameConfirmations)
		return v, time.Time{}, err
	}
	n.Names = &names.Resolver{ChainContext: func(ctx context.Context, top string) (*names.ChainEntry, error) {
		_, entry, err := n.observeName(ctx, top)
		return entry, err
	}, LookupContext: dn.FindNameContext}
	return n, nil
}

func (n *Net) observeName(ctx context.Context, top string) (*chain.NameView, *names.ChainEntry, error) {
	v, deadline, err := n.nameView(ctx, top)
	if err != nil {
		return nil, nil, err
	}
	entry, err := v.EntryChecked()
	if err == nil && !deadline.IsZero() {
		entry.Mode = "spv"
		entry.Deadline = deadline
	}
	return v, entry, err
}

// NameSnapshot resolves the record against the same owner observation shown by the wallet.
func (n *Net) NameSnapshot(ctx context.Context, name string) (*chain.NameView, *names.Resolution, error) {
	var view *chain.NameView
	res, err := n.Names.ResolveObserved(ctx, name, func(top string) (*names.ChainEntry, error) {
		v, entry, err := n.observeName(ctx, top)
		view = v
		return entry, err
	})
	return view, res, err
}

// SendTx signs tx with `from`'s wallet and submits it through the chain node
// at addr (pinned to nodeID); with wait it waits for Confirmations.
func SendTx(params *chain.Params, from, addr, nodeID string, tx *chain.Tx, wait bool) (string, error) {
	return sendTx(params, from, addr, nodeID, tx, wait, nil)
}

// sendTx is SendTx with sent, which runs once the node has accepted tx and
// before the wait (NameCommit saves the new salt there, so a retry that
// fails before submission keeps the salt of the pending commitment).
func sendTx(params *chain.Params, from, addr, nodeID string, tx *chain.Tx, wait bool, sent func() error) (string, error) {
	k, err := DeriveKeys(from)
	if err != nil {
		return "", err
	}
	id, err := ident.ParseID(nodeID)
	if err != nil {
		return "", err
	}
	sess, err := ident.NewSession(k.Root, time.Hour)
	if err != nil {
		return "", err
	}
	tc, err := netx.DialTimeout(addr, sess, &id, nil, WalletCallTimeout)
	if err != nil {
		return "", err
	}
	defer tc.Close()
	// Every call is bounded: a node that completes the handshake and then
	// goes silent cannot hang a transfer or a name operation (A9-M7).
	w := node.NewWallet(k.Wallet, &netx.Client{C: tc, Timeout: WalletCallTimeout}, params.ChainID)
	txid, err := w.Send(tx)
	if err != nil {
		return "", err
	}
	if sent != nil {
		if err := sent(); err != nil {
			return txid.String(), err
		}
	}
	if wait {
		if _, err := w.WaitConfs(txid, Confirmations, 10*time.Minute); err != nil {
			return txid.String(), err
		}
	}
	return txid.String(), nil
}

func saltPath(from, name string) string { return filepath.Join(KeysDir, from+".name-"+name+".salt") }

// commitWithSaved sends a name_commit and replaces the reveal material at
// path with b only once the node has accepted the new commitment. Until then
// b sits in path+".new", so a failed retry (bad node id, unreachable node,
// rejected tx) leaves the material of an earlier pending commitment intact.
func commitWithSaved(params *chain.Params, from, addr, nodeID, path string, b []byte, c chain.Hash, wait bool) (string, error) {
	tmp := path + ".new"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return "", err
	}
	txid, err := sendTx(params, from, addr, nodeID, &chain.Tx{Type: chain.TxNameCommit, NameOp: &chain.NameOp{Commit: &c}}, wait, func() error {
		if err := os.Rename(tmp, path); err != nil {
			return fmt.Errorf("commitment %s sent but its reveal material stays in %s: %w", c, tmp, err)
		}
		return nil
	})
	if txid == "" { // never accepted: nothing on chain needs b
		os.Remove(tmp)
	}
	return txid, err
}

// With a scheduled fork, only the chain knows which rules will apply at reveal.
func validRegistration(params *chain.Params, name string) error {
	if names.IsTier(name) {
		return fmt.Errorf("%w: %q is a reserved tier; register <label>.%s", names.ErrSyntax, name, name)
	}
	h := params.NamesTiersHeight
	return names.ValidRegistrable(name, h != nil && (*h == 0 || strings.Contains(name, ".")))
}

// NameCommit publishes the commitment for registering name to `from`'s
// wallet address and keeps the salt in the key directory for NameReveal.
func NameCommit(params *chain.Params, from, addr, nodeID, name string, wait bool) (string, chain.Hash, error) {
	if err := validRegistration(params, name); err != nil {
		return "", chain.Hash{}, err
	}
	owner, err := WalletAddress(from)
	if err != nil {
		return "", chain.Hash{}, err
	}
	salt := make([]byte, 32)
	if _, err := rand.Read(salt); err != nil {
		return "", chain.Hash{}, err
	}
	c := chain.NameCommitHash(params.ChainID, name, owner, salt)
	txid, err := commitWithSaved(params, from, addr, nodeID, saltPath(from, name), []byte(hex.EncodeToString(salt)), c, wait)
	return txid, c, err
}

func recordKey(keyFrom string) (pqc.Signer, error) {
	k, err := DeriveKeys(keyFrom)
	if err != nil {
		return nil, err
	}
	return k.Wallet, nil
}

// NameReveal registers name with the salt NameCommit saved; the record key is
// keyFrom's wallet key.
func NameReveal(params *chain.Params, from, keyFrom, addr, nodeID, name string, wait bool) (string, error) {
	if err := validRegistration(params, name); err != nil {
		return "", err
	}
	b, err := os.ReadFile(saltPath(from, name))
	if err != nil {
		return "", fmt.Errorf("no saved salt for %q (run `srn name commit` first): %w", name, err)
	}
	salt, err := hex.DecodeString(strings.TrimSpace(string(b)))
	if err != nil {
		return "", err
	}
	key, err := recordKey(keyFrom)
	if err != nil {
		return "", err
	}
	return SendTx(params, from, addr, nodeID, &chain.Tx{Type: chain.TxNameReveal,
		NameOp: &chain.NameOp{Name: name, Salt: salt, KeySuite: key.Suite(), KeyPub: key.Public()}}, wait)
}

// NameRenew pays one more term.
func NameRenew(params *chain.Params, from, addr, nodeID, name string, wait bool) (string, error) {
	return SendTx(params, from, addr, nodeID, &chain.Tx{Type: chain.TxNameRenew, NameOp: &chain.NameOp{Name: name}}, wait)
}

// NameTransfer hands name to address `to`; with keyFrom != "" it also
// installs that node's wallet key as the record key (else records stop
// resolving until the new owner runs update-key).
func NameTransfer(params *chain.Params, from, addr, nodeID, name, to, keyFrom string, wait bool) (string, error) {
	var dest chain.Address
	if err := dest.UnmarshalJSON([]byte(`"` + to + `"`)); err != nil {
		return "", err
	}
	op := &chain.NameOp{Name: name, NewOwner: &dest}
	if keyFrom != "" {
		key, err := recordKey(keyFrom)
		if err != nil {
			return "", err
		}
		op.KeySuite, op.KeyPub = key.Suite(), key.Public()
	}
	return SendTx(params, from, addr, nodeID, &chain.Tx{Type: chain.TxNameTransfer, NameOp: op}, wait)
}

// NameUpdateKey sets keyFrom's wallet key as name's record key (new epoch:
// every earlier record stops being valid).
func NameUpdateKey(params *chain.Params, from, keyFrom, addr, nodeID, name string, wait bool) (string, error) {
	key, err := recordKey(keyFrom)
	if err != nil {
		return "", err
	}
	return SendTx(params, from, addr, nodeID, &chain.Tx{Type: chain.TxNameUpdateKey,
		NameOp: &chain.NameOp{Name: name, KeySuite: key.Suite(), KeyPub: key.Public()}}, wait)
}

// RecordSpec is what `srn name set-record` publishes.
type RecordSpec struct {
	Name      string
	Server    string // 64-hex id, 52-char host id, or a node name in the key directory
	Endpoints []string
	Mailbox   string
	Caps      []string
	Schemas   []string
	AgentCard *ident.AgentCard // nil for .agent: SetRecord and Publish look up the target in the DHT
	Box       *names.BoxPointer
	Price     *names.Price
	Seq       uint64 // 0 = current unix time in nanoseconds
	TTL       time.Duration
}

// SetRecord signs a record for spec.Name (a top-level name or a subname) with
// keyFrom's wallet key, checks it against the chain, and stores it in the DHT.
func SetRecord(params *chain.Params, keyFrom, chainAddr, chainIDHex, seedAddr, seedIDHex string, spec RecordSpec) (*names.Record, int, error) {
	if err := names.Valid(spec.Name); err != nil {
		return nil, 0, err
	}
	srv, err := parseServer(spec.Server)
	if err != nil {
		return nil, 0, err
	}
	key, err := recordKey(keyFrom)
	if err != nil {
		return nil, 0, err
	}
	n, err := Connect(seedAddr, seedIDHex, chainAddr, chainIDHex)
	if err != nil {
		return nil, 0, err
	}
	if n.DHT == nil {
		return nil, 0, errors.New("set-record needs a DHT seed")
	}
	cid, err := ident.ParseID(chainIDHex)
	if err != nil {
		return nil, 0, err
	}
	v, err := ChainName(n.Sess, chainAddr, cid, names.TopLevel(spec.Name), 1)
	if err != nil {
		return nil, 0, err
	}
	if v.Status != chain.NameActive {
		return nil, 0, fmt.Errorf("name %q is %s on chain", names.TopLevel(spec.Name), v.Status)
	}
	if v.V2 {
		// Names v0.2: one-shot publish with a fresh 1-day record-key
		// delegation signed by -key-from's wallet, which must be K_cur. For
		// an offline owner key use `srn name delegate` + `srn name publish`.
		f, err := NewDelegation(params.ChainID, v.Name, v.Epoch, key, 24*time.Hour)
		if err != nil {
			return nil, 0, err
		}
		r, err := n.signRecordV2(f, spec, min(spec.TTL, names.RecordLifetime*time.Second), nil)
		if err != nil {
			return nil, 0, err
		}
		if err := r.CheckOwner(v.Entry()); err != nil {
			return nil, 0, err
		}
		return publishRecord(n, r)
	}
	if v.KeySuite != key.Suite() || string(v.KeyPub) != string(key.Public()) {
		return nil, 0, fmt.Errorf("the record key of %q on chain is not %s's wallet key", names.TopLevel(spec.Name), keyFrom)
	}
	ttl := spec.TTL
	if ttl <= 0 {
		ttl = 7 * 24 * time.Hour
	}
	seq := spec.Seq
	if seq == 0 {
		seq = uint64(time.Now().UnixNano())
	}
	r := &names.Record{ChainID: params.ChainID, Name: spec.Name, ServerID: srv.String(), Endpoints: spec.Endpoints, Mailbox: spec.Mailbox,
		Capabilities: spec.Caps, Schemas: spec.Schemas, AgentCard: spec.AgentCard, Box: spec.Box, Price: spec.Price, Epoch: v.KeyEpoch, Seq: seq, Expiry: uint64(time.Now().Add(ttl).Unix())}
	if err := r.Sign(key); err != nil {
		return nil, 0, err
	}
	if err := r.Check(uint64(time.Now().Unix()), pqc.DefaultPolicy()); err != nil {
		return nil, 0, err
	}
	if err := r.CheckOwner(v.Entry()); err != nil {
		return nil, 0, err
	}
	return publishRecord(n, r)
}

// publishRecord stores r in the DHT and fails unless at least one remote
// node accepted it: the client's own DHT store ends with the process, so a
// record held nowhere else cannot be resolved by anyone.
func publishRecord(n *Net, r *names.Record) (*names.Record, int, error) {
	stored, err := n.DHT.PublishName(r)
	if err != nil {
		return r, 0, err
	}
	if stored == 0 {
		return r, 0, ErrNoRemoteCopy
	}
	return r, stored, nil
}

// ErrNoRemoteCopy: no remote DHT node accepted a published record.
var ErrNoRemoteCopy = errors.New("no remote DHT node accepted the record (stored nowhere outside this process)")

func parseServer(s string) (ident.ID, error) {
	if len(s) == 64 {
		return ident.ParseID(s)
	}
	if len(s) == 52 {
		return web.ParseHostID(s)
	}
	return RootID(s) // a node name in the key directory
}
