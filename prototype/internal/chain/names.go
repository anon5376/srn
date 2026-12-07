package chain

// SRN Names v0.1 on chain (prototype/NAMES-CONTRACT.md): top-level names are
// claimed with commit-reveal, renewed, transferred and re-keyed by
// transactions. Registration and renewal burn a length-dependent fee. A name
// is active for Term blocks per payment, then sits in a grace period in which
// only the owner can renew (and it does not resolve), then is released.

import (
	"errors"
	"fmt"
	"sort"

	"srn/internal/names"
	"srn/internal/pqc"
)

// Name tx types.
const (
	TxNameCommit    = "name_commit"     // NameRegister, step 1: commit H(chain, name, owner, salt)
	TxNameReveal    = "name_reveal"     // NameRegister, step 2: reveal name+salt, set the record key
	TxNameRenew     = "name_renew"      // owner pays one more term
	TxNameTransfer  = "name_transfer"   // owner hands the name to another address
	TxNameUpdateKey = "name_update_key" // owner sets a new record key (new epoch)
)

// Name salt bounds (reveal).
const (
	NameSaltMin = 16
	NameSaltMax = 64
)

// NameParams are the name-system consensus parameters. A chain whose params
// omit them uses DefaultNameParams (derived from BlocksPerYear), so old
// params files keep working unchanged.
type NameParams struct {
	Term         uint64   `json:"term_blocks"`    // blocks bought by one registration or renewal
	Grace        uint64   `json:"grace_blocks"`   // after expiry: owner-only renewal, no resolution
	MaxTerms     uint64   `json:"max_terms"`      // expiry may be at most this many terms ahead
	CommitMinAge uint64   `json:"commit_min_age"` // blocks between commit and reveal (front-running)
	CommitMaxAge uint64   `json:"commit_max_age"` // a commit older than this is void and pruned
	FeePerTerm   []uint64 `json:"fee_per_term"`   // burned per term; index min(len(name), len)-1
}

// Default name parameters (used until research/names-council.md fixes them).
const (
	DefaultNameMaxTerms     = 5
	DefaultNameCommitMinAge = 3
	DefaultNameGraceDays    = 90
)

// DefaultNameFeesCoins: names of 1, 2, 3, 4 and >= 5 characters.
var DefaultNameFeesCoins = []uint64{100, 100, 20, 5, 1}

// DefaultNameParams: a term of one year (BlocksPerYear), 90 days of grace,
// commits valid from 3 blocks to 1 day, fees 100/100/20/5/1 coins per year.
func DefaultNameParams(blocksPerYear uint64) NameParams {
	if blocksPerYear == 0 {
		blocksPerYear = 525_600
	}
	fees := make([]uint64, len(DefaultNameFeesCoins))
	for i, c := range DefaultNameFeesCoins {
		fees[i] = c * Coin
	}
	return NameParams{Term: blocksPerYear, Grace: blocksPerYear * DefaultNameGraceDays / 365, MaxTerms: DefaultNameMaxTerms,
		CommitMinAge: DefaultNameCommitMinAge, CommitMaxAge: max(blocksPerYear/365, DefaultNameCommitMinAge+1), FeePerTerm: fees}
}

// NameRules returns the chain's name parameters.
func (p *Params) NameRules() NameParams {
	if p.Names != nil {
		return *p.Names
	}
	return DefaultNameParams(p.BlocksPerYear)
}

func (np *NameParams) validate() error {
	if np.Term == 0 || np.MaxTerms == 0 || np.CommitMinAge == 0 || np.CommitMaxAge <= np.CommitMinAge || len(np.FeePerTerm) == 0 {
		return errors.New("params: names: term, max_terms, commit ages and fees must be set (commit_max_age > commit_min_age >= 1)")
	}
	if _, ok := mulU(np.Term, np.MaxTerms); !ok {
		return errors.New("params: names: term * max_terms overflows")
	}
	return nil
}

// NameFee is the burned fee for one term of name.
func (np *NameParams) NameFee(name string) uint64 {
	i := min(len(name), len(np.FeePerTerm)) - 1
	if i < 0 {
		i = 0
	}
	return np.FeePerTerm[i]
}

