package chain

import (
	"errors"
	"fmt"
	"math/big"
	"math/bits"
	"sort"

	"srn/internal/pqc"
)

// ErrBadSignature marks txs whose signature fails; the RPC layer drops the submitting session.
var ErrBadSignature = errors.New("tx: bad signature")

// Params are consensus parameters (spec §6, §9; economics in spec/economics.md).
type Params struct {
	ChainID        string    `json:"chain_id"`
	PoW            PoWParams `json:"pow"`
	TargetSpacing  int64     `json:"target_spacing_ms"`
	ASERTHalfLife  int64     `json:"asert_half_life_ms"`
	InitialTarget  string    `json:"initial_target"`
	BurnBps        uint64    `json:"burn_bps"`         // b: share of settled channel value burned
	IssueBps       uint64    `json:"issue_bps"`        // alpha: new issuance per settled value, must be < BurnBps
	FloorPPM       uint64    `json:"floor_ppm_per_yr"` // eps: tail issuance per year, parts per million of supply
	BlocksPerYear  uint64    `json:"blocks_per_year"`
	DeltaSafe      uint64    `json:"delta_safe"` // claims must land before expiry - DeltaSafe
	MaxBlockBytes  uint64    `json:"max_block_bytes"`
	TargetBlockB   uint64    `json:"target_block_bytes"`
	InitialBaseFee uint64    `json:"initial_base_fee"` // units per byte
	// BaseFeeV2Height activates the minimum-step base-fee rule (re-review R-M1)
	// for the update made by every block at or above this height. 0 = never:
	// params files written before the rule existed keep the legacy rule, so
	// their histories replay unchanged (A7 High 1). `srn genesis` writes 1.
	BaseFeeV2Height uint64            `json:"base_fee_v2_height,omitempty"`
	MaxCheckDepth   uint64            `json:"max_check_depth"` // max hash-chain walk per claim
	Genesis         map[string]uint64 `json:"genesis"`         // address hex -> balance
	GenesisTime     int64             `json:"genesis_time"`
	// Names overrides the name-system parameters; nil = DefaultNameParams.
	Names *NameParams `json:"names,omitempty"`
	// NamesV2Height is the hard-fork height of SRN Names v0.2 (names_v2.go):
	// from it the v0.2 name rules apply and the state root commits the names
	// Merkle tree. Absent = never (old chains keep v0.1 and their roots);
	// `srn genesis` writes 0 for new chains.
	NamesV2Height *uint64 `json:"names_v2_height,omitempty"`
	// NamesTiersHeight activates two-label registration on a v0.2 chain.
	NamesTiersHeight *uint64 `json:"names_tiers_height,omitempty"`
	// NamesV2 overrides the v0.2 windows; nil = DefaultNameParamsV2(spacing).
	NamesV2 *NameParamsV2 `json:"names_v2,omitempty"`
}

func (p *Params) Validate() error {
	if p.IssueBps >= p.BurnBps {
		return errors.New("params: issuance alpha must be strictly below burn b (self-dealing bound)")
	}
	if p.BurnBps > 10000 {
		return errors.New("params: burn > 100%")
	}
	// ASERT divides by the half-life and schedules by the spacing (Astra A8 PoW).
	if p.TargetSpacing <= 0 {
		return errors.New("params: target_spacing_ms must be positive")
	}
	if p.ASERTHalfLife <= 0 {
		return errors.New("params: asert_half_life_ms must be positive")
	}
	// Floor schedule (A7 S4): the per-block floor S*FloorPPM/(1e6*BlocksPerYear)
	// needs a positive divisor, and must not exceed the parent supply, so
	// FloorReward always returns a representable reward of at most S.
	if p.BlocksPerYear == 0 {
		return errors.New("params: blocks_per_year must be positive (floor issuance divisor)")
	}
	if hi, lo := bits.Mul64(1_000_000, p.BlocksPerYear); hi == 0 && p.FloorPPM > lo {
		return fmt.Errorf("params: floor_ppm_per_yr %d exceeds 100%% of supply per block (max %d for %d blocks per year)", p.FloorPPM, lo, p.BlocksPerYear)
	}
	if p.Names != nil {
		if err := p.Names.validate(); err != nil {
			return err
		}
	}
	if p.NamesTiersHeight != nil && (p.NamesV2Height == nil || *p.NamesTiersHeight < *p.NamesV2Height) {
		return errors.New("params: names_tiers_height requires names_v2_height at or below it")
	}
	if p.NamesV2 != nil {
		return p.NamesV2.validate()
	}
	return nil
}

