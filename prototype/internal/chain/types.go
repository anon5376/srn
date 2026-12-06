package chain

import (
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math/big"

	"srn/internal/pqc"
)

// Coin = 1e8 base units.
const Coin = 100_000_000

// Address is SHA3-256("SRN-ID", suite, pub): the suite is bound into the address.
type Address [32]byte

func (a Address) String() string { return hex.EncodeToString(a[:]) }
func (a Address) MarshalJSON() ([]byte, error) {
	return json.Marshal(hex.EncodeToString(a[:]))
}
func (a *Address) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return err
	}
	x, err := hex.DecodeString(s)
	if err != nil || len(x) != 32 {
		return errors.New("bad address")
	}
	copy(a[:], x)
	return nil
}

type Hash = Address // same 32-byte hex JSON form

func AddressOf(suite uint16, pub []byte) Address { return Address(pqc.KeyID(suite, pub)) }

func u64(v uint64) []byte { var b [8]byte; binary.BigEndian.PutUint64(b[:], v); return b[:] }
func u16(v uint16) []byte { var b [2]byte; binary.BigEndian.PutUint16(b[:], v); return b[:] }

// Tx types.
const (
	TxTransfer      = "transfer"
	TxChannelOpen   = "channel_open"
	TxChannelClaim  = "channel_claim"
	TxChannelRefund = "channel_refund"
)

// Checkpoint is a payer-signed commitment to a new hash-chain segment
// starting after Base units (spec §7). Signed with the payer's account key.
type Checkpoint struct {
	ChainID string `json:"chain_id"` // binds the network (A3 §3: no cross-chain replay)
	Open    Hash   `json:"open"`     // OpenCommit of the funded channel terms
	Cid     Hash   `json:"cid"`
	Base    uint64 `json:"base"`
	Anchor  Hash   `json:"anchor"`
	N       uint64 `json:"n"`
	Sig     []byte `json:"sig"`
}

func (c *Checkpoint) SigningBytes() []byte {
	return pqc.Encode([]byte("SRN-Checkpoint-v2"), []byte(c.ChainID), c.Open[:], c.Cid[:], u64(c.Base), c.Anchor[:], u64(c.N))
}

// OpenCommit commits to a channel's complete funding terms (A3 §3, open commitment o).
func OpenCommit(chainID string, cid Hash, payer, payee Address, deposit, unit uint64, anchor Hash, n, expiry uint64) Hash {
	return Hash(pqc.H("SRN-Open", []byte(chainID), cid[:], payer[:], payee[:], u64(deposit), u64(unit), anchor[:], u64(n), u64(expiry)))
}

// Commit returns the open commitment of an on-chain channel record.
func (ch *Channel) Commit(chainID string) Hash {
	return OpenCommit(chainID, ch.Cid, ch.Payer, ch.Payee, ch.Deposit, ch.Unit, ch.Anchor, ch.N, ch.Expiry)
}

// CheckpointValid checks binding (chain, open terms, cid) and the payer's signature.
func CheckpointValid(cp *Checkpoint, chainID string, ch *Channel, payerSuite uint16, payerPub []byte) error {
	if cp.ChainID != chainID || cp.Cid != ch.Cid || cp.Open != ch.Commit(chainID) {
		return errors.New("checkpoint: bound to another chain or channel terms")
	}
	return pqc.Verify(payerSuite, payerPub, cp.SigningBytes(), cp.Sig)
}

type Tx struct {
	ChainID string  `json:"chain_id"`
	Type    string  `json:"type"`
	From    Address `json:"from"`
	Nonce   uint64  `json:"nonce"`
	MaxFee  uint64  `json:"max_fee"` // upper bound on base_fee*size + tip
	Tip     uint64  `json:"tip"`
	Suite   uint16  `json:"suite"`
	Pub     []byte  `json:"pub,omitempty"` // present on the account's first outgoing tx

	// transfer
	To     *Address `json:"to,omitempty"`
	Amount uint64   `json:"amount,omitempty"`
	// channel_open
	Payee   *Address `json:"payee,omitempty"`
	Deposit uint64   `json:"deposit,omitempty"`
	Unit    uint64   `json:"unit,omitempty"`
	Anchor  *Hash    `json:"anchor,omitempty"`
	ChainN  uint64   `json:"chain_n,omitempty"`
	Expiry  uint64   `json:"expiry,omitempty"`
	// channel_claim / refund
	Cid        *Hash       `json:"cid,omitempty"`
	Checkpoint *Checkpoint `json:"checkpoint,omitempty"`
	Depth      uint64      `json:"depth,omitempty"` // j: preimage depth inside the segment
	Preimage   *Hash       `json:"preimage,omitempty"`
	// name_* (names.go)
	NameOp *NameOp `json:"name_op,omitempty"`

	Sig []byte `json:"sig"`
}

func optAddr(a *Address) []byte {
	if a == nil {
		return nil
	}
	return a[:]
}

func optCP(c *Checkpoint) []byte {
	if c == nil {
		return nil
	}
	return pqc.Encode(c.SigningBytes(), c.Sig)
}