// NameOp carries the name fields of a name tx.
type NameOp struct {
	Name     string   `json:"name,omitempty"`
	Commit   *Hash    `json:"commit,omitempty"`    // name_commit
	Salt     []byte   `json:"salt,omitempty"`      // name_reveal
	KeySuite uint16   `json:"key_suite,omitempty"` // reveal, update_key, transfer (optional): record key
	KeyPub   []byte   `json:"key_pub,omitempty"`
	NewOwner *Address `json:"new_owner,omitempty"` // name_transfer
	// v0.2 (names_v2.go); appended to the signing bytes only when present.
	Policy    *NamePolicy `json:"policy,omitempty"`      // reveal: initial policy; name_policy: new policy
	Action    string      `json:"action,omitempty"`      // name_policy: transfer | recover; name_cancel: cancel
	Auth      []NameAuth  `json:"auth,omitempty"`        // 2-of-3 signatures over NameActionDigest
	NewCurSig []byte      `json:"new_cur_sig,omitempty"` // name_policy: the new K_cur signs the same digest
	MinSeq    uint64      `json:"min_seq,omitempty"`     // name_min_seq
}

func (n *NameOp) signingParts() [][]byte {
	parts := [][]byte{[]byte("SRN-NameOp-v1"), []byte(n.Name), optAddr(n.Commit), n.Salt, u16(n.KeySuite), n.KeyPub, optAddr(n.NewOwner)}
	if n.v2() {
		parts = append(parts, n.v2SigningParts()...)
	}
	return parts
}

// NameState is the on-chain record of a top-level name.
type NameState struct {
	Name       string  `json:"name"`
	Owner      Address `json:"owner"`
	Expiry     uint64  `json:"expiry_height"` // active while height < Expiry
	Registered uint64  `json:"registered_height"`
	KeySuite   uint16  `json:"key_suite"`
	KeyPub     []byte  `json:"key_pub,omitempty"` // empty after a transfer without a key
	KeyEpoch   uint64  `json:"key_epoch"`         // height of the last key install; records must carry it
	// v0.2 (names_v2.go): the leaf of the names Merkle tree.
	Policy      *NamePolicy  `json:"policy,omitempty"`
	Epoch       uint64       `json:"epoch,omitempty"`        // +1 on transfer, recovery, re-registration
	EpochHeight uint64       `json:"epoch_height,omitempty"` // height of the last epoch change
	MinSeq      uint64       `json:"min_seq,omitempty"`      // records of this epoch need seq >= min_seq
	Nonce       uint64       `json:"action_nonce,omitempty"` // counts name_policy / name_cancel actions
	Pending     *NamePending `json:"pending,omitempty"`      // K_cur-signed action waiting for its delay
}

// NameCommit is a pending registration commitment.
type NameCommit struct {
	From   Address `json:"from"`
	Height uint64  `json:"height"`
}

// Name status values.
const (
	NameActive   = "active"
	NameGrace    = "grace"
	NameReleased = "released"
	NameUnknown  = "unknown"
)

func satAdd(a, b uint64) uint64 {
	if s, ok := addU(a, b); ok {
		return s
	}
	return ^uint64(0)
}

// Status of n at height h.
func (n *NameState) Status(np *NameParams, h uint64) string {
	switch {
	case n == nil:
		return NameUnknown
	case h < n.Expiry:
		return NameActive
	case h < satAdd(n.Expiry, np.Grace):
		return NameGrace
	}
	return NameReleased
}

// NameCommitHash is the commitment a registrant publishes first. It binds the
// owner address, so a commitment seen in the mempool is useless to anyone else.
func NameCommitHash(chainID, name string, owner Address, salt []byte) Hash {
	return Hash(pqc.H("SRN-NameCommit", []byte(chainID), []byte(name), owner[:], salt))
}

// commitSlot keys commitments by (sender, hash): copying someone's hash into
// your own commit neither blocks nor helps you.
func commitSlot(from Address, c Hash) Hash {
	return Hash(pqc.H("SRN-NameCommitSlot", from[:], c[:]))
}

func isNameTx(typ string) bool {
	switch typ {
	case TxNameCommit, TxNameReveal, TxNameRenew, TxNameTransfer, TxNameUpdateKey, TxNamePolicy, TxNameCancel, TxNameMinSeq:
		return true
	}
	return false
}