type Account struct {
	Balance uint64 `json:"balance"`
	Nonce   uint64 `json:"nonce"`
	Suite   uint16 `json:"suite"`
	Pub     []byte `json:"pub,omitempty"`
}

type Channel struct {
	Cid     Hash    `json:"cid"`
	Payer   Address `json:"payer"`
	Payee   Address `json:"payee"`
	Deposit uint64  `json:"deposit"`
	Unit    uint64  `json:"unit"`
	Anchor  Hash    `json:"anchor"`
	N       uint64  `json:"n"`
	Expiry  uint64  `json:"expiry"`
	Opened  uint64  `json:"opened_height"`
	Closed  bool    `json:"closed"`
	// settlement record
	ClaimedUnits uint64 `json:"claimed_units"`
	PaidPayee    uint64 `json:"paid_payee"`
	Burned       uint64 `json:"burned"`
	Issued       uint64 `json:"issued"`
	Refunded     uint64 `json:"refunded"`
	ClosedHeight uint64 `json:"closed_height"`
}

// Supply accounting: Supply = genesis + Issued - Burned, always equal to
// sum(balances) + sum(open channel deposits). Checked by Audit().
type State struct {
	Height   uint64               `json:"height"`
	BaseFee  uint64               `json:"base_fee"`
	Accounts map[Address]*Account `json:"accounts"`
	Channels map[Hash]*Channel    `json:"channels"`
	Genesis  uint64               `json:"genesis_supply"`
	Issued   uint64               `json:"issued"`
	Burned   uint64               `json:"burned"`
	// per-category breakdown for reports
	IssuedFloor  uint64 `json:"issued_floor"`
	IssuedRelay  uint64 `json:"issued_settlement"`
	BurnedFees   uint64 `json:"burned_base_fees"`
	BurnedSettle uint64 `json:"burned_settlement"`
	// SRN Names (names.go)
	Names       map[string]*NameState `json:"names,omitempty"`
	NameCommits map[Hash]*NameCommit  `json:"name_commits,omitempty"`
	BurnedNames uint64                `json:"burned_names,omitempty"`
	// SRN Names v0.2 (names_v2.go): set from NamesV2Height on; switches the
	// state root to H("SRN-State-v2", flat root, names Merkle root).
	NamesV2           bool   `json:"names_v2,omitempty"`
	BurnedNamePremium uint64 `json:"burned_name_premium,omitempty"` // part of BurnedNames
	nroot             *Hash  // cached names Merkle root; nil = recompute (touchNames)
}

func (s *State) Supply() uint64 { return s.Genesis + s.Issued - s.Burned }

func (s *State) Clone() *State {
	c := *s
	c.Accounts = make(map[Address]*Account, len(s.Accounts))
	for k, v := range s.Accounts {
		a := *v
		c.Accounts[k] = &a
	}
	c.Channels = make(map[Hash]*Channel, len(s.Channels))
	for k, v := range s.Channels {
		ch := *v
		c.Channels[k] = &ch
	}
	c.Names = make(map[string]*NameState, len(s.Names))
	for k, v := range s.Names {
		n := *v
		c.Names[k] = &n
	}
	// NameState values are copied; their Policy and Pending pointers are
	// never mutated in place (replaced on change), so sharing them is safe.
	c.NameCommits = make(map[Hash]*NameCommit, len(s.NameCommits))
	for k, v := range s.NameCommits {
		x := *v
		c.NameCommits[k] = &x
	}
	return &c
}

func (s *State) acct(a Address) *Account {
	x, ok := s.Accounts[a]
	if !ok {
		x = &Account{}
		s.Accounts[a] = x
	}
	return x
}

