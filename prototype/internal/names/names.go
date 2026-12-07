// Package names implements SRN Names v0.1 (prototype/NAMES-CONTRACT.md): the
// name syntax, the signed name record stored in the DHT, and the resolver
// that turns a name into a verified server identity.
//
// Trust chain: a top-level name's owner and current record key live on chain
// (chain.NameState). A record for the name, or for any subname under it, is
// valid only if it is signed by exactly that key and carries the key epoch the
// chain reports, so a transfer, a key change or a re-registration after expiry
// invalidates every earlier record at once. Records are stored in the DHT under
// NameKey(name, key id), so only the holder of the key can write that slot.
package names

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strings"
	"time"

	"srn/internal/ident"
	"srn/internal/pqc"
)

// Syntax limits (contract "Names").
const (
	MaxLabels   = 4
	MaxNameLen  = 200
	MaxLabelLen = 63
	// ReservedTop is never a valid top-level label: "<name>.srn" is the
	// display / proxy-form spelling of <name>, so a real name "x.srn" would be
	// ambiguous with the name "x".
	ReservedTop = "srn"
	// SelfTier is the browser-internal tier: a browser answers srn://*.self
	// (settings.self, about.self, wallet.self, keys.self, log.self) itself.
	// No chain registers "self" or "<label>.self", no DHT node stores or
	// serves a record for one, and no resolver or bridge looks one up.
	SelfTier = "self"
)

var ErrSyntax = errors.New("names: invalid name")

// ErrSelfReserved is the error for any name in the reserved .self tier. It
// wraps ErrSyntax, so every syntax check (chain, DHT, resolver) refuses it.
var ErrSelfReserved = fmt.Errorf("%w: .self names are browser-internal (settings.self, about.self, wallet.self, keys.self, log.self); they are never registered, stored or resolved over the network", ErrSyntax)

// IsSelf reports whether host is "self" or ends in ".self" (any case), the
// reserved browser-internal tier.
func IsSelf(host string) bool {
	host = strings.ToLower(host)
	return host == SelfTier || strings.HasSuffix(host, "."+SelfTier)
}

// LooksLikeID reports whether s has the shape of a raw server id label: 52
// characters of the base32 alphabet (a-z, 2-7) and no dot.
func LooksLikeID(s string) bool {
	if len(s) != 52 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if c := s[i]; !(c >= 'a' && c <= 'z' || c >= '2' && c <= '7') {
			return false
		}
	}
	return true
}

// Valid checks the contract syntax: lowercase labels [a-z0-9-]{1,63} without
// a leading or trailing '-', at most 4 labels, at most 200 characters, not a
// raw-id look-alike, top-level label not "srn" and not "self" (ErrSelfReserved).
func Valid(name string) error {
	if name == "" || len(name) > MaxNameLen {
		return fmt.Errorf("%w: length", ErrSyntax)
	}
	labels := strings.Split(name, ".")
	if len(labels) > MaxLabels {
		return fmt.Errorf("%w: more than %d labels", ErrSyntax, MaxLabels)
	}
	for _, l := range labels {
		if strings.HasPrefix(l, "xn--") { // punycode would display as look-alike Unicode
			return fmt.Errorf("%w: label %q is punycode", ErrSyntax, l)
		}
		if l == "" || len(l) > MaxLabelLen || l[0] == '-' || l[len(l)-1] == '-' {
			return fmt.Errorf("%w: label %q", ErrSyntax, l)
		}
		for i := 0; i < len(l); i++ {
			if c := l[i]; !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
				return fmt.Errorf("%w: label %q", ErrSyntax, l)
			}
		}
	}
	if LooksLikeID(name) {
		return fmt.Errorf("%w: looks like a raw server id", ErrSyntax)
	}
	if numericLabel(labels[len(labels)-1]) {
		// URL parsers treat such hosts as IPv4 and rewrite them (srn://0/ -> 0.0.0.0).
		return fmt.Errorf("%w: last label %q is numeric", ErrSyntax, labels[len(labels)-1])
	}
	if labels[len(labels)-1] == ReservedTop {
		return fmt.Errorf("%w: top-level label %q is reserved", ErrSyntax, ReservedTop)
	}
	if labels[len(labels)-1] == SelfTier {
		return ErrSelfReserved
	}
	return nil
}