// wellFormedName checks which NameOp fields a name tx type may carry under
// the rules in force (v0.1 before NamesV2Height, v0.2 from it).
func wellFormedName(t *Tx, v2 bool) error {
	n := t.NameOp
	if n == nil {
		return errors.New("tx: name tx without name_op")
	}
	if v2 {
		if t.Type == TxNameTransfer || t.Type == TxNameUpdateKey {
			return fmt.Errorf("tx: %s is a names v0.1 transaction (use name_policy)", t.Type)
		}
		return wellFormedNameV2(t)
	}
	if isNameTxV2Only(t.Type) || n.v2() {
		return fmt.Errorf("tx: %s / v0.2 name fields before the names v0.2 activation height", t.Type)
	}
	if len(n.Name) > names.MaxNameLen || len(n.Salt) > NameSaltMax || len(n.KeyPub) > names.MaxKeyBytes {
		return errors.New("tx: oversized name_op")
	}
	hasKey := n.KeySuite != 0 || n.KeyPub != nil
	var ok bool
	switch t.Type {
	case TxNameCommit:
		ok = n.Commit != nil && n.Name == "" && n.Salt == nil && !hasKey && n.NewOwner == nil
	case TxNameReveal:
		ok = n.Commit == nil && n.Name != "" && n.Salt != nil && hasKey && n.NewOwner == nil
	case TxNameRenew:
		ok = n.Commit == nil && n.Name != "" && n.Salt == nil && !hasKey && n.NewOwner == nil
	case TxNameTransfer:
		ok = n.Commit == nil && n.Name != "" && n.Salt == nil && n.NewOwner != nil
	case TxNameUpdateKey:
		ok = n.Commit == nil && n.Name != "" && n.Salt == nil && hasKey && n.NewOwner == nil
	}
	if !ok {
		return errors.New("tx: name_op fields not used by this tx type")
	}
	return nil
}

// checkName validates a name tx against the state (no mutation) and returns
// the name fee to burn on top of the transaction fee.
func (s *State) checkName(p *Params, pol *pqc.Policy, t *Tx, fee, balance uint64) (uint64, error) {
	np := p.NameRules()
	n := t.NameOp
	var nameFee uint64
	keyOK := func() error {
		if n.KeySuite == 0 && n.KeyPub == nil {
			return nil
		}
		kp := *pol
		kp.Height = s.Height
		if err := names.CheckKey(&kp, n.KeySuite, n.KeyPub); err != nil {
			return fmt.Errorf("%s: %w", t.Type, err)
		}
		return nil
	}
	owned := func(wantActive bool) (*NameState, error) {
		if err := names.ValidTop(n.Name); err != nil {
			return nil, fmt.Errorf("%s: %w", t.Type, err)
		}
		ns := s.Names[n.Name]
		if ns == nil {
			return nil, fmt.Errorf("%s: name not registered", t.Type)
		}
		if ns.Owner != t.From {
			return nil, fmt.Errorf("%s: only the owner may do this", t.Type)
		}
		st := ns.Status(&np, s.Height)
		if st == NameReleased || (wantActive && st != NameActive) {
			return nil, fmt.Errorf("%s: name is %s", t.Type, st)
		}
		return ns, nil
	}
	switch t.Type {
	case TxNameCommit:
		if old := s.NameCommits[commitSlot(t.From, *n.Commit)]; old != nil && satAdd(old.Height, np.CommitMaxAge) >= s.Height {
			return 0, errors.New("name_commit: duplicate commitment")
		}
	case TxNameReveal:
		if err := names.ValidTop(n.Name); err != nil {
			return 0, fmt.Errorf("name_reveal: %w", err)
		}
		if len(n.Salt) < NameSaltMin {
			return 0, errors.New("name_reveal: salt too short")
		}
		if err := keyOK(); err != nil {
			return 0, err
		}
		c := s.NameCommits[commitSlot(t.From, NameCommitHash(p.ChainID, n.Name, t.From, n.Salt))]
		if c == nil || c.From != t.From {
			return 0, errors.New("name_reveal: no matching commitment by this sender")
		}
		if satAdd(c.Height, np.CommitMinAge) > s.Height {
			return 0, errors.New("name_reveal: commitment too recent")
		}
		if satAdd(c.Height, np.CommitMaxAge) < s.Height {
			return 0, errors.New("name_reveal: commitment expired")
		}
		if ns := s.Names[n.Name]; ns != nil {
			if st := ns.Status(&np, s.Height); st != NameReleased {
				return 0, fmt.Errorf("name_reveal: name is %s", st)
			}
		}
		if _, ok := addU(s.Height, np.Term); !ok {
			return 0, ErrOverflow
		}
		nameFee = np.NameFee(n.Name)
	case TxNameRenew:
		ns, err := owned(false)
		if err != nil {
			return 0, err
		}
		ne, ok1 := addU(ns.Expiry, np.Term)
		span, ok2 := mulU(np.Term, np.MaxTerms)
		limit, ok3 := addU(s.Height, span)
		if !ok1 || !ok2 || !ok3 {
			return 0, ErrOverflow
		}
		if ne > limit {
			return 0, fmt.Errorf("name_renew: expiry would be more than %d terms ahead", np.MaxTerms)
		}
		nameFee = np.NameFee(n.Name)
	case TxNameTransfer:
		if _, err := owned(true); err != nil {
			return 0, err
		}
		if err := keyOK(); err != nil {
			return 0, err
		}
	case TxNameUpdateKey:
		if _, err := owned(true); err != nil {
			return 0, err
		}
		if err := keyOK(); err != nil {
			return 0, err
		}
	}
	if need, ok := addU(fee, nameFee); !ok || balance < need {
		return 0, fmt.Errorf("%s: insufficient balance for the name fee", t.Type)
	}
	return nameFee, nil
}