func GenesisState(p *Params) (*State, error) {
	s := &State{BaseFee: p.InitialBaseFee, Accounts: map[Address]*Account{}, Channels: map[Hash]*Channel{},
		Names: map[string]*NameState{}, NameCommits: map[Hash]*NameCommit{}, NamesV2: p.NamesV2Active(0)}
	keys := make([]string, 0, len(p.Genesis))
	for k := range p.Genesis {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		var a Address
		if err := a.UnmarshalJSON([]byte(`"` + k + `"`)); err != nil {
			return nil, err
		}
		// The total must fit Supply()'s uint64 result (A7 S4); then every
		// balance, a part of it, fits too.
		total, carry := bits.Add64(s.Genesis, p.Genesis[k], 0)
		if carry != 0 {
			return nil, errors.New("genesis: allocations total more than 2^64-1 atoms")
		}
		s.acct(a).Balance += p.Genesis[k]
		s.Genesis = total
	}
	return s, nil
}

// Root commits to the full state. Before NamesV2Height it is one flat hash
// (sorted canonical encoding); from it, H("SRN-State-v2", flat, names root),
// where the flat part keeps accounts, channels, totals and live name
// commitments and the names Merkle tree (smt.go) holds every name, so a
// light client can check one name against a header with a short proof.
func (s *State) Root() Hash {
	flat := s.flatRoot()
	if !s.NamesV2 {
		return flat
	}
	nr := s.NamesRoot()
	return StateRootV2(flat, nr)
}

// StateRootV2 combines the flat root and the names Merkle root.
func StateRootV2(flat, namesRoot Hash) Hash {
	return Hash(pqc.H("SRN-State-v2", flat[:], namesRoot[:]))
}

func (s *State) flatRoot() Hash {
	var parts [][]byte
	addrs := make([]Address, 0, len(s.Accounts))
	for a := range s.Accounts {
		addrs = append(addrs, a)
	}
	sort.Slice(addrs, func(i, j int) bool { return string(addrs[i][:]) < string(addrs[j][:]) })
	for _, a := range addrs {
		x := s.Accounts[a]
		parts = append(parts, a[:], u64(x.Balance), u64(x.Nonce), u16(x.Suite), x.Pub)
	}
	cids := make([]Hash, 0, len(s.Channels))
	for c := range s.Channels {
		cids = append(cids, c)
	}
	sort.Slice(cids, func(i, j int) bool { return string(cids[i][:]) < string(cids[j][:]) })
	for _, c := range cids {
		ch := s.Channels[c]
		cl := uint64(0)
		if ch.Closed {
			cl = 1
		}
		parts = append(parts, c[:], ch.Payer[:], ch.Payee[:], u64(ch.Deposit), u64(ch.Unit), ch.Anchor[:], u64(ch.N), u64(ch.Expiry), u64(cl), u64(ch.ClaimedUnits), u64(ch.PaidPayee), u64(ch.Burned), u64(ch.Issued), u64(ch.Refunded))
	}
	parts = append(parts, u64(s.Height), u64(s.BaseFee), u64(s.Genesis), u64(s.Issued), u64(s.Burned))
	parts = append(parts, s.nameRootParts()...)
	return Hash(pqc.H("SRN-State", parts...))
}

// Audit checks conservation: balances + open deposits == supply.
func (s *State) Audit() error {
	sum := new(big.Int)
	add := func(v uint64) { sum.Add(sum, new(big.Int).SetUint64(v)) }
	for _, a := range s.Accounts {
		add(a.Balance)
	}
	for _, c := range s.Channels {
		if !c.Closed {
			add(c.Deposit)
		} else {
			l := new(big.Int).SetUint64(c.PaidPayee)
			l.Add(l, new(big.Int).SetUint64(c.Refunded)).Add(l, new(big.Int).SetUint64(c.Burned))
			r := new(big.Int).SetUint64(c.Deposit)
			r.Add(r, new(big.Int).SetUint64(c.Issued))
			if l.Cmp(r) != 0 {
				return fmt.Errorf("audit: channel %s settlement does not conserve value", c.Cid.String()[:12])
			}
		}
	}
	sup := new(big.Int).SetUint64(s.Genesis)
	sup.Add(sup, new(big.Int).SetUint64(s.Issued)).Sub(sup, new(big.Int).SetUint64(s.Burned))
	if sum.Cmp(sup) != 0 {
		return fmt.Errorf("audit: balances+deposits %s != supply %s", sum, sup)
	}
	// Supply() reports the total modulo 2^64; an audited state must have a
	// total it reports exactly (A7 S4). sum >= 0, so only the top can fail.
	if !sup.IsUint64() {
		return fmt.Errorf("audit: supply %s exceeds 2^64-1 atoms", sup)
	}
	return nil
}

