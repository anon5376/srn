package chain

// SRN Names v0.2 consensus rules (research/names-council.md, spec §5c).
//
// v0.2 replaces the v0.1 name rules at Params.NamesV2Height (a hard fork):
//   - rent F(L) = ceil(S0 / 10^min(8, L+3)) atoms per term, S0 = genesis
//     supply, 100 % burned; renewal only in the last RenewWindow blocks of a
//     term; Grace blocks in which only the owner can renew (no resolution);
//     after grace a Release-block falling premium ceil(100F(R-d)/R), burned;
//   - commit-reveal: H("SRN-NameCommit", chain_id, claimant, name,
//     policy_hash, salt256), revealed 69..720 blocks later (at tau = 120 s);
//   - a recovery policy {K_cur, H(K_r1), H(K_r2)} fixed at registration;
//     the owner account is K_cur's address; 2-of-3 authorizes transfer,
//     rotation and recovery; the cold pair (K_r1 + K_r2) acts at once, any
//     pair with K_cur waits RecoveryDelay blocks and the cold pair can cancel
//     it; the new K_cur (the buyer, on a transfer) must sign the new policy;
//   - per-name epoch (+1 on transfer, recovery, re-registration) and an
//     optional owner-set min_seq for DHT records;
//   - the name state is a sparse Merkle tree committed in the state root
//     (smt.go), so a light client can prove a name's owner from a header.

import (
	"errors"
	"fmt"
	"math/big"
	"strings"

	"srn/internal/names"
	"srn/internal/pqc"
)

// v0.2 name tx types (name_commit, name_reveal and name_renew are shared with
// v0.1 but follow the v0.2 rules once NamesV2Height is reached).
const (
	TxNamePolicy = "name_policy"  // 2-of-3: transfer, rotation or recovery (new policy)
	TxNameCancel = "name_cancel"  // cold pair cancels a pending K_cur-signed action
	TxNameMinSeq = "name_min_seq" // owner raises the minimum DHT record seq
)

// name_policy actions (bound into the signed digest).
const (
	NameActTransfer = "transfer" // new owner (the buyer signs the new policy)
	NameActRecover  = "recover"  // same holder: rotation or recovery
	NameActCancel   = "cancel"   // name_cancel
)

// Names v0.2 parameter table (research/names-council.md §1, §3, §4). Block
// counts are the council's values at the production block time tau = 120 s;
// DefaultNameParamsV2 rescales the wall-clock windows to a chain's own
// target spacing, so no window is a hard-coded block count.
const (
	NameProductionSpacingMs = 120_000
	NameTermBlocks          = 262_800 // 1 year
	NameRenewWindowBlocks   = 21_600  // last 30 days of a term
	NameGraceBlocksV2       = 21_600  // 30 days, owner-only renewal, no resolution
	NameMaxTermsV2          = 2       // prepaid cap: expiry <= h + 2 terms 
	NameReleaseBlocks       = 20_160  // 28-day falling premium after grace
	NamePremiumMultiplier   = 100     // premium starts at 100 x rent
	NameCommitMinBlocks     = 69      // = k for q = 30 % (also 2.3 h)
	NameCommitMaxBlocks     = 720     // 24 h
	NameRecoveryDelayBlocks = 5_040   // 7 days for any action signed with K_cur
	NameConfirmBlocks       = 69      // light clients: ownership changes >= 69 deep
	NameFeeMaxExp           = 8       // F(L) = ceil(S0 / 10^min(NameFeeMaxExp, L+NameFeeLenOffset))
	NameFeeLenOffset        = 3
	NameSaltV2              = 32 // salt256
	MaxNameAuth             = 3
)

// NameParamsV2 are the v0.2 windows in blocks. Params.NamesV2 overrides the
// defaults (demos and tests use short windows).
type NameParamsV2 struct {
	Term          uint64 `json:"term_blocks"`
	RenewWindow   uint64 `json:"renew_window_blocks"`
	Grace         uint64 `json:"grace_blocks"`
	MaxTerms      uint64 `json:"max_terms"`
	Release       uint64 `json:"release_blocks"`
	PremiumMult   uint64 `json:"premium_multiplier"`
	CommitMin     uint64 `json:"commit_min_blocks"`
	CommitMax     uint64 `json:"commit_max_blocks"`
	RecoveryDelay uint64 `json:"recovery_delay_blocks"`
	Confirm       uint64 `json:"confirm_blocks"` // light-client depth for ownership changes
}

