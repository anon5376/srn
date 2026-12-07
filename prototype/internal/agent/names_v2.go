package agent

// SRN Names v0.2 client side: the light-client (SPV) chain oracle, the
// recovery-policy wallet operations, record-key delegation and the
// publisher that re-signs records every 30 minutes.

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"srn/internal/chain"
	"srn/internal/ident"
	"srn/internal/names"
	"srn/internal/netx"
	"srn/internal/node"
	"srn/internal/pqc"
)

// rpcSource is a full node reached over a pinned SRN session.
type rpcSource struct {
	ctx  context.Context
	sess *ident.Session
	addr string
	id   ident.ID
}

func (s *rpcSource) Name() string   { return s.id.String()[:12] + "@" + s.addr }
func (s *rpcSource) PeerID() string { return s.id.String() }

// call runs one RPC; maxReply caps the reply line before it is decoded
// (0: netx.MaxLine), so a names proof or a tip answer cannot cost a 16 MiB
// read and decode (A9-M6).
func (s *rpcSource) call(op string, req, resp any, maxReply int) error {
	tc, err := netx.DialContext(s.ctx, s.addr, s.sess, &s.id, nil, 10*time.Second)
	if err != nil {
		return err
	}
	defer tc.Close()
	return (&netx.Client{C: tc, Timeout: 30 * time.Second, MaxResponse: maxReply}).Call(op, req, resp)
}

// Reply caps: a proof reply is the proof (at most chain.MaxNameProofBytes of
// JSON) plus one header and the envelope; a tip reply is one header.
const (
	maxProofReply = chain.MaxNameProofBytes + 16<<10
	maxTipReply   = 16 << 10
)

func (s *rpcSource) HeadersAfter(loc []chain.Hash, max int) ([]chain.Header, error) {
	var hs []chain.Header
	err := s.call("p2p.headers_after", map[string]any{"locator": loc, "max": max}, &hs, 0)
	return hs, err
}

func (s *rpcSource) NameProof(name string, block chain.Hash) (*chain.NameProof, error) {
	var r node.NameProofReply
	if err := s.call("chain.name_proof", node.NameProofQuery{Name: name, Block: block}, &r, maxProofReply); err != nil {
		return nil, err
	}
	if r.Header.Hash() != block {
		return nil, errors.New("proof for another block")
	}
	return r.Proof, nil
}

func (s *rpcSource) BestTip(challenge chain.Hash) (chain.Header, error) {
	var r node.BestTipReply
	if err := s.call("chain.best_tip", node.BestTipQuery{Challenge: challenge}, &r, maxTipReply); err != nil {
		return chain.Header{}, err
	}
	if r.Challenge != challenge {
		return chain.Header{}, errors.New("best tip reply for another challenge")
	}
	return r.Header, nil
}

// ParseSource parses "host:port@<64-hex root id>".
func ParseSource(s string) (addr string, id ident.ID, err error) {
	a, h, ok := strings.Cut(s, "@")
	if !ok {
		return "", id, fmt.Errorf("header source %q: want host:port@<root id hex>", s)
	}
	id, err = ident.ParseID(h)
	return a, id, err
}

// ConnectOptions configure the name resolver. With Params (whose
// names_v2_height is set) the resolver runs in SPV mode: names are proven
// against a verified header chain, and the pinned node and Validator (a
// separately administered full validator, different id) must report the
// same current tip (spec §5c.1). HeaderSources and role:chain nodes found
// in the DHT only add headers. Without Params it trusts the pinned node
// ("pinned-node" mode).
type ConnectOptions struct {
	SeedAddr, SeedID   string
	ChainAddr, ChainID string
	Params             *chain.Params
	Validator          string   // host:port@hex; required in SPV mode
	HeaderSources      []string // host:port@hex
	StateDir           string   // persisted seq high-water marks and header anchors ("" = memory)
}