func mulBps(x, bps uint64) uint64 {
	r := new(big.Int).Mul(new(big.Int).SetUint64(x), new(big.Int).SetUint64(bps))
	return r.Div(r, big.NewInt(10000)).Uint64()
}

// ApplyTx validates and applies tx at the current height (s.Height is the block being built).
// It returns the fee paid to the miner (tip).
func (s *State) ApplyTx(p *Params, pol *pqc.Policy, t *Tx) (uint64, error) {
	if t.ChainID != p.ChainID {
		return 0, errors.New("tx: wrong chain id")
	}
	if err := wellFormed(p, t, s.Height); err != nil {
		return 0, err
	}
	if !pol.Allows(t.Suite, s.Height) || t.Suite == pqc.SigSession {
		return 0, fmt.Errorf("tx: suite %s not allowed for accounts", pqc.SuiteName(t.Suite))
	}
	from, ok := s.Accounts[t.From]
	if !ok {
		from = &Account{} // not inserted unless the tx is valid (state root must not see failed txs)
	}
	pub := from.Pub
	if pub == nil {
		if t.Pub == nil || AddressOf(t.Suite, t.Pub) != t.From {
			return 0, errors.New("tx: unknown account key (first tx must carry pub matching address)")
		}
		pub = t.Pub
	} else if t.Pub != nil {
		return 0, errors.New("tx: key already registered; pub must be omitted")
	} else if t.Suite != from.Suite {
		return 0, errors.New("tx: suite mismatch with registered key")
	}
	if t.Nonce != from.Nonce {
		return 0, fmt.Errorf("tx: bad nonce %d (want %d)", t.Nonce, from.Nonce)
	}
	// Cheap checks first: an unfunded or mis-sequenced tx is rejected before the
	// (milliseconds-expensive) hybrid signature verification (DoS hardening).
	baseCost, ok1 := mulU(s.BaseFee, t.Size())
	fee, ok2 := addU(baseCost, t.Tip)
	if !ok1 || !ok2 {
		return 0, ErrOverflow
	}
	if fee > t.MaxFee {
		return 0, errors.New("tx: max_fee below base_fee*size + tip")
	}
	if from.Balance < fee {
		return 0, errors.New("tx: insufficient balance for fee")
	}
	if err := pqc.Verify(t.Suite, pub, t.SigningBytes(), t.Sig); err != nil {
		return 0, fmt.Errorf("%w: %v", ErrBadSignature, err)
	}
	// Type-specific checks before any mutation.
	var nameFee, premium uint64
	switch t.Type {
	case TxTransfer:
		if t.To == nil || t.Amount == 0 {
			return 0, errors.New("transfer: missing to/amount")
		}
		if need, ok := addU(fee, t.Amount); !ok || from.Balance < need {
			return 0, errors.New("transfer: insufficient balance")
		}
	case TxChannelOpen:
		if t.Payee == nil || t.Anchor == nil || t.Deposit == 0 || t.Unit == 0 || t.ChainN == 0 {
			return 0, errors.New("open: missing fields or zero deposit/unit/n")
		}
		if t.Unit > t.Deposit {
			return 0, errors.New("open: unit larger than deposit")
		}
		if maxU := t.Deposit/t.Unit + boolU(t.Deposit%t.Unit != 0); t.ChainN > maxU {
			return 0, errors.New("open: chain length exceeds ceil(deposit/unit); such tokens could never be claimed")
		}
		// payee == payer is legal: the self-dealing analysis must cover it, not forbid it.
		if t.Expiry <= satAdd(satAdd(s.Height, p.DeltaSafe), 1) { // checked: a sum past 2^64-1 is past every expiry (A9-H7)
			return 0, errors.New("open: expiry too soon")
		}
		if need, ok := addU(fee, t.Deposit); !ok || from.Balance < need {
			return 0, errors.New("open: insufficient balance for deposit")
		}
		if _, ok := s.Channels[ChannelID(t.From, t.Nonce)]; ok {
			return 0, errors.New("open: channel id exists")
		}
	case TxChannelClaim:
		if err := s.checkClaim(p, pol, t); err != nil {
			return 0, err
		}
	case TxChannelRefund:
		if t.Cid == nil {
			return 0, errors.New("refund: missing cid")
		}
		ch, ok := s.Channels[*t.Cid]
		if !ok || ch.Closed {
			return 0, errors.New("refund: no open channel")
		}
		if ch.Payer != t.From {
			return 0, errors.New("refund: only the payer may refund")
		}
		if s.Height < ch.Expiry {
			return 0, errors.New("refund: channel not expired")
		}
	default:
		if !isNameTx(t.Type) {
			return 0, errors.New("tx: unknown type")
		}
		var err error
		if p.NamesV2Active(s.Height) {
			nameFee, premium, err = s.checkNameV2(p, pol, t, fee, from.Balance)
		} else {
			nameFee, err = s.checkName(p, pol, t, fee, from.Balance)
		}
		if err != nil {
			return 0, err
		}
	}
	// Mutate.
	s.Accounts[t.From] = from
	from.Balance -= fee
	s.Burned += baseCost
	s.BurnedFees += baseCost
	if from.Pub == nil {
		from.Pub, from.Suite = t.Pub, t.Suite
	}
	from.Nonce++
	switch t.Type {
	case TxTransfer:
		from.Balance -= t.Amount
		s.acct(*t.To).Balance += t.Amount
	case TxChannelOpen:
		from.Balance -= t.Deposit
		cid := ChannelID(t.From, t.Nonce)
		s.Channels[cid] = &Channel{Cid: cid, Payer: t.From, Payee: *t.Payee, Deposit: t.Deposit, Unit: t.Unit, Anchor: *t.Anchor, N: t.ChainN, Expiry: t.Expiry, Opened: s.Height}
	case TxChannelClaim:
		ch := s.Channels[*t.Cid]
		units := claimUnits(t)
		x, ok := mulU(units, ch.Unit)
		if !ok || x > ch.Deposit {
			x = ch.Deposit
		}
		burn, issue := SettlementSplit(x, p)
		payee := x - burn + issue
		s.acct(ch.Payee).Balance += payee
		s.acct(ch.Payer).Balance += ch.Deposit - x
		s.Burned += burn
		s.BurnedSettle += burn
		s.Issued += issue
		s.IssuedRelay += issue
		ch.Closed, ch.ClaimedUnits, ch.PaidPayee, ch.Burned, ch.Issued, ch.Refunded, ch.ClosedHeight = true, units, payee, burn, issue, ch.Deposit-x, s.Height
	case TxChannelRefund:
		ch := s.Channels[*t.Cid]
		s.acct(ch.Payer).Balance += ch.Deposit
		ch.Closed, ch.Refunded, ch.ClosedHeight = true, ch.Deposit, s.Height
	default:
		if p.NamesV2Active(s.Height) {
			s.applyNameV2(p, t, nameFee, premium)
		} else {
			s.applyName(p, t, nameFee)
		}
	}
	return t.Tip, nil
}