// scaleBlocks converts a block count at tau = 120 s to the same wall-clock
// span at spacingMs (rounded up).
func scaleBlocks(n uint64, spacingMs int64) uint64 {
	if spacingMs <= 0 {
		return n
	}
	x := new(big.Int).Mul(new(big.Int).SetUint64(n), big.NewInt(NameProductionSpacingMs))
	x.Add(x, big.NewInt(spacingMs-1))
	x.Div(x, big.NewInt(spacingMs))
	if !x.IsUint64() {
		return ^uint64(0) >> 8
	}
	return max(x.Uint64(), 1)
}

// DefaultNameParamsV2 is the council table rescaled to spacingMs. The
// commit minimum and the confirmation depth never fall below 69 blocks
// (they are race bounds against a 30 % attacker, counted in blocks).
func DefaultNameParamsV2(spacingMs int64) NameParamsV2 {
	return NameParamsV2{
		Term:          scaleBlocks(NameTermBlocks, spacingMs),
		RenewWindow:   scaleBlocks(NameRenewWindowBlocks, spacingMs),
		Grace:         scaleBlocks(NameGraceBlocksV2, spacingMs),
		MaxTerms:      NameMaxTermsV2,
		Release:       scaleBlocks(NameReleaseBlocks, spacingMs),
		PremiumMult:   NamePremiumMultiplier,
		CommitMin:     max(scaleBlocks(NameCommitMinBlocks, spacingMs), NameCommitMinBlocks),
		CommitMax:     max(scaleBlocks(NameCommitMaxBlocks, spacingMs), NameCommitMaxBlocks),
		RecoveryDelay: scaleBlocks(NameRecoveryDelayBlocks, spacingMs),
		Confirm:       NameConfirmBlocks,
	}
}

func (np *NameParamsV2) validate() error {
	if np.Term == 0 || np.Grace == 0 || np.MaxTerms == 0 || np.Release == 0 || np.CommitMin == 0 ||
		np.CommitMax <= np.CommitMin || np.RecoveryDelay == 0 || np.Confirm == 0 || np.PremiumMult == 0 {
		return errors.New("params: names_v2: every window must be set (commit_max > commit_min >= 1)")
	}
	if np.RenewWindow == 0 || np.RenewWindow > np.Term {
		return errors.New("params: names_v2: renew window must be in [1, term]")
	}
	if _, ok := mulU(np.Term, np.MaxTerms); !ok {
		return errors.New("params: names_v2: term * max_terms overflows")
	}
	return nil
}

// NamesV2Active reports whether the v0.2 name rules apply at height h. A
// params file without names_v2_height never activates them (old chains,
// such as the live public testnet, keep v0.1 until a coordinated hard fork
// sets the height; spec §5c "Hard fork").
func (p *Params) NamesV2Active(h uint64) bool {
	return p.NamesV2Height != nil && h >= *p.NamesV2Height
}

// NamesTiersActive reports whether reveals must register a first-tier name.
func (p *Params) NamesTiersActive(h uint64) bool {
	return p.NamesTiersHeight != nil && h >= *p.NamesTiersHeight
}

// NameRulesV2 returns the chain's v0.2 windows.
func (p *Params) NameRulesV2() NameParamsV2 {
	if p.NamesV2 != nil {
		return *p.NamesV2
	}
	return DefaultNameParamsV2(p.TargetSpacing)
}

// NameTierFeeMultiplier is the consensus rent multiplier for all four tiers.
const NameTierFeeMultiplier uint64 = 1

// NameFeeV2 is the burned rent per term: ceil(S0 / 10^min(8, L+3)) atoms.
// It reads the genesis supply only, so two chains that differ in current
// supply burn the same rent (council §1: indexing to parent supply made the
// supply update non-monotone).
func NameFeeV2(genesisSupply uint64, name string) uint64 {
	if tier := names.Tier(name); tier != "" {
		label := strings.TrimSuffix(names.Registrable(name), "."+tier)
		rent, ok := mulU(nameRent(genesisSupply, len(label)), NameTierFeeMultiplier)
		if !ok {
			return ^uint64(0)
		}
		return rent
	}
	return nameRent(genesisSupply, len(name))
}

func nameRent(genesisSupply uint64, length int) uint64 {
	e := min(NameFeeMaxExp, length+NameFeeLenOffset)
	d := uint64(1)
	for i := 0; i < e; i++ {
		d *= 10
	}
	return genesisSupply/d + boolU(genesisSupply%d != 0)
}