// ConnectWith builds a Net with the given resolver options.
func ConnectWith(o ConnectOptions) (*Net, error) {
	n, err := Connect(o.SeedAddr, o.SeedID, o.ChainAddr, o.ChainID)
	if err != nil || n.Names == nil {
		return n, err
	}
	if o.StateDir != "" {
		n.Names.StatePath = filepath.Join(o.StateDir, "name-seq.json")
	}
	if o.Params == nil || o.Params.NamesV2Height == nil {
		return n, nil
	}
	chainAddr, chainIDHex := o.ChainAddr, o.ChainID
	if chainAddr == "" {
		chainAddr, chainIDHex = o.SeedAddr, o.SeedID
	}
	cid, err := ident.ParseID(chainIDHex)
	if err != nil {
		return nil, err
	}

	if o.Validator == "" {
		return nil, errors.New("SPV names need a second full validator (-validator host:port@<root id hex>), administered separately from the pinned node")
	}
	va, vid, err := ParseSource(o.Validator)
	if err != nil {
		return nil, err
	}
	if vid == cid {
		return nil, fmt.Errorf("%w (-validator %s)", chain.ErrSameValidator, o.Validator)
	}

	seen := map[ident.ID]bool{cid: true, vid: true}
	var extra []rpcSource
	for _, s := range o.HeaderSources {
		if s == "" {
			continue
		}
		a, id, err := ParseSource(s)
		if err != nil {
			return nil, err
		}
		if !seen[id] { // one entry per authenticated id
			seen[id] = true
			extra = append(extra, rpcSource{addr: a, id: id})
		}
	}
	lc := &chain.LightClient{P: o.Params}
	if o.StateDir != "" {
		lc.StatePath = filepath.Join(o.StateDir, "headers-"+o.Params.ChainID+".json")
	}
	n.Light = lc
	pinnedView := n.nameView
	genesis, err := chain.GenesisState(o.Params)
	if err != nil {
		return nil, err
	}
	n.nameView = func(ctx context.Context, top string) (*chain.NameView, time.Time, error) {
		sess, err := n.Session()
		if err != nil {
			return nil, time.Time{}, err
		}
		srcs := chain.LightSources{
			Pinned:    &rpcSource{ctx: ctx, sess: sess, addr: chainAddr, id: cid},
			Validator: &rpcSource{ctx: ctx, sess: sess, addr: va, id: vid},
		}
		for _, src := range extra {
			src.ctx = ctx
			src.sess = sess
			srcs.Extra = append(srcs.Extra, &src)
		}
		found := map[ident.ID]bool{}
		for id := range seen {
			found[id] = true
		}
		if n.DHT != nil { // unpinned role:chain nodes add headers only: they never vote on the tip
			for _, c := range n.DHT.FindCapContext(ctx, "role:chain") {
				if cert, err := ident.DecodeCert(c.Cert); err == nil && !found[cert.ID()] && len(srcs.Extra) < 6 {
					addr := c.Endpoint
					if n.EndpointFilter != nil { // after the cap: at most six lookups
						if addr, err = n.EndpointFilter(addr); err != nil {
							continue
						}
					}
					found[cert.ID()] = true
					srcs.Extra = append(srcs.Extra, &rpcSource{ctx: ctx, sess: sess, addr: addr, id: cert.ID()})
				}
			}
		}
		proof, err := lc.VerifyName(top, srcs)
		if errors.Is(err, chain.ErrNamesV2Inactive) {
			return pinnedView(ctx, top) // the agreed tip is before the fork height: v0.1 rules, pinned node
		}
		if err != nil {
			return nil, time.Time{}, err
		}
		st := chain.State{Height: proof.Tip.Height, Genesis: genesis.Genesis, NamesV2: true, Names: map[string]*chain.NameState{top: proof.Leaf}}
		v := st.NameInfo(o.Params, top)
		return &v, proof.Deadline, nil
	}
	return n, nil
}

// ---- wallet operations ----

func walletKey(node string) (pqc.Signer, error) {
	k, err := DeriveKeys(node)
	if err != nil {
		return nil, err
	}
	return k.Wallet, nil
}

// PolicyOf builds {K_cur = cur's wallet key, H(r1's wallet key), H(r2's)}.
func PolicyOf(cur, r1, r2 string) (*chain.NamePolicy, error) {
	c, err := walletKey(cur)
	if err != nil {
		return nil, err
	}
	pl := &chain.NamePolicy{CurSuite: c.Suite(), CurPub: c.Public()}
	for i, r := range []string{r1, r2} {
		k, err := walletKey(r)
		if err != nil {
			return nil, err
		}
		h := chain.RecoveryKeyID(k.Suite(), k.Public())
		if i == 0 {
			pl.R1 = h
		} else {
			pl.R2 = h
		}
	}
	return pl, nil
}

type commitFile struct {
	Salt   string            `json:"salt"`
	Policy *chain.NamePolicy `json:"policy"`
}