// ErrOverflow rejects any tx whose amounts would wrap uint64 (defect pass 2026-12-06:
// a wrapping tip credited the miner ~2^64 units and the modular audit did not notice).
var ErrOverflow = errors.New("tx: arithmetic overflow")

func addU(a, b uint64) (uint64, bool) { s := a + b; return s, s >= a }
func mulU(a, b uint64) (uint64, bool) {
	if a == 0 || b == 0 {
		return 0, true
	}
	r := a * b
	return r, r/b == a
}

// MaxUnits is the largest unit count a channel can pay: ceil(D/u) (A3 §3).
func (ch *Channel) MaxUnits() uint64 { return ch.Deposit/ch.Unit + boolU(ch.Deposit%ch.Unit != 0) }

func boolU(b bool) uint64 {
	if b {
		return 1
	}
	return 0
}

func claimUnits(t *Tx) uint64 {
	if t.Checkpoint != nil {
		return t.Checkpoint.Base + t.Depth
	}
	return t.Depth
}

func (s *State) checkClaim(p *Params, pol *pqc.Policy, t *Tx) error {
	if t.Cid == nil || t.Preimage == nil {
		return errors.New("claim: missing cid/preimage")
	}
	ch, ok := s.Channels[*t.Cid]
	if !ok || ch.Closed {
		return errors.New("claim: no open channel")
	}
	if ch.Payee != t.From {
		return errors.New("claim: only the payee may claim")
	}
	if satAdd(s.Height, p.DeltaSafe) >= ch.Expiry { // checked (A9-H7)
		return errors.New("claim: past claim deadline (expiry - delta_safe)")
	}
	if t.Depth > p.MaxCheckDepth {
		return errors.New("claim: depth exceeds max check depth; use a checkpoint")
	}
	base, anchor, n := uint64(0), ch.Anchor, ch.N
	if cp := t.Checkpoint; cp != nil {
		payer := s.Accounts[ch.Payer]
		if payer == nil || payer.Pub == nil {
			return errors.New("claim: payer key unknown")
		}
		if err := CheckpointValid(cp, p.ChainID, ch, payer.Suite, payer.Pub); err != nil {
			return fmt.Errorf("claim: %w", err)
		}
		base, anchor, n = cp.Base, cp.Anchor, cp.N
	}
	if t.Depth > n {
		return errors.New("claim: depth beyond segment length")
	}
	if end, ok := addU(base, n); !ok || end > ch.MaxUnits() {
		return errors.New("claim: checkpoint segment extends beyond the deposit (c + n_c > ceil(D/u))")
	}
	if HCWalk(ch.Cid, base, t.Depth, *t.Preimage) != anchor {
		return errors.New("claim: preimage does not hash to anchor")
	}
	return nil
}