// NamePremium is the falling release premium d blocks after a name left
// grace: ceil(mult * fee * (R - d) / R) for d < R, else 0. Burned.
func (np *NameParamsV2) NamePremium(fee, d uint64) uint64 {
	if d >= np.Release || fee == 0 {
		return 0
	}
	x := new(big.Int).Mul(new(big.Int).SetUint64(fee), new(big.Int).SetUint64(np.PremiumMult))
	x.Mul(x, new(big.Int).SetUint64(np.Release-d))
	r := new(big.Int).SetUint64(np.Release)
	x.Add(x, new(big.Int).Sub(r, big.NewInt(1)))
	x.Div(x, r)
	if !x.IsUint64() {
		return ^uint64(0)
	}
	return x.Uint64()
}

// NamePolicy is a name's key policy: the online key K_cur (whose address is
// the owner account) and the key ids of two offline recovery keys. R1 = R2 =
// zero marks a legacy policy (a v0.1 name migrated at the fork).
type NamePolicy struct {
	CurSuite uint16 `json:"cur_suite"`
	CurPub   []byte `json:"cur_pub,omitempty"`
	R1       Hash   `json:"r1"`
	R2       Hash   `json:"r2"`
}

func (pl *NamePolicy) encode() []byte {
	if pl == nil {
		return nil
	}
	return pqc.Encode(u16(pl.CurSuite), pl.CurPub, pl.R1[:], pl.R2[:])
}

// Hash is the policy commitment carried in the registration commitment.
func (pl *NamePolicy) Hash() Hash { return Hash(pqc.H("SRN-NamePolicy-v2", pl.encode())) }

// Owner is the account address of K_cur.
func (pl *NamePolicy) Owner() Address { return AddressOf(pl.CurSuite, pl.CurPub) }

// Legacy reports a migrated v0.1 policy without recovery keys.
func (pl *NamePolicy) Legacy() bool { return pl.R1 == (Hash{}) && pl.R2 == (Hash{}) }

// RecoveryKeyID is the commitment H(K_r) to a recovery key.
func RecoveryKeyID(suite uint16, pub []byte) Hash { return Hash(pqc.KeyID(suite, pub)) }

// check validates a full (non-legacy) policy: K_cur is an allowed hybrid
// key, and the two recovery keys are distinct, non-zero and not K_cur.
func (pl *NamePolicy) check(pol *pqc.Policy, h uint64) error {
	if pl == nil {
		return errors.New("names: missing policy")
	}
	kp := *pol
	kp.Height = h
	if err := names.CheckKey(&kp, pl.CurSuite, pl.CurPub); err != nil {
		return fmt.Errorf("names: policy K_cur: %w", err)
	}
	cur := RecoveryKeyID(pl.CurSuite, pl.CurPub)
	if pl.R1 == (Hash{}) || pl.R2 == (Hash{}) || pl.R1 == pl.R2 || pl.R1 == cur || pl.R2 == cur {
		return errors.New("names: policy needs two distinct recovery keys, neither equal to K_cur")
	}
	return nil
}

// NameAuth is one policy key's signature over a NameActionDigest. Role 0 is
// K_cur (Pub may be omitted: the policy holds it), 1 and 2 the recovery keys
// (Pub required; its key id must match the policy).
type NameAuth struct {
	Role  uint8  `json:"role"`
	Suite uint16 `json:"suite"`
	Pub   []byte `json:"pub,omitempty"`
	Sig   []byte `json:"sig"`
}

// NamePending is a K_cur-signed action waiting for RecoveryDelay blocks.
type NamePending struct {
	Action     string     `json:"action"`
	Policy     NamePolicy `json:"policy"`
	ActivateAt uint64     `json:"activate_at"`
	Since      uint64     `json:"since"`
}

// NameCommitHashV2 is the v0.2 registration commitment. It binds the
// claimant and the policy, so a copied commitment or reveal is useless.
func NameCommitHashV2(chainID string, claimant Address, name string, policyHash Hash, salt []byte) Hash {
	return Hash(pqc.H("SRN-NameCommit", []byte(chainID), claimant[:], []byte(name), policyHash[:], salt))
}