func commitPathV2(from, name string) string {
	return filepath.Join(KeysDir, from+".name-"+name+".v2.json")
}

// NameCommitV2 publishes the v0.2 commitment H(chain, from, name,
// policy_hash, salt256) with recovery keys = wallet keys of rec[0], rec[1].
func NameCommitV2(params *chain.Params, from, addr, nodeID, name string, rec []string, wait bool) (string, chain.Hash, error) {
	if err := validRegistration(params, name); err != nil {
		return "", chain.Hash{}, err
	}
	if len(rec) != 2 {
		return "", chain.Hash{}, errors.New("names v0.2 needs two recovery keys (-recovery a,b: node names in -keys)")
	}
	pl, err := PolicyOf(from, rec[0], rec[1])
	if err != nil {
		return "", chain.Hash{}, err
	}
	salt := make([]byte, chain.NameSaltV2)
	if _, err := rand.Read(salt); err != nil {
		return "", chain.Hash{}, err
	}
	b, _ := json.Marshal(commitFile{Salt: hex.EncodeToString(salt), Policy: pl})
	c := chain.NameCommitHashV2(params.ChainID, pl.Owner(), name, pl.Hash(), salt)
	txid, err := commitWithSaved(params, from, addr, nodeID, commitPathV2(from, name), b, c, wait)
	return txid, c, err
}

// NameRevealV2 registers name with the salt and policy NameCommitV2 saved.
func NameRevealV2(params *chain.Params, from, addr, nodeID, name string, wait bool) (string, error) {
	if err := validRegistration(params, name); err != nil {
		return "", err
	}
	b, err := os.ReadFile(commitPathV2(from, name))
	if err != nil {
		return "", fmt.Errorf("no saved v0.2 commitment for %q (run `srn name commit -recovery a,b` first): %w", name, err)
	}
	var cf commitFile
	if err := json.Unmarshal(b, &cf); err != nil {
		return "", err
	}
	salt, err := hex.DecodeString(cf.Salt)
	if err != nil {
		return "", err
	}
	return SendTx(params, from, addr, nodeID, &chain.Tx{Type: chain.TxNameReveal, NameOp: &chain.NameOp{Name: name, Salt: salt, Policy: cf.Policy}}, wait)
}

// NameMinSeq raises the name's on-chain min_seq (owner = from).
func NameMinSeq(params *chain.Params, from, addr, nodeID, name string, minSeq uint64, wait bool) (string, error) {
	return SendTx(params, from, addr, nodeID, &chain.Tx{Type: chain.TxNameMinSeq, NameOp: &chain.NameOp{Name: name, MinSeq: minSeq}}, wait)
}

func pinnedView(addr, nodeID, name string) (*chain.NameView, error) {
	n, err := Connect("", "", "", "")
	if err != nil {
		return nil, err
	}
	id, err := ident.ParseID(nodeID)
	if err != nil {
		return nil, err
	}
	return ChainName(n.Sess, addr, id, name, 1)
}