// SigningBytes is the canonical encoding covered by the account signature.
// chain_id + nonce give replay protection across chains and within a chain.
// Name fields are appended only when present, so every pre-names tx keeps
// its exact bytes, txid and tx root (old chains stay valid).
func (t *Tx) SigningBytes() []byte {
	parts := [][]byte{[]byte("SRN-Tx-v1"), []byte(t.ChainID), []byte(t.Type), t.From[:], u64(t.Nonce), u64(t.MaxFee), u64(t.Tip), u16(t.Suite), t.Pub,
		optAddr(t.To), u64(t.Amount), optAddr(t.Payee), u64(t.Deposit), u64(t.Unit), optAddr(t.Anchor), u64(t.ChainN), u64(t.Expiry),
		optAddr(t.Cid), optCP(t.Checkpoint), u64(t.Depth), optAddr(t.Preimage)}
	if t.NameOp != nil {
		parts = append(parts, t.NameOp.signingParts()...)
	}
	return pqc.Encode(parts...)
}

func (t *Tx) ID() Hash { return Hash(pqc.H("SRN-TxID", t.SigningBytes())) }

// Size is the fee-relevant size: body plus witness (signature).
func (t *Tx) Size() uint64 { return uint64(len(t.SigningBytes()) + len(t.Sig)) }

func (t *Tx) SignWith(s pqc.Signer) error {
	sig, err := s.Sign(t.SigningBytes())
	t.Sig = sig
	return err
}

// ChannelID is derived from payer and the open tx nonce (unique per account nonce).
func ChannelID(payer Address, nonce uint64) Hash {
	return Hash(pqc.H("SRN-Cid", payer[:], u64(nonce)))
}

// HCStep computes w_{i-1} = H("SRN-HC", cid, base, i, w_i): tweaked so every
// position in every channel is a distinct hash target (no multi-target speedup).
func HCStep(cid Hash, base, i uint64, w Hash) Hash {
	return Hash(pqc.H("SRN-HC", cid[:], u64(base), u64(i), w[:]))
}

// HCWalk hashes w_j (at depth j) back to the anchor w_0 of segment base.
func HCWalk(cid Hash, base, j uint64, w Hash) Hash {
	for i := j; i >= 1; i-- {
		w = HCStep(cid, base, i, w)
	}
	return w
}

// HashChain is the payer's secret chain for one segment: W[i] = w_i.
type HashChain struct {
	Cid  Hash
	Base uint64
	W    []Hash
}

func NewHashChain(cid Hash, base, n uint64, seed []byte) *HashChain {
	w := make([]Hash, n+1)
	w[n] = Hash(pqc.H("SRN-HC-seed", seed, cid[:], u64(base)))
	for i := n; i >= 1; i-- {
		w[i-1] = HCStep(cid, base, i, w[i])
	}
	return &HashChain{cid, base, w}
}

func (h *HashChain) Anchor() Hash { return h.W[0] }
func (h *HashChain) N() uint64    { return uint64(len(h.W) - 1) }

// Header and blocks.
type Header struct {
	ChainID   string   `json:"chain_id"`
	Height    uint64   `json:"height"`
	Prev      Hash     `json:"prev"`
	TxRoot    Hash     `json:"tx_root"`
	StateRoot Hash     `json:"state_root"`
	Time      int64    `json:"time"` // unix milliseconds
	Target    string   `json:"target"`
	Miner     Address  `json:"miner"`
	Nonce     uint64   `json:"nonce"`
	Cycle     []uint32 `json:"cycle"`
}

// PoWHeaderHash covers everything except the PoW solution.
func (h *Header) PoWHeaderHash() [32]byte {
	return pqc.H("SRN-Hdr", []byte(h.ChainID), u64(h.Height), h.Prev[:], h.TxRoot[:], h.StateRoot[:], u64(uint64(h.Time)), []byte(h.Target), h.Miner[:])
}

func (h *Header) Hash() Hash {
	ph := h.PoWHeaderHash()
	eb := make([]byte, 0, 4*len(h.Cycle))
	for _, e := range h.Cycle {
		eb = binary.BigEndian.AppendUint32(eb, e)
	}
	return Hash(pqc.H("SRN-BlockID", ph[:], u64(h.Nonce), eb))
}

func (h *Header) TargetInt() *big.Int {
	t, ok := new(big.Int).SetString(h.Target, 16)
	if !ok {
		return big.NewInt(0)
	}
	return t
}

type Block struct {
	Header Header `json:"header"`
	Txs    []*Tx  `json:"txs"`
}

func TxRoot(txs []*Tx) Hash {
	parts := [][]byte{}
	for _, t := range txs {
		id := t.ID()
		w := pqc.H("SRN-Witness", t.Sig)
		parts = append(parts, id[:], w[:])
	}
	return Hash(pqc.H("SRN-TxRoot", parts...))
}

// HCWalkRange hashes w_from back to w_to (from > to) within segment base.
func HCWalkRange(cid Hash, base, from, to uint64, w Hash) Hash {
	for i := from; i > to; i-- {
		w = HCStep(cid, base, i, w)
	}
	return w
}