// NameActionDigest is what every policy key (and the new K_cur) signs for a
// name_policy or name_cancel: it binds chain, name, action, epoch, the
// per-name action nonce, the new policy and its owner address.
func NameActionDigest(chainID, name, action string, epoch, nonce uint64, newPolicy Hash, dest Address) []byte {
	h := pqc.H("SRN-NameAction-v2", []byte(chainID), []byte(name), []byte(action), u64(epoch), u64(nonce), newPolicy[:], dest[:])
	return h[:]
}

func encAuth(a []NameAuth) []byte {
	parts := make([][]byte, 0, len(a))
	for _, x := range a {
		parts = append(parts, pqc.Encode([]byte{x.Role}, u16(x.Suite), x.Pub, x.Sig))
	}
	return pqc.Encode(parts...)
}

// v2 reports whether any v0.2 field is present.
func (n *NameOp) v2() bool {
	return n.Policy != nil || n.Action != "" || n.Auth != nil || n.NewCurSig != nil || n.MinSeq != 0
}

func (n *NameOp) v2SigningParts() [][]byte {
	return [][]byte{[]byte("SRN-NameOp-v2"), n.Policy.encode(), []byte(n.Action), encAuth(n.Auth), n.NewCurSig, u64(n.MinSeq)}
}

func isNameTxV2Only(typ string) bool {
	return typ == TxNamePolicy || typ == TxNameCancel || typ == TxNameMinSeq
}

// wellFormedNameV2 checks which NameOp fields a v0.2 name tx may carry.
func wellFormedNameV2(t *Tx) error {
	n := t.NameOp
	if len(n.Name) > names.MaxNameLen || len(n.Salt) > NameSaltMax || n.KeySuite != 0 || n.KeyPub != nil || n.NewOwner != nil {
		return errors.New("tx: name_op has v0.1 key fields or is oversized")
	}
	if len(n.Auth) > MaxNameAuth || len(n.Action) > 16 || len(n.NewCurSig) > 64<<10 {
		return errors.New("tx: oversized name_op")
	}
	if n.Policy != nil && len(n.Policy.CurPub) > names.MaxKeyBytes {
		return errors.New("tx: oversized policy key")
	}
	for _, a := range n.Auth {
		if len(a.Pub) > names.MaxKeyBytes || len(a.Sig) > 64<<10 {
			return errors.New("tx: oversized name auth")
		}
	}
	noAuth := n.Action == "" && n.Auth == nil && n.NewCurSig == nil
	var ok bool
	switch t.Type {
	case TxNameCommit:
		ok = n.Commit != nil && n.Name == "" && n.Salt == nil && n.Policy == nil && noAuth && n.MinSeq == 0
	case TxNameReveal:
		ok = n.Commit == nil && n.Name != "" && len(n.Salt) == NameSaltV2 && n.Policy != nil && noAuth && n.MinSeq == 0
	case TxNameRenew:
		ok = n.Commit == nil && n.Name != "" && n.Salt == nil && n.Policy == nil && noAuth && n.MinSeq == 0
	case TxNameMinSeq:
		ok = n.Commit == nil && n.Name != "" && n.Salt == nil && n.Policy == nil && noAuth && n.MinSeq != 0
	case TxNamePolicy:
		ok = n.Commit == nil && n.Name != "" && n.Salt == nil && n.Policy != nil && n.MinSeq == 0 &&
			(n.Action == NameActTransfer || n.Action == NameActRecover)
	case TxNameCancel:
		ok = n.Commit == nil && n.Name != "" && n.Salt == nil && n.Policy == nil && n.MinSeq == 0 &&
			n.Action == NameActCancel && n.NewCurSig == nil && len(n.Auth) >= 2
	}
	if !ok {
		return errors.New("tx: name_op fields not used by this tx type")
	}
	return nil
}