// authFor signs digest with each signer node's wallet key, taking its role
// from the current policy.
func authFor(pl *chain.NamePolicy, signers []string, digest []byte) ([]chain.NameAuth, error) {
	var out []chain.NameAuth
	for _, s := range signers {
		k, err := walletKey(s)
		if err != nil {
			return nil, err
		}
		a := chain.NameAuth{Suite: k.Suite()}
		id := chain.RecoveryKeyID(k.Suite(), k.Public())
		switch {
		case k.Suite() == pl.CurSuite && string(k.Public()) == string(pl.CurPub):
			a.Role = 0
		case id == pl.R1:
			a.Role, a.Pub = 1, k.Public()
		case id == pl.R2:
			a.Role, a.Pub = 2, k.Public()
		default:
			return nil, fmt.Errorf("%s's wallet key is not in the name's policy", s)
		}
		if a.Sig, err = k.Sign(digest); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, nil
}

// NamePolicyChange runs name_policy: action transfer or recover, signed by
// the policy keys of `signers` (2 of 3), new K_cur = newCur's wallet key
// (it signs the new policy: on a transfer this is the buyer), new recovery
// keys = newRec (empty: keep the current ones). The tx is paid by `from`.
func NamePolicyChange(params *chain.Params, from, addr, nodeID, name, action string, signers []string, newCur string, newRec []string, wait bool) (string, error) {
	v, err := pinnedView(addr, nodeID, name)
	if err != nil {
		return "", err
	}
	if !v.V2 || v.Policy == nil {
		return "", fmt.Errorf("name %q has no v0.2 policy on chain (status %s)", name, v.Status)
	}
	ck, err := walletKey(newCur)
	if err != nil {
		return "", err
	}
	np := &chain.NamePolicy{CurSuite: ck.Suite(), CurPub: ck.Public(), R1: v.Policy.R1, R2: v.Policy.R2}
	if len(newRec) == 2 {
		if np, err = PolicyOf(newCur, newRec[0], newRec[1]); err != nil {
			return "", err
		}
	} else if len(newRec) != 0 {
		return "", errors.New("give two new recovery keys or none")
	}
	d := chain.NameActionDigest(params.ChainID, name, action, v.Epoch, v.Nonce, np.Hash(), np.Owner())
	op := &chain.NameOp{Name: name, Action: action, Policy: np}
	if !v.Policy.Legacy() {
		if op.Auth, err = authFor(v.Policy, signers, d); err != nil {
			return "", err
		}
	}
	if op.NewCurSig, err = ck.Sign(d); err != nil {
		return "", err
	}
	return SendTx(params, from, addr, nodeID, &chain.Tx{Type: chain.TxNamePolicy, NameOp: op}, wait)
}

// NameCancel cancels a pending action with the cold pair.
func NameCancel(params *chain.Params, from, addr, nodeID, name string, signers []string, wait bool) (string, error) {
	v, err := pinnedView(addr, nodeID, name)
	if err != nil {
		return "", err
	}
	if !v.V2 || v.Policy == nil || v.Pending == nil {
		return "", fmt.Errorf("name %q has nothing pending", name)
	}
	d := chain.NameActionDigest(params.ChainID, name, chain.NameActCancel, v.Epoch, v.Nonce, v.Pending.Policy.Hash(), v.Pending.Policy.Owner())
	auth, err := authFor(v.Policy, signers, d)
	if err != nil {
		return "", err
	}
	return SendTx(params, from, addr, nodeID, &chain.Tx{Type: chain.TxNameCancel, NameOp: &chain.NameOp{Name: name, Action: chain.NameActCancel, Auth: auth}}, wait)
}

// ---- record-key delegation and publishing ----

// DelegationFile holds a record key and the owner's certificate for it.
type DelegationFile struct {
	Delegation    *names.Delegation `json:"delegation"`
	RecordKeySeed string            `json:"record_key_seed"` // hex; secret
}

// Signer returns the record key.
func (f *DelegationFile) Signer() (pqc.Signer, error) {
	seed, err := hex.DecodeString(f.RecordKeySeed)
	if err != nil {
		return nil, err
	}
	return pqc.NewSigner(f.Delegation.KeySuite, seed)
}

// NewDelegation makes a fresh ML-DSA-65 record key and has owner (K_cur's
// wallet) certify it for (chain, name, epoch) for life (at most 30 days).
func NewDelegation(chainID, name string, epoch uint64, owner pqc.Signer, life time.Duration) (*DelegationFile, error) {
	if life <= 0 || life > names.DelegationMaxLife*time.Second {
		life = names.DelegationMaxLife * time.Second
	}
	seed := make([]byte, 32)
	if _, err := rand.Read(seed); err != nil {
		return nil, err
	}
	rk, err := pqc.NewSigner(pqc.SigSession, seed)
	if err != nil {
		return nil, err
	}
	now := uint64(time.Now().Unix())
	d := &names.Delegation{ChainID: chainID, Name: name, Epoch: epoch, KeySuite: rk.Suite(), KeyPub: rk.Public(), IssuedAt: now, Expiry: now + uint64(life/time.Second)}
	if err := d.Sign(owner); err != nil {
		return nil, err
	}
	return &DelegationFile{Delegation: d, RecordKeySeed: hex.EncodeToString(seed)}, nil
}

// Delegate certifies a new record key for name with from's wallet (K_cur)
// at the name's current epoch and writes it to out (mode 0600).
func Delegate(params *chain.Params, from, addr, nodeID, name, out string, life time.Duration) (*DelegationFile, error) {
	v, err := pinnedView(addr, nodeID, name)
	if err != nil {
		return nil, err
	}
	if !v.V2 || v.Policy == nil || v.Status != chain.NameActive {
		return nil, fmt.Errorf("name %q is %s or not a v0.2 name", name, v.Status)
	}
	owner, err := walletKey(from)
	if err != nil {
		return nil, err
	}
	if owner.Suite() != v.Policy.CurSuite || string(owner.Public()) != string(v.Policy.CurPub) {
		return nil, fmt.Errorf("%s's wallet key is not K_cur of %q", from, name)
	}
	f, err := NewDelegation(params.ChainID, name, v.Epoch, owner, life)
	if err != nil {
		return nil, err
	}
	tmp, err := os.CreateTemp(filepath.Dir(out), ".srn-record-key-*")
	if err != nil {
		return nil, err
	}
	defer os.Remove(tmp.Name())
	enc := json.NewEncoder(tmp)
	enc.SetIndent("", "  ")
	err = enc.Encode(f)
	closeErr := tmp.Close()
	if err != nil {
		return nil, err
	}
	if closeErr != nil {
		return nil, closeErr
	}
	return f, os.Rename(tmp.Name(), out)
}

// SignRecordV2 builds and signs a v0.2 record for spec.Name with the
// delegated record key: issued now, living lifetime (<= 3,600 s), seq = now
// in nanoseconds.
func SignRecordV2(f *DelegationFile, spec RecordSpec, lifetime time.Duration) (*names.Record, error) {
	return signRecordV2(f, spec, lifetime, nil)
}

func signRecordV2(f *DelegationFile, spec RecordSpec, lifetime time.Duration, findCard func(ident.ID) (*ident.AgentCard, error)) (*names.Record, error) {
	if err := names.Valid(spec.Name); err != nil {
		return nil, err
	}
	if names.TopLevel(spec.Name) != f.Delegation.Name {
		return nil, fmt.Errorf("the delegation is for %q, not %q", f.Delegation.Name, names.TopLevel(spec.Name))
	}
	srv, err := parseServer(spec.Server)
	if err != nil {
		return nil, err
	}
	rk, err := f.Signer()
	if err != nil {
		return nil, err
	}
	if names.Tier(spec.Name) == "agent" && spec.AgentCard == nil && findCard != nil {
		if spec.AgentCard, err = findCard(srv); err != nil {
			return nil, err
		}
	}
	if lifetime <= 0 || lifetime > names.RecordLifetime*time.Second {
		lifetime = names.RecordLifetime * time.Second
	}
	now := time.Now()
	seq := spec.Seq
	if seq == 0 {
		seq = uint64(now.UnixNano())
	}
	r := &names.Record{ChainID: f.Delegation.ChainID, Name: spec.Name, ServerID: srv.String(), Endpoints: spec.Endpoints, Mailbox: spec.Mailbox,
		Capabilities: spec.Caps, Schemas: spec.Schemas, AgentCard: spec.AgentCard, Box: spec.Box, Price: spec.Price, Epoch: f.Delegation.Epoch, Seq: seq, IssuedAt: uint64(now.Unix()),
		Expiry: uint64(now.Add(lifetime).Unix()), Delegation: f.Delegation}
	if names.Tier(r.Name) == "site" && !slices.Contains(r.Capabilities, "web.open") {
		r.Capabilities = append(slices.Clone(r.Capabilities), "web.open")
	}
	if err := r.Sign(rk); err != nil {
		return nil, err
	}
	return r, r.Check(uint64(now.Unix()), pqc.DefaultPolicy())
}

// Load the current card on every signing round. FindCap verifies signatures
// and returns the highest sequence it found per identity. SignRecordV2 checks
// the embedded card against the record, including when supplied explicitly.
func (n *Net) signRecordV2(f *DelegationFile, spec RecordSpec, lifetime time.Duration, cardSeq map[string]uint64) (*names.Record, error) {
	return signRecordV2(f, spec, lifetime, func(id ident.ID) (*ident.AgentCard, error) {
		for _, c := range n.DHT.FindCap("node:" + id.String()) {
			cert, err := ident.DecodeCert(c.Cert)
			if err == nil && c.Role == "agent" && cert.ID() == id && c.Seq >= cardSeq[id.String()] {
				return c, nil
			}
		}
		return nil, fmt.Errorf("%w for server %s (minimum card seq %d)", errAgentCardUnavailable, id, cardSeq[id.String()])
	})
}

var errAgentCardUnavailable = errors.New("no current agent card in the DHT")

// PublishOptions configure the record publisher.
type PublishOptions struct {
	Delegation         *DelegationFile
	Specs              []RecordSpec
	SeedAddr, SeedID   string
	ChainAddr, ChainID string
	Refresh            time.Duration // default names.RecordRefresh
	Lifetime           time.Duration // default names.RecordLifetime
	Once               bool
	Log                func(string)
}

// Publish signs and stores the records, then (unless Once) re-signs them
// with a new seq every Refresh until stop, so they never go stale while the
// publisher runs. It stops with an error when the name's on-chain epoch
// leaves the delegation's (transfer or recovery).
func Publish(o PublishOptions, stop *atomic.Bool) error {
	if o.Refresh <= 0 {
		o.Refresh = names.RecordRefresh * time.Second
	}
	if o.Log == nil {
		o.Log = func(string) {}
	}
	n, err := Connect(o.SeedAddr, o.SeedID, o.ChainAddr, o.ChainID)
	if err != nil {
		return err
	}
	if n.DHT == nil {
		return errors.New("publish needs a DHT seed")
	}
	chainAddr, chainIDHex := o.ChainAddr, o.ChainID
	if chainAddr == "" {
		chainAddr, chainIDHex = o.SeedAddr, o.SeedID
	}
	cid, err := ident.ParseID(chainIDHex)
	if err != nil {
		return err
	}
	cardSeq := make(map[string]uint64)
	for {
		if err := publishRound(o, n, chainAddr, cid, cardSeq); err != nil || o.Once {
			return err
		}
		for t := time.Now(); time.Since(t) < o.Refresh; time.Sleep(200 * time.Millisecond) {
			if stop != nil && stop.Load() {
				return nil
			}
		}
	}
}

// cardSeq holds the highest verified card embedded for each server this run.
func publishRound(o PublishOptions, n *Net, chainAddr string, cid ident.ID, cardSeq map[string]uint64) error {
	d := o.Delegation.Delegation
	v, err := ChainName(n.Sess, chainAddr, cid, d.Name, 1)
	if err != nil {
		if o.Once {
			return fmt.Errorf("chain view for %s: %w", d.Name, err)
		}
		o.Log(fmt.Sprintf("NOT published %s: chain view: %v (retrying next round)", d.Name, err))
		return nil
	}
	if v.V2 && v.Epoch != d.Epoch {
		return fmt.Errorf("the on-chain epoch of %q is now %d (delegation is for %d): re-delegate", v.Name, v.Epoch, d.Epoch)
	}
	for _, sp := range o.Specs {
		r, err := n.signRecordV2(o.Delegation, sp, o.Lifetime, cardSeq)
		if err != nil {
			if !o.Once && errors.Is(err, errAgentCardUnavailable) {
				o.Log(fmt.Sprintf("NOT published %s: %v (retrying next round)", sp.Name, err))
				continue
			}
			return fmt.Errorf("publish %s: %w", sp.Name, err)
		}
		if err := r.CheckOwner(v.Entry()); err != nil {
			return fmt.Errorf("publish %s: %w", r.Name, err)
		}
		if c := r.AgentCard; c != nil {
			if c.Seq < cardSeq[r.ServerID] { // An explicit card cannot refresh itself.
				return fmt.Errorf("publish %s: explicit card seq %d is below %d", r.Name, c.Seq, cardSeq[r.ServerID])
			}
			cardSeq[r.ServerID] = c.Seq
		}
		_, stored, err := publishRecord(n, r)
		if err != nil {
			if o.Once {
				return fmt.Errorf("publish %s: %w", r.Name, err)
			}
			o.Log(fmt.Sprintf("NOT published %s seq=%d: %v (retrying next round)", r.Name, r.Seq, err))
			continue
		}
		o.Log(fmt.Sprintf("published %s seq=%d epoch=%d expiry=%d at %d DHT nodes", r.Name, r.Seq, r.Epoch, r.Expiry, stored))
	}
	return nil
}

// NameMode describes how names are verified (shown by fetch, proxy, resolve).
func (n *Net) NameMode() string {
	switch {
	case n.Names == nil:
		return "no name resolution"
	case n.Light != nil:
		return "SPV: names proven against a verified PoW header chain; the pinned node and the full validator agree on the tip"
	}
	return "pinned-node: names trust the pinned full node's chain view (trust assumption)"
}