// numericLabel reports a label the WHATWG URL host parser reads as an IPv4
// number: all decimal digits, or "0x" followed by hex digits (possibly none).
func numericLabel(l string) bool {
	digits := l
	isHex := len(l) >= 2 && l[0] == '0' && l[1] == 'x'
	if isHex {
		digits = l[2:]
	}
	for i := 0; i < len(digits); i++ {
		c := digits[i]
		if !(c >= '0' && c <= '9' || isHex && c >= 'a' && c <= 'f') {
			return false
		}
	}
	return isHex || digits != ""
}

// ValidTop checks that name is a valid top-level (one-label) name, the only
// kind registered before the first-tier activation height.
func ValidTop(name string) error {
	if err := Valid(name); err != nil {
		return err
	}
	if strings.Contains(name, ".") {
		return fmt.Errorf("%w: only one-label names are registered on chain", ErrSyntax)
	}
	return nil
}

// TopLevel returns the registrable name for a legacy or tiered host.
func TopLevel(name string) string { return Registrable(name) }

// Record limits.
const (
	MaxAgentRecordBytes = (256 << 10) + MaxRecordBytes // a full dht.MaxCardBytes card plus its enclosing record
	MaxRecordBytes      = 64 << 10                     // serialized JSON, signature included
	MaxRecordLifetime   = 30 * 24 * 60 * 60            // seconds a record may claim to stay valid
	MaxClockSkew        = 5 * 60                       // seconds
	MaxEndpoints        = 4
	MaxEndpointLen      = 255
	MaxListItems        = 16 // capabilities, schemas
	MaxItemLen          = 128
	MaxMailboxLen       = 255
	MaxKeyBytes         = 4096 // public key (hybrid ML-DSA-87 + SLH-DSA-256s is 2,664 bytes)
	MaxChainIDLen       = 64
)

// Record is a signed name record (contract "Records"). For a top-level name it
// is signed by the name's current on-chain record key; for a subname
// (notes.alice) by the top-level name's key: that signature is the delegation.
type Record struct {
	ChainID      string   `json:"chain_id"`  // binds the record to one chain
	Name         string   `json:"name"`      // full name, e.g. "notes.alice"
	ServerID     string   `json:"server_id"` // server root identity, 64 hex chars (required)
	Endpoints    []string `json:"endpoints,omitempty"`
	Mailbox      string   `json:"mailbox,omitempty"`
	Capabilities []string `json:"capabilities,omitempty"`
	Schemas      []string `json:"schemas,omitempty"`
	NextKeySuite uint16   `json:"next_key_suite,omitempty"` // announced next record key (informational)
	NextKeyPub   []byte   `json:"next_key_pub,omitempty"`
	Epoch        uint64   `json:"epoch"`  // on-chain key epoch of the top-level name
	Seq          uint64   `json:"seq"`    // monotone per (name, key)
	Expiry       uint64   `json:"expiry"` // unix seconds
	KeySuite     uint16   `json:"key_suite"`
	KeyPub       []byte   `json:"key_pub"`
	// v0.2 (records.go): a record with a delegation is a v0.2 record, signed
	// by a short-lived record key that the owner key K_cur certified.
	IssuedAt   uint64           `json:"issued_at,omitempty"` // unix seconds; expiry - issued_at <= 3,600
	Delegation *Delegation      `json:"delegation,omitempty"`
	AgentCard  *ident.AgentCard `json:"agent_card,omitempty"`
	Box        *BoxPointer      `json:"box,omitempty"`
	Price      *Price           `json:"price,omitempty"`
	Sig        []byte           `json:"sig"`
}

func u64(v uint64) []byte { var b [8]byte; binary.BigEndian.PutUint64(b[:], v); return b[:] }
func u16(v uint16) []byte { var b [2]byte; binary.BigEndian.PutUint16(b[:], v); return b[:] }

func list(xs []string) []byte {
	parts := make([][]byte, len(xs))
	for i, x := range xs {
		parts[i] = []byte(x)
	}
	return pqc.Encode(parts...)
}