// applyName mutates the state for a name tx checked by checkName.
func (s *State) applyName(p *Params, t *Tx, nameFee uint64) {
	np := p.NameRules()
	n := t.NameOp
	s.Accounts[t.From].Balance -= nameFee
	s.Burned += nameFee
	s.BurnedNames += nameFee
	switch t.Type {
	case TxNameCommit:
		s.NameCommits[commitSlot(t.From, *n.Commit)] = &NameCommit{From: t.From, Height: s.Height}
	case TxNameReveal:
		delete(s.NameCommits, commitSlot(t.From, NameCommitHash(p.ChainID, n.Name, t.From, n.Salt)))
		s.Names[n.Name] = &NameState{Name: n.Name, Owner: t.From, Expiry: s.Height + np.Term, Registered: s.Height,
			KeySuite: n.KeySuite, KeyPub: n.KeyPub, KeyEpoch: s.Height}
	case TxNameRenew:
		s.Names[n.Name].Expiry += np.Term
	case TxNameTransfer:
		ns := s.Names[n.Name]
		ns.Owner, ns.KeySuite, ns.KeyPub, ns.KeyEpoch = *n.NewOwner, n.KeySuite, n.KeyPub, s.Height
	case TxNameUpdateKey:
		ns := s.Names[n.Name]
		ns.KeySuite, ns.KeyPub, ns.KeyEpoch = n.KeySuite, n.KeyPub, s.Height
	}
}

// pruneNameCommits drops void commitments (memory only: checkName already
// treats them as absent).
func (s *State) pruneNameCommits(p *Params) {
	if len(s.NameCommits) == 0 {
		return
	}
	maxAge := p.NameRules().CommitMaxAge
	if p.NamesV2Active(s.Height) {
		maxAge = p.NameRulesV2().CommitMax
	}
	for k, c := range s.NameCommits {
		if satAdd(c.Height, maxAge) < s.Height {
			delete(s.NameCommits, k)
		}
	}
}