// ApplyBlock applies all txs plus the coinbase and the base-fee update. It
// mutates s (callers clone first). Returns error if any tx is invalid.
// SettlementSplit applies monotone rounding (Astra A1 T7): issue = floor(alpha*x),
// net burn = ceil((b-alpha)*x), burn = issue + net burn. Every positive claim
// then destroys at least (b-alpha)*x, and splitting or padding never lowers it.
func SettlementSplit(x uint64, p *Params) (burn, issue uint64) {
	issue = mulBps(x, p.IssueBps)
	d := new(big.Int).Mul(new(big.Int).SetUint64(x), new(big.Int).SetUint64(p.BurnBps-p.IssueBps))
	d.Add(d, big.NewInt(9999))
	d.Div(d, big.NewInt(10000))
	burn = issue + d.Uint64()
	if burn > x {
		burn = x
	}
	return
}

// FloorReward is eps*S/N_y on the parent supply, at least one atom while S > 0 (A1 T7).
func FloorReward(parentSupply uint64, p *Params) uint64 {
	f := new(big.Int).Mul(new(big.Int).SetUint64(parentSupply), new(big.Int).SetUint64(p.FloorPPM))
	// The divisor is formed in big.Int: 1e6*BlocksPerYear can exceed 2^64 (A7 S4).
	f.Div(f, new(big.Int).Mul(big.NewInt(1_000_000), new(big.Int).SetUint64(p.BlocksPerYear)))
	if f.Sign() == 0 && parentSupply > 0 {
		return 1
	}
	return f.Uint64()
}

func (s *State) ApplyBlock(p *Params, pol *pqc.Policy, b *Block) error {
	parentSupply := s.Supply() // floor is minted on the parent supply, before this block's burns
	s.AdvanceTo(p, b.Header.Height)
	var tips, size uint64
	for i, t := range b.Txs {
		tip, err := s.ApplyTx(p, pol, t)
		if err != nil {
			return fmt.Errorf("block %d tx %d (%s): %w", b.Header.Height, i, t.Type, err)
		}
		tips += tip
		size += t.Size()
	}
	if size > p.MaxBlockBytes {
		return errors.New("block: too large")
	}
	// Coinbase: floor issuance eps*S_parent/N_y + tips.
	f := FloorReward(parentSupply, p)
	s.Issued += f
	s.IssuedFloor += f
	s.acct(b.Header.Miner).Balance += f + tips
	if p.TargetBlockB > 0 {
		s.BaseFee = nextBaseFee(p, b.Header.Height, s.BaseFee, size)
	}
	return s.Audit()
}