// SigningBytes is the canonical encoding covered by the signature.
func (r *Record) SigningBytes() []byte {
	if r.Delegation != nil {
		return r.signingBytesV2()
	}
	return pqc.Encode([]byte("SRN-NameRecord-v1"), []byte(r.ChainID), []byte(r.Name), []byte(r.ServerID),
		list(r.Endpoints), []byte(r.Mailbox), list(r.Capabilities), list(r.Schemas),
		u16(r.NextKeySuite), r.NextKeyPub, u64(r.Epoch), u64(r.Seq), u64(r.Expiry), u16(r.KeySuite), r.KeyPub)
}

// Sign sets the signer key fields and signs the record.
func (r *Record) Sign(s pqc.Signer) error {
	r.KeySuite, r.KeyPub = s.Suite(), s.Public()
	sig, err := s.Sign(r.SigningBytes())
	r.Sig = sig
	return err
}

// KeyID is the digest of the signing key.
func (r *Record) KeyID() [32]byte { return pqc.KeyID(r.KeySuite, r.KeyPub) }

// SlotKeyID is the key id of a record's DHT slot: the record key for a v0.1
// record, the owner key (K_cur) that certified the record key for v0.2.
func (r *Record) SlotKeyID() [32]byte {
	if d := r.Delegation; d != nil {
		return pqc.KeyID(d.OwnerSuite, d.OwnerPub)
	}
	return r.KeyID()
}

// NameKey is the DHT key of name's records signed by the key with id keyID.
// Its hash domain differs from the AgentCard keys ("SRN-DHT"), so it can
// never collide with a cap:, role: or node: key.
func NameKey(name string, keyID [32]byte) [32]byte {
	return pqc.H("SRN-DHT-Name", []byte(name), keyID[:])
}

// Server returns the parsed server id.
func (r *Record) Server() (ident.ID, error) { return ident.ParseID(r.ServerID) }

func visible(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] <= 0x20 || s[i] >= 0x7f {
			return false
		}
	}
	return true
}

// CheckKey validates a record key: a hybrid suite allowed by pol, a non-empty
// public key of bounded size with the hybrid two-part encoding.
func CheckKey(pol *pqc.Policy, suite uint16, pub []byte) error {
	if suite == pqc.SigSession || !pol.Allows(suite, pol.Height) {
		return fmt.Errorf("names: key suite %s not allowed (hybrid suites only)", pqc.SuiteName(suite))
	}
	if len(pub) == 0 || len(pub) > MaxKeyBytes {
		return errors.New("names: bad key size")
	}
	if _, err := pqc.Decode(pub, 2); err != nil {
		return fmt.Errorf("names: bad key encoding: %w", err)
	}
	return nil
}

// CheckFormat runs every cheap check: size, syntax, field caps, key policy,
// expiry window at unix time now. It does not verify the signature.
func (r *Record) CheckFormat(now uint64, pol *pqc.Policy) error {
	if r == nil {
		return errors.New("names: nil record")
	}
	tier := Tier(r.Name)
	limit := MaxRecordBytes
	if tier == "agent" {
		limit = MaxAgentRecordBytes
	}
	if b, err := json.Marshal(r); err != nil || len(b) > limit {
		return errors.New("names: record too large")
	}
	if err := Valid(r.Name); err != nil {
		return err
	}
	if r.ChainID == "" || len(r.ChainID) > MaxChainIDLen || !visible(r.ChainID) {
		return errors.New("names: bad chain id")
	}
	if _, err := r.Server(); err != nil {
		return errors.New("names: bad server id")
	}
	if len(r.Endpoints) > MaxEndpoints {
		return errors.New("names: too many endpoints")
	}
	for _, e := range r.Endpoints {
		if len(e) > MaxEndpointLen || !visible(e) {
			return errors.New("names: bad endpoint")
		}
		if h, p, err := net.SplitHostPort(e); err != nil || h == "" || p == "" {
			return errors.New("names: endpoint must be host:port")
		}
	}
	if len(r.Mailbox) > MaxMailboxLen || !visible(r.Mailbox) {
		return errors.New("names: bad mailbox")
	}
	for _, xs := range [][]string{r.Capabilities, r.Schemas} {
		if len(xs) > MaxListItems {
			return errors.New("names: too many capabilities or schemas")
		}
		for _, x := range xs {
			if x == "" || len(x) > MaxItemLen || !visible(x) {
				return errors.New("names: bad capability or schema id")
			}
		}
	}
	if len(r.NextKeyPub) > 0 || r.NextKeySuite != 0 {
		if err := CheckKey(pol, r.NextKeySuite, r.NextKeyPub); err != nil {
			return fmt.Errorf("names: next key: %w", err)
		}
	}
	if err := r.checkTier(tier); err != nil {
		return err
	}
	if r.Delegation != nil {
		return r.checkFormatV2(now, pol)
	}
	if r.IssuedAt != 0 {
		return errors.New("names: issued_at on a v0.1 record")
	}
	if err := CheckKey(pol, r.KeySuite, r.KeyPub); err != nil {
		return err
	}
	if r.Expiry <= now {
		return errors.New("names: record expired")
	}
	if r.Expiry > now+MaxRecordLifetime+MaxClockSkew {
		return errors.New("names: record expiry too far in the future")
	}
	return nil
}