// nameRootParts commits the name state; empty for a chain that never saw a
// name tx, so old state roots are unchanged. From NamesV2Height the names
// live in the Merkle tree instead (State.Root, smt.go).
func (s *State) nameRootParts() [][]byte {
	if s.NamesV2 {
		return s.nameAuxPartsV2()
	}
	if len(s.Names) == 0 && len(s.NameCommits) == 0 && s.BurnedNames == 0 {
		return nil
	}
	parts := [][]byte{[]byte("SRN-Names-v1"), u64(uint64(len(s.Names)))}
	ks := make([]string, 0, len(s.Names))
	for k := range s.Names {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	for _, k := range ks {
		n := s.Names[k]
		parts = append(parts, []byte(k), n.Owner[:], u64(n.Expiry), u64(n.Registered), u16(n.KeySuite), n.KeyPub, u64(n.KeyEpoch))
	}
	parts = append(parts, s.commitParts()...)
	return append(parts, u64(s.BurnedNames))
}

// commitParts encodes the live commitments in slot order.
func (s *State) commitParts() [][]byte {
	var parts [][]byte
	cs := make([]Hash, 0, len(s.NameCommits))
	for k := range s.NameCommits {
		cs = append(cs, k)
	}
	sort.Slice(cs, func(i, j int) bool { return string(cs[i][:]) < string(cs[j][:]) })
	parts = append(parts, u64(uint64(len(cs))))
	for _, k := range cs {
		c := s.NameCommits[k]
		parts = append(parts, k[:], c.From[:], u64(c.Height))
	}
	return parts
}

// NameView is the chain.name RPC answer.
type NameView struct {
	ChainID    string   `json:"chain_id"`
	Name       string   `json:"name"`
	Status     string   `json:"status"` // active | grace | released | unknown
	Owner      *Address `json:"owner,omitempty"`
	Expiry     uint64   `json:"expiry_height,omitempty"`
	GraceEnd   uint64   `json:"grace_end_height,omitempty"`
	Registered uint64   `json:"registered_height,omitempty"`
	KeySuite   uint16   `json:"key_suite,omitempty"`
	KeyPub     []byte   `json:"key_pub,omitempty"`
	KeyEpoch   uint64   `json:"key_epoch,omitempty"`
	Height     uint64   `json:"height"`       // state height the view was taken at
	FeePerTerm uint64   `json:"fee_per_term"` // burned per registration or renewal
	// v0.2
	V2          bool         `json:"names_v2,omitempty"`
	Policy      *NamePolicy  `json:"policy,omitempty"`
	Epoch       uint64       `json:"epoch,omitempty"`
	EpochHeight uint64       `json:"epoch_height,omitempty"`
	MinSeq      uint64       `json:"min_seq,omitempty"`
	Nonce       uint64       `json:"action_nonce,omitempty"`
	Pending     *NamePending `json:"pending,omitempty"`
	Premium     uint64       `json:"premium,omitempty"`        // release premium a reveal at Height+1 would burn
	Confirm     uint64       `json:"confirm_blocks,omitempty"` // depth an epoch change needs before resolution
}

// NameInfo reports name at this state's height.
func (s *State) NameInfo(p *Params, name string) NameView {
	if s.NamesV2 {
		return s.nameInfoV2(p, name)
	}
	np := p.NameRules()
	v := NameView{ChainID: p.ChainID, Name: name, Status: NameUnknown, Height: s.Height, FeePerTerm: np.NameFee(name)}
	ns := s.Names[name]
	if ns == nil {
		return v
	}
	owner := ns.Owner
	v.Status, v.Owner, v.Expiry, v.GraceEnd, v.Registered = ns.Status(&np, s.Height), &owner, ns.Expiry, satAdd(ns.Expiry, np.Grace), ns.Registered
	v.KeySuite, v.KeyPub, v.KeyEpoch = ns.KeySuite, ns.KeyPub, ns.KeyEpoch
	return v
}

func (s *State) nameInfoV2(p *Params, name string) NameView {
	np := p.NameRulesV2()
	rent := nameRent(s.Genesis, len(name))
	if p.NamesTiersActive(s.Height) {
		rent = NameFeeV2(s.Genesis, name)
	}
	v := NameView{ChainID: p.ChainID, Name: name, Status: NameUnknown, Height: s.Height, FeePerTerm: rent, V2: true, Confirm: np.Confirm}
	ns := s.Names[name]
	if ns == nil {
		return v
	}
	owner := ns.Owner
	v.Status, v.Owner, v.Expiry, v.GraceEnd, v.Registered = ns.StatusV2(&np, s.Height), &owner, ns.Expiry, satAdd(ns.Expiry, np.Grace), ns.Registered
	v.Policy, v.Epoch, v.EpochHeight, v.MinSeq, v.Nonce, v.Pending = ns.Policy, ns.Epoch, ns.EpochHeight, ns.MinSeq, ns.Nonce, ns.Pending
	if v.Status == NameReleased {
		v.Premium = np.NamePremium(v.FeePerTerm, s.Height+1-v.GraceEnd)
	}
	return v
}

// EntryChecked is Entry plus, for v0.2, the confirmation-depth rule: an
// active name whose epoch changed less than Confirm blocks below the view's
// height is not verifiable yet (as in SPV mode, LeafEntry).
func (v *NameView) EntryChecked() (*names.ChainEntry, error) {
	if v.V2 && v.Status == NameActive && v.Height < satAdd(v.EpochHeight, max(v.Confirm, 1)) {
		return nil, fmt.Errorf("%w: epoch changed at height %d, view at %d, need %d confirmations", ErrUnconfirmedName, v.EpochHeight, v.Height, v.Confirm)
	}
	return v.Entry(), nil
}

// Entry converts a view into the resolver's chain entry. For v0.2 this is
// the pinned-node mode: the view is trusted, not proven (a trust assumption
// the bridge labels; SPV mode uses LightClient.NameEntry instead).
func (v *NameView) Entry() *names.ChainEntry {
	var owner Address
	if v.Owner != nil {
		owner = *v.Owner
	}
	if v.V2 {
		e := &names.ChainEntry{Owner: owner, ChainID: v.ChainID, Active: v.Status == NameActive, V2: true, Epoch: v.Epoch, MinSeq: v.MinSeq,
			Pending: v.Pending != nil, Height: v.Height, Mode: "pinned-node"}
		if v.Policy != nil {
			e.KeySuite, e.KeyPub = v.Policy.CurSuite, v.Policy.CurPub
		}
		return e
	}
	return &names.ChainEntry{Owner: owner, ChainID: v.ChainID, Active: v.Status == NameActive, KeySuite: v.KeySuite, KeyPub: v.KeyPub, Epoch: v.KeyEpoch, Height: v.Height}
}