// nextBaseFee is the EIP-1559-style base fee update toward the target block
// size T after a block of the given size at height h. Both rules compute
// delta = floor(bf*(size-T)/(8T)) (floor division) and clamp it to ±lim.
//
// Legacy rule (h < BaseFeeV2Height, or BaseFeeV2Height = 0): lim = floor(bf/8)
// and the result is floored at 1. For bf < 8 the clamp is 0 and the fee never
// moves (the re-review R-M1 black hole).
//
// V2 rule (BaseFeeV2Height > 0 and h >= BaseFeeV2Height): delta is at least +1
// for a block above target, lim = max(1, floor(bf/8)), result floored at 1, so
// the fee always moves toward the target. For bf >= 8 the clamp is the same
// ±12.5% bound.
//
// The two rules agree whenever bf = 1 and size <= T (every block so far on the
// live testnet), so such histories are valid under either.
func nextBaseFee(p *Params, h, baseFee, size uint64) uint64 {
	v2 := p.BaseFeeV2Height > 0 && h >= p.BaseFeeV2Height
	T := p.TargetBlockB
	bf := new(big.Int).SetUint64(baseFee)
	delta := new(big.Int).Sub(new(big.Int).SetUint64(size), new(big.Int).SetUint64(T))
	delta.Mul(delta, bf)
	delta.Div(delta, new(big.Int).Mul(new(big.Int).SetUint64(T), big.NewInt(8))) // Euclidean: floor for a positive divisor
	if v2 && size > T && delta.Sign() <= 0 {
		delta.SetInt64(1)
	}
	lim := new(big.Int).Div(bf, big.NewInt(8)) // spec: at most ±12.5% per block
	if v2 && lim.Sign() == 0 {
		lim.SetInt64(1)
	}
	if delta.Cmp(lim) > 0 {
		delta = lim
	}
	if neg := new(big.Int).Neg(lim); delta.Cmp(neg) < 0 {
		delta = neg
	}
	nb := new(big.Int).Add(bf, delta)
	if nb.Sign() <= 0 {
		nb.SetUint64(1)
	}
	if !nb.IsUint64() {
		nb.SetUint64(^uint64(0))
	}
	return nb.Uint64()
}

// wellFormed rejects txs carrying fields their type does not use, and oversized
// txs (independent review H3: such txs could never be mined yet sat in the mempool).
func wellFormed(p *Params, t *Tx, h uint64) error {
	if t.Size() > p.MaxBlockBytes/2 {
		return errors.New("tx: too large")
	}
	transfer := t.To != nil || t.Amount != 0
	open := t.Payee != nil || t.Deposit != 0 || t.Unit != 0 || t.Anchor != nil || t.ChainN != 0 || t.Expiry != 0
	settle := t.Cid != nil
	claim := t.Checkpoint != nil || t.Depth != 0 || t.Preimage != nil
	if isNameTx(t.Type) {
		if transfer || open || settle || claim {
			return errors.New("tx: fields not used by this tx type")
		}
		return wellFormedName(t, p.NamesV2Active(h))
	}
	if t.NameOp != nil {
		return errors.New("tx: name_op on a non-name tx")
	}
	bad := false
	switch t.Type {
	case TxTransfer:
		bad = open || settle || claim
	case TxChannelOpen:
		bad = transfer || settle || claim
	case TxChannelClaim:
		bad = transfer || open
	case TxChannelRefund:
		bad = transfer || open || claim
	}
	if bad {
		return errors.New("tx: fields not used by this tx type")
	}
	if cp := t.Checkpoint; cp != nil && (len(cp.ChainID) > 64 || len(cp.Sig) > 64<<10) {
		return errors.New("tx: oversized checkpoint")
	}
	return nil
}