// VerifySig checks the signature under the record's own key (and, for a
// v0.2 record, the owner's delegation of that key).
func (r *Record) VerifySig() error {
	if d := r.Delegation; d != nil {
		if err := d.VerifySig(); err != nil {
			return err
		}
	}
	if err := pqc.Verify(r.KeySuite, r.KeyPub, r.SigningBytes(), r.Sig); err != nil {
		return fmt.Errorf("names: record signature: %w", err)
	}
	return nil
}

// Verify authenticates a format-checked record, then its embedded identity.
func (r *Record) Verify(now uint64, pol *pqc.Policy) error {
	if err := r.VerifySig(); err != nil {
		return err
	}
	if Tier(r.Name) == "agent" {
		if !pol.Allows(pqc.SigSession, pol.Height) {
			return errors.New("names: agent card session signature suite not allowed")
		}
		cert, err := r.AgentCard.Verify(now, pol)
		if err != nil {
			return fmt.Errorf("names: agent card: %w", err)
		}
		server, err := r.Server()
		if err != nil || cert.ID() != server {
			return errors.New("names: agent card belongs to another server")
		}
	}
	return nil
}

// Check is CheckFormat plus Verify: the record is well formed and signed by
// the key it names. Whether that key owns the name is CheckOwner's job.
func (r *Record) Check(now uint64, pol *pqc.Policy) error {
	if err := r.CheckFormat(now, pol); err != nil {
		return err
	}
	return r.Verify(now, pol)
}

// ChainEntry is what the chain says about a top-level name.
type ChainEntry struct {
	Owner    [32]byte // payment address, distinct from the record signing key
	ChainID  string
	Active   bool   // registered and not expired (grace and released names do not resolve)
	KeySuite uint16 // v0.1: the record key; v0.2: the owner key K_cur (delegation root)
	KeyPub   []byte
	Epoch    uint64
	// v0.2
	V2      bool
	MinSeq  uint64 // records need seq >= MinSeq
	Pending bool   // a K_cur-signed transfer or recovery is waiting for its delay
	Height  uint64 // tip height of the view
	Mode    string // "spv" (verified header chain) or "pinned-node" (trust assumption)
	// Deadline (SPV) is when the observation behind this view expires; the
	// resolver reads the chain again if its DHT lookup ends after it. Zero:
	// no deadline, always read again.
	Deadline time.Time
}

// CheckOwner checks that r is bound to the chain's current state of its
// top-level name: same chain, signed by the current record key, same epoch.
func (r *Record) CheckOwner(e *ChainEntry) error {
	if e == nil || !e.Active {
		return errors.New("names: name not active on chain")
	}
	if e.V2 != (r.Delegation != nil) {
		return errors.New("names: record version does not match the chain's names version")
	}
	if e.V2 {
		return r.checkOwnerV2(e)
	}
	if r.ChainID != e.ChainID {
		return errors.New("names: record is for another chain")
	}
	if r.KeySuite != e.KeySuite || string(r.KeyPub) != string(e.KeyPub) || len(e.KeyPub) == 0 {
		return errors.New("names: record not signed by the name's on-chain key")
	}
	if r.Epoch != e.Epoch {
		return errors.New("names: record from an earlier key epoch")
	}
	return nil
}