// Status of a v0.2 name at height h (same thresholds, v0.2 grace).
func (n *NameState) StatusV2(np *NameParamsV2, h uint64) string {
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

// authRoles verifies the authorizations of a name_policy / name_cancel
// against the current policy and returns the set of roles that signed.
func authRoles(pl *NamePolicy, pol *pqc.Policy, h uint64, auth []NameAuth, digest []byte) (map[uint8]bool, error) {
	roles := map[uint8]bool{}
	for _, a := range auth {
		if roles[a.Role] {
			return nil, errors.New("names: duplicate authorization role")
		}
		suite, pub := a.Suite, a.Pub
		switch a.Role {
		case 0:
			if pub == nil {
				suite, pub = pl.CurSuite, pl.CurPub
			}
			if suite != pl.CurSuite || string(pub) != string(pl.CurPub) {
				return nil, errors.New("names: role 0 signature is not by K_cur")
			}
		case 1, 2:
			want := pl.R1
			if a.Role == 2 {
				want = pl.R2
			}
			if pl.Legacy() || RecoveryKeyID(suite, pub) != want {
				return nil, fmt.Errorf("names: role %d key is not the committed recovery key", a.Role)
			}
		default:
			return nil, errors.New("names: unknown authorization role")
		}
		if !pol.Allows(suite, h) || suite == pqc.SigSession {
			return nil, errors.New("names: authorization suite not allowed")
		}
		if err := pqc.Verify(suite, pub, digest, a.Sig); err != nil {
			return nil, fmt.Errorf("names: role %d signature: %w", a.Role, err)
		}
		roles[a.Role] = true
	}
	return roles, nil
}

// checkNameV2 validates a v0.2 name tx (no mutation) and returns the rent
// and premium to burn on top of the transaction fee.
func (s *State) checkNameV2(p *Params, pol *pqc.Policy, t *Tx, fee, balance uint64) (uint64, uint64, error) {
	np := p.NameRulesV2()
	n := t.NameOp
	var rent, premium uint64
	get := func() (*NameState, error) {
		if err := names.ValidRegistrable(n.Name, p.NamesTiersActive(s.Height) && strings.Contains(n.Name, ".")); err != nil {
			return nil, fmt.Errorf("%s: %w", t.Type, err)
		}
		ns := s.Names[n.Name]
		if ns == nil || ns.Policy == nil {
			return nil, fmt.Errorf("%s: name not registered", t.Type)
		}
		return ns, nil
	}
	switch t.Type {
	case TxNameCommit:
		if old := s.NameCommits[commitSlot(t.From, *n.Commit)]; old != nil && satAdd(old.Height, np.CommitMax) >= s.Height {
			return 0, 0, errors.New("name_commit: duplicate commitment")
		}
	case TxNameReveal:
		if err := names.ValidRegistrable(n.Name, p.NamesTiersActive(s.Height)); err != nil {
			return 0, 0, fmt.Errorf("name_reveal: %w", err)
		}
		if err := n.Policy.check(pol, s.Height); err != nil {
			return 0, 0, fmt.Errorf("name_reveal: %w", err)
		}
		if n.Policy.Owner() != t.From {
			return 0, 0, errors.New("name_reveal: the claimant must be the policy's K_cur")
		}
		c := s.NameCommits[commitSlot(t.From, NameCommitHashV2(p.ChainID, t.From, n.Name, n.Policy.Hash(), n.Salt))]
		if c == nil || c.From != t.From {
			return 0, 0, errors.New("name_reveal: no matching commitment by this sender")
		}
		if satAdd(c.Height, np.CommitMin) > s.Height {
			return 0, 0, errors.New("name_reveal: commitment too recent")
		}
		if satAdd(c.Height, np.CommitMax) < s.Height {
			return 0, 0, errors.New("name_reveal: commitment expired")
		}
		rent = NameFeeV2(s.Genesis, n.Name)
		if ns := s.Names[n.Name]; ns != nil {
			if st := ns.StatusV2(&np, s.Height); st != NameReleased {
				return 0, 0, fmt.Errorf("name_reveal: name is %s", st)
			}
			premium = np.NamePremium(rent, s.Height-satAdd(ns.Expiry, np.Grace))
		}
		if _, ok := addU(s.Height, np.Term); !ok {
			return 0, 0, ErrOverflow
		}
	case TxNameRenew:
		ns, err := get()
		if err != nil {
			return 0, 0, err
		}
		if ns.Owner != t.From {
			return 0, 0, errors.New("name_renew: only the owner may do this")
		}
		st := ns.StatusV2(&np, s.Height)
		if st == NameReleased {
			return 0, 0, errors.New("name_renew: name is released")
		}
		if st == NameActive && satAdd(s.Height, np.RenewWindow) < ns.Expiry { // checked (A9-H7)
			return 0, 0, fmt.Errorf("name_renew: renewal opens %d blocks before expiry", np.RenewWindow)
		}
		ne, ok1 := addU(ns.Expiry, np.Term)
		span, ok2 := mulU(np.Term, np.MaxTerms)
		limit, ok3 := addU(s.Height, span)
		if !ok1 || !ok2 || !ok3 {
			return 0, 0, ErrOverflow
		}
		if ne > limit {
			return 0, 0, fmt.Errorf("name_renew: expiry would be more than %d terms ahead", np.MaxTerms)
		}
		rent = NameFeeV2(s.Genesis, n.Name)
	case TxNameMinSeq:
		ns, err := get()
		if err != nil {
			return 0, 0, err
		}
		if ns.Owner != t.From {
			return 0, 0, errors.New("name_min_seq: only the owner may do this")
		}
		if ns.StatusV2(&np, s.Height) != NameActive {
			return 0, 0, errors.New("name_min_seq: name is not active")
		}
		if n.MinSeq <= ns.MinSeq {
			return 0, 0, errors.New("name_min_seq: min_seq must increase")
		}
	case TxNamePolicy:
		ns, err := get()
		if err != nil {
			return 0, 0, err
		}
		st := ns.StatusV2(&np, s.Height)
		if st == NameReleased || (n.Action == NameActTransfer && st != NameActive) {
			return 0, 0, fmt.Errorf("name_policy: name is %s", st)
		}
		if err := n.Policy.check(pol, s.Height); err != nil {
			return 0, 0, fmt.Errorf("name_policy: new %w", err)
		}
		d := NameActionDigest(p.ChainID, n.Name, n.Action, ns.Epoch, ns.Nonce, n.Policy.Hash(), n.Policy.Owner())
		if pqc.Verify(n.Policy.CurSuite, n.Policy.CurPub, d, n.NewCurSig) != nil {
			return 0, 0, errors.New("name_policy: the new K_cur (the buyer) has not signed the new policy")
		}
		if ns.Policy.Legacy() {
			if ns.Owner != t.From || len(n.Auth) != 0 {
				return 0, 0, errors.New("name_policy: a legacy (v0.1) name upgrades by an owner tx without authorizations")
			}
			break
		}
		roles, err := authRoles(ns.Policy, pol, s.Height, n.Auth, d)
		if err != nil {
			return 0, 0, fmt.Errorf("name_policy: %w", err)
		}
		if len(roles) < 2 {
			return 0, 0, errors.New("name_policy: needs 2 of the 3 policy keys")
		}
		if !coldPair(n.Auth) && ns.Pending != nil {
			return 0, 0, errors.New("name_policy: an action is already pending (the cold pair may cancel it)")
		}
	case TxNameCancel:
		ns, err := get()
		if err != nil {
			return 0, 0, err
		}
		if ns.Pending == nil {
			return 0, 0, errors.New("name_cancel: nothing pending")
		}
		d := NameActionDigest(p.ChainID, n.Name, NameActCancel, ns.Epoch, ns.Nonce, ns.Pending.Policy.Hash(), ns.Pending.Policy.Owner())
		roles, err := authRoles(ns.Policy, pol, s.Height, n.Auth, d)
		if err != nil {
			return 0, 0, fmt.Errorf("name_cancel: %w", err)
		}
		if !roles[1] || !roles[2] {
			return 0, 0, errors.New("name_cancel: only the cold pair (both recovery keys) may cancel")
		}
	default:
		return 0, 0, fmt.Errorf("%s: not a names v0.2 transaction", t.Type)
	}
	need, ok1 := addU(fee, rent)
	need, ok2 := addU(need, premium)
	if !ok1 || !ok2 || balance < need {
		return 0, 0, fmt.Errorf("%s: insufficient balance for the name rent and premium", t.Type)
	}
	return rent, premium, nil
}

// coldPair reports whether both recovery keys signed (checked by authRoles).
func coldPair(auth []NameAuth) bool {
	var r1, r2 bool
	for _, a := range auth {
		r1, r2 = r1 || a.Role == 1, r2 || a.Role == 2
	}
	return r1 && r2
}

// newEpoch installs pl as the name's policy at height h: owner = K_cur's
// address, epoch + 1 (every older record and delegation stops verifying),
// min_seq reset (it is per epoch), pending action dropped.
func (ns *NameState) newEpoch(pl NamePolicy, h uint64) {
	ns.Policy = &pl
	ns.Owner = pl.Owner()
	ns.Epoch++
	ns.EpochHeight = h
	ns.MinSeq = 0
	ns.Pending = nil
}

// applyNameV2 mutates the state for a v0.2 name tx checked by checkNameV2.
func (s *State) applyNameV2(p *Params, t *Tx, rent, premium uint64) {
	np := p.NameRulesV2()
	n := t.NameOp
	s.Accounts[t.From].Balance -= rent + premium
	s.Burned += rent + premium
	s.BurnedNames += rent + premium
	s.BurnedNamePremium += premium
	switch t.Type {
	case TxNameCommit:
		s.NameCommits[commitSlot(t.From, *n.Commit)] = &NameCommit{From: t.From, Height: s.Height}
		return // commitments live in the flat part of the root
	case TxNameReveal:
		delete(s.NameCommits, commitSlot(t.From, NameCommitHashV2(p.ChainID, t.From, n.Name, n.Policy.Hash(), n.Salt)))
		var epoch uint64
		if old := s.Names[n.Name]; old != nil {
			epoch = old.Epoch // re-registration: the epoch keeps rising
		}
		ns := &NameState{Name: n.Name, Expiry: s.Height + np.Term, Registered: s.Height, Epoch: epoch}
		ns.newEpoch(*n.Policy, s.Height)
		s.Names[n.Name] = ns
	case TxNameRenew:
		s.Names[n.Name].Expiry += np.Term
	case TxNameMinSeq:
		s.Names[n.Name].MinSeq = n.MinSeq
	case TxNamePolicy:
		ns := s.Names[n.Name]
		ns.Nonce++
		if coldPair(n.Auth) || ns.Policy.Legacy() {
			ns.newEpoch(*n.Policy, s.Height)
		} else {
			ns.Pending = &NamePending{Action: n.Action, Policy: *n.Policy, ActivateAt: satAdd(s.Height, np.RecoveryDelay), Since: s.Height}
		}
	case TxNameCancel:
		ns := s.Names[n.Name]
		ns.Nonce++
		ns.Pending = nil
	}
	s.touchNames()
}

// namesBeginBlock runs the per-block name upkeep at height s.Height: the
// one-time migration at the fork height and due pending actions.
func (s *State) namesBeginBlock(p *Params) {
	if !p.NamesV2Active(s.Height) {
		return
	}
	if !s.NamesV2 {
		s.migrateNamesV2()
	}
	np := p.NameRulesV2()
	for _, ns := range s.Names {
		if ns.Pending == nil || ns.Pending.ActivateAt > s.Height {
			continue
		}
		if ns.StatusV2(&np, s.Height) == NameReleased {
			ns.Pending = nil
		} else {
			ns.newEpoch(ns.Pending.Policy, s.Height)
		}
		s.touchNames()
	}
}

// migrateNamesV2 converts v0.1 names at the fork height: the owner account's
// key becomes K_cur of a legacy policy (no recovery keys; the owner alone
// may install a full policy), the v0.1 record key is dropped (v0.1 records
// stop verifying: owners must publish v0.2 records), the epoch moves past
// the v0.1 key epoch and the epoch height is the fork height, so light
// clients wait the confirmation depth before resolving migrated names.
func (s *State) migrateNamesV2() {
	s.NamesV2 = true
	for _, ns := range s.Names {
		pl := NamePolicy{}
		if a := s.Accounts[ns.Owner]; a != nil && a.Pub != nil {
			pl.CurSuite, pl.CurPub = a.Suite, a.Pub
		}
		ns.Policy = &pl
		ns.Epoch = ns.KeyEpoch + 1
		ns.EpochHeight = s.Height
		ns.KeySuite, ns.KeyPub, ns.KeyEpoch = 0, nil, 0
	}
	s.touchNames()
}

// AdvanceTo moves the state to height h for building or applying the block
// at h: void commitments are pruned and the v0.2 per-block upkeep runs
// (fork migration, due pending actions). Every path that applies txs at a
// new height (blocks, templates, mempool checks) goes through it, so all of
// them see the same name state.
func (s *State) AdvanceTo(p *Params, h uint64) {
	s.Height = h
	s.pruneNameCommits(p)
	s.namesBeginBlock(p)
}

// touchNames invalidates the cached names Merkle root.
func (s *State) touchNames() { s.nroot = nil }

// nameAuxPartsV2 is the v0.2 name data kept in the flat part of the root:
// live commitments and the burn counters (the names themselves are in the
// Merkle tree).
func (s *State) nameAuxPartsV2() [][]byte {
	parts := [][]byte{[]byte("SRN-NamesAux-v2")}
	parts = append(parts, s.commitParts()...)
	return append(parts, u64(s.BurnedNames), u64(s.BurnedNamePremium))
}
