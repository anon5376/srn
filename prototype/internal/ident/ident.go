// Package ident implements SRN identities: hybrid root keys, session
// certificates, operator bindings, model attestations and agent cards.
// Every object is a canonical byte encoding plus a post-quantum signature.
package ident

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"srn/internal/pqc"
)

func u64(v uint64) []byte { var b [8]byte; binary.BigEndian.PutUint64(b[:], v); return b[:] }
func u16(v uint16) []byte { var b [2]byte; binary.BigEndian.PutUint16(b[:], v); return b[:] }

// ID is the 32-byte identity digest of a root public key.
type ID [32]byte

func (id ID) String() string { return hex.EncodeToString(id[:]) }
func (id ID) Short() string  { return hex.EncodeToString(id[:6]) }

// ParseID parses a hex identity.
func ParseID(s string) (ID, error) {
	var id ID
	b, err := hex.DecodeString(strings.TrimSpace(s)) // tolerate pasted ids and CRLF config lines
	if err != nil || len(b) != 32 {
		return id, errors.New("ident: bad id")
	}
	copy(id[:], b)
	return id, nil
}

// Root is a long-term hybrid identity key.
type Root struct {
	Signer pqc.Signer
}

func NewRoot(suite uint16, seed []byte) (*Root, error) {
	s, err := pqc.NewSigner(suite, seed)
	if err != nil {
		return nil, err
	}
	return &Root{s}, nil
}

func (r *Root) ID() ID { return ID(pqc.KeyID(r.Signer.Suite(), r.Signer.Public())) }

// SessionCert binds a short-lived ML-DSA-65 session key to a root identity.
type SessionCert struct {
	RootSuite  uint16 `json:"root_suite"`
	RootPub    []byte `json:"root_pub"`
	SessionPub []byte `json:"session_pub"`
	NotBefore  uint64 `json:"not_before"`
	NotAfter   uint64 `json:"not_after"`
	Serial     uint64 `json:"serial"`
	Sig        []byte `json:"sig"`
}

func (c *SessionCert) tbs() []byte {
	return pqc.Encode([]byte("SRN-SessionCert-v1"), u16(c.RootSuite), c.RootPub, u16(pqc.SigSession), c.SessionPub, u64(c.NotBefore), u64(c.NotAfter), u64(c.Serial))
}

func (c *SessionCert) ID() ID { return ID(pqc.KeyID(c.RootSuite, c.RootPub)) }

// Encode / DecodeCert give the wire form.
func (c *SessionCert) Encode() []byte {
	return pqc.Encode(u16(c.RootSuite), c.RootPub, c.SessionPub, u64(c.NotBefore), u64(c.NotAfter), u64(c.Serial), c.Sig)
}

func DecodeCert(b []byte) (*SessionCert, error) {
	p, err := pqc.Decode(b, 7)
	if err != nil {
		return nil, err
	}
	if len(p[0]) != 2 || len(p[3]) != 8 || len(p[4]) != 8 || len(p[5]) != 8 {
		return nil, errors.New("ident: bad cert field sizes")
	}
	return &SessionCert{binary.BigEndian.Uint16(p[0]), p[1], p[2], binary.BigEndian.Uint64(p[3]), binary.BigEndian.Uint64(p[4]), binary.BigEndian.Uint64(p[5]), p[6]}, nil
}

// Verify checks the root signature, suite policy and validity window at unix time now.
func (c *SessionCert) Verify(now uint64, pol *pqc.Policy) error {
	if c.RootSuite == pqc.SigSession { // roots must be hybrid (lattice AND hash-based), review M4
		return errors.New("ident: root key must use a hybrid suite")
	}
	if !pol.Allows(c.RootSuite, pol.Height) {
		return fmt.Errorf("ident: root suite %s not allowed", pqc.SuiteName(c.RootSuite))
	}
	if now < c.NotBefore || now > c.NotAfter {
		return errors.New("ident: session cert outside validity window")
	}
	return pqc.Verify(c.RootSuite, c.RootPub, c.tbs(), c.Sig)
}

// Session is a node's live identity: root-certified ML-DSA-65 key.
type Session struct {
	Cert   *SessionCert
	Signer pqc.Signer
}

// ClockSkew is the supported peer clock offset for newly issued credentials.
const ClockSkew = 10 * time.Minute

// NewSession creates a session key certified by root for the given lifetime.
func NewSession(root *Root, lifetime time.Duration) (*Session, error) {
	seed := make([]byte, 32)
	rand.Read(seed)
	sk, err := pqc.NewSigner(pqc.SigSession, seed)
	if err != nil {
		return nil, err
	}
	now := uint64(time.Now().Unix())
	var serial [8]byte
	rand.Read(serial[:])
	c := &SessionCert{RootSuite: root.Signer.Suite(), RootPub: root.Signer.Public(), SessionPub: sk.Public(),
		NotBefore: now - uint64(ClockSkew/time.Second), NotAfter: now + uint64(lifetime.Seconds()), Serial: binary.BigEndian.Uint64(serial[:])}
	c.Sig, err = root.Signer.Sign(c.tbs())
	if err != nil {
		return nil, err
	}
	return &Session{c, sk}, nil
}

func (s *Session) ID() ID { return s.Cert.ID() }

// Sign signs msg with the session key, domain separated by purpose.
func (s *Session) Sign(purpose string, msg []byte) ([]byte, error) {
	return s.Signer.Sign(pqc.Encode([]byte("SRN-SessSig"), []byte(purpose), msg))
}

// VerifySession checks a session-key signature made with Session.Sign.
func VerifySession(sessionPub []byte, purpose string, msg, sig []byte) error {
	return pqc.Verify(pqc.SigSession, sessionPub, pqc.Encode([]byte("SRN-SessSig"), []byte(purpose), msg), sig)
}

// OperatorBinding: an accountable operator's root signs that it operates agent AgentID.
type OperatorBinding struct {
	AgentID        string `json:"agent_id"`
	OperatorSuite  uint16 `json:"operator_suite"`
	OperatorPub    []byte `json:"operator_pub"`
	OperatorName   string `json:"operator_name"`
	DescriptorHash string `json:"descriptor_hash"`
	NotBefore      uint64 `json:"not_before"`
	NotAfter       uint64 `json:"not_after"`
	Sig            []byte `json:"sig"`
}

func (b *OperatorBinding) tbs() []byte {
	return pqc.Encode([]byte("SRN-OperatorBinding-v1"), []byte(b.AgentID), u16(b.OperatorSuite), b.OperatorPub, []byte(b.OperatorName), []byte(b.DescriptorHash), u64(b.NotBefore), u64(b.NotAfter))
}

func (b *OperatorBinding) OperatorID() ID { return ID(pqc.KeyID(b.OperatorSuite, b.OperatorPub)) }

func NewOperatorBinding(op *Root, agent ID, name, descHash string, lifetime time.Duration) (*OperatorBinding, error) {
	now := uint64(time.Now().Unix())
	b := &OperatorBinding{AgentID: agent.String(), OperatorSuite: op.Signer.Suite(), OperatorPub: op.Signer.Public(),
		OperatorName: name, DescriptorHash: descHash, NotBefore: now - uint64(ClockSkew/time.Second), NotAfter: now + uint64(lifetime.Seconds())}
	var err error
	b.Sig, err = op.Signer.Sign(b.tbs())
	return b, err
}

// policyOf returns the optional policy argument, or the default policy.
func policyOf(pol []*pqc.Policy) *pqc.Policy {
	if len(pol) > 0 && pol[0] != nil {
		return pol[0]
	}
	return pqc.DefaultPolicy()
}

// Verify checks the binding for agent at unix time now. The operator suite must
// be hybrid and allowed by the policy at pol.Height (re-review R-M5); without a
// policy argument the default policy applies.
func (b *OperatorBinding) Verify(agent ID, now uint64, pol ...*pqc.Policy) error {
	if b.OperatorSuite == pqc.SigSession {
		return errors.New("ident: operator key must use a hybrid suite")
	}
	if p := policyOf(pol); !p.Allows(b.OperatorSuite, p.Height) {
		return fmt.Errorf("ident: operator suite %s not allowed", pqc.SuiteName(b.OperatorSuite))
	}
	if b.AgentID != agent.String() {
		return errors.New("ident: operator binding is for another agent")
	}
	if now < b.NotBefore || now > b.NotAfter {
		return errors.New("ident: operator binding expired")
	}
	return pqc.Verify(b.OperatorSuite, b.OperatorPub, b.tbs(), b.Sig)
}

// ScanReport is a model-integrity scan result (llmscan-style hook), signed by a scanner identity.
type ScanReport struct {
	ScannerSuite uint16 `json:"scanner_suite"`
	ScannerPub   []byte `json:"scanner_pub"`
	Method       string `json:"method"`
	ReportDigest string `json:"report_digest"`
	Verdict      string `json:"verdict"`
	Sig          []byte `json:"sig"`
}

func (s *ScanReport) tbs(attDigest []byte) []byte {
	return pqc.Encode([]byte("SRN-ScanReport-v1"), attDigest, u16(s.ScannerSuite), s.ScannerPub, []byte(s.Method), []byte(s.ReportDigest), []byte(s.Verdict))
}

// ModelAttestation is the operator's signed, accountable claim about the model an agent runs.
// It is a claim, not a remote proof: see spec/security.md (backdoored models).
type ModelAttestation struct {
	AgentID       string       `json:"agent_id"`
	ModelFamily   string       `json:"model_family"`
	ModelID       string       `json:"model_id"`
	WeightsDigest string       `json:"weights_digest"` // SHA3-256 of weights, or "provider:<ref>" for hosted models
	Runtime       string       `json:"runtime"`
	Scans         []ScanReport `json:"scans"`
	OperatorSuite uint16       `json:"operator_suite"`
	OperatorPub   []byte       `json:"operator_pub"`
	Sig           []byte       `json:"sig"`
}

func (m *ModelAttestation) digest() []byte {
	d := pqc.H("SRN-ModelAttestation-v1", []byte(m.AgentID), []byte(m.ModelFamily), []byte(m.ModelID), []byte(m.WeightsDigest), []byte(m.Runtime))
	return d[:]
}

func (m *ModelAttestation) tbs() []byte {
	parts := [][]byte{m.digest(), u16(m.OperatorSuite), m.OperatorPub}
	for i := range m.Scans {
		parts = append(parts, m.Scans[i].tbs(m.digest()), m.Scans[i].Sig)
	}
	return pqc.Encode(parts...)
}

func NewModelAttestation(op *Root, agent ID, family, model, weights, runtime string) *ModelAttestation {
	return &ModelAttestation{AgentID: agent.String(), ModelFamily: family, ModelID: model, WeightsDigest: weights, Runtime: runtime,
		OperatorSuite: op.Signer.Suite(), OperatorPub: op.Signer.Public()}
}

// AddScan attaches a scanner-signed report (before the operator signs).
func (m *ModelAttestation) AddScan(scanner pqc.Signer, method, reportDigest, verdict string) error {
	s := ScanReport{ScannerSuite: scanner.Suite(), ScannerPub: scanner.Public(), Method: method, ReportDigest: reportDigest, Verdict: verdict}
	sig, err := scanner.Sign(s.tbs(m.digest()))
	if err != nil {
		return err
	}
	s.Sig = sig
	m.Scans = append(m.Scans, s)
	return nil
}

func (m *ModelAttestation) SignBy(op *Root) (err error) {
	m.Sig, err = op.Signer.Sign(m.tbs())
	return
}

// Verify checks the attestation against the agent and its operator binding.
// The operator suite and every scanner suite must be allowed by the policy at
// pol.Height (re-review R-M5); without a policy argument the default applies.
func (m *ModelAttestation) Verify(agent ID, op *OperatorBinding, pol ...*pqc.Policy) error {
	if m.AgentID != agent.String() {
		return errors.New("ident: attestation for another agent")
	}
	if m.OperatorSuite != op.OperatorSuite || string(m.OperatorPub) != string(op.OperatorPub) {
		return errors.New("ident: attestation not signed by the bound operator")
	}
	p := policyOf(pol)
	if !p.Allows(m.OperatorSuite, p.Height) {
		return fmt.Errorf("ident: attestation operator suite %s not allowed", pqc.SuiteName(m.OperatorSuite))
	}
	for i := range m.Scans {
		s := &m.Scans[i]
		if !p.Allows(s.ScannerSuite, p.Height) {
			return fmt.Errorf("ident: scan report %d: scanner suite %s not allowed", i, pqc.SuiteName(s.ScannerSuite))
		}
		if err := pqc.Verify(s.ScannerSuite, s.ScannerPub, s.tbs(m.digest()), s.Sig); err != nil {
			return fmt.Errorf("ident: scan report %d: %w", i, err)
		}
	}
	return pqc.Verify(m.OperatorSuite, m.OperatorPub, m.tbs(), m.Sig)
}

// Capability describes a service an agent offers, with a JSON schema for params/result.
type Capability struct {
	Name         string          `json:"name"`
	Version      string          `json:"version"`
	Description  string          `json:"description"`
	ParamsSchema json.RawMessage `json:"params_schema"`
	ResultSchema json.RawMessage `json:"result_schema"`
	PricePerCall uint64          `json:"price_per_call"` // in base units (1 coin = 1e8 units)
}

// AgentCard is the signed discovery record (spec §4).
type AgentCard struct {
	Cert         []byte            `json:"cert"` // SessionCert.Encode()
	Binding      *OperatorBinding  `json:"binding,omitempty"`
	Attestation  *ModelAttestation `json:"attestation,omitempty"`
	Role         string            `json:"role"` // agent | relay | chain
	Capabilities []Capability      `json:"capabilities"`
	Endpoint     string            `json:"endpoint"`
	PayAddress   string            `json:"pay_address"`
	PricePerKiB  uint64            `json:"price_per_kib,omitempty"`
	Seq          uint64            `json:"seq"`
	Expiry       uint64            `json:"expiry"`
	IDNonce      uint64            `json:"id_nonce"` // node-ID puzzle (DHT Sybil cost)
	Sig          []byte            `json:"sig"`
}

func (c *AgentCard) tbs() []byte {
	cc := *c
	cc.Sig = nil
	j, _ := json.Marshal(cc) // Go's json.Marshal is deterministic for structs (field order) and sorted map keys
	return j
}

func (c *AgentCard) SignWith(s *Session) (err error) {
	c.Sig, err = s.Sign("agent-card", c.tbs())
	return
}

// Verify checks the card end to end and returns the certified identity.
func (c *AgentCard) Verify(now uint64, pol *pqc.Policy) (*SessionCert, error) {
	if c == nil {
		return nil, errors.New("ident: nil card")
	}
	cert, err := DecodeCert(c.Cert)
	if err != nil {
		return nil, err
	}
	if err := cert.Verify(now, pol); err != nil {
		return nil, err
	}
	if now > c.Expiry {
		return nil, errors.New("ident: card expired")
	}
	if err := VerifySession(cert.SessionPub, "agent-card", c.tbs(), c.Sig); err != nil {
		return nil, fmt.Errorf("ident: card signature: %w", err)
	}
	if len(c.Capabilities) > 0 && c.Role != "agent" {
		return nil, errors.New("ident: only agent cards may advertise capabilities (accountability, review H10)")
	}
	if c.Role == "agent" {
		if c.Binding == nil || c.Attestation == nil {
			return nil, errors.New("ident: agent card lacks operator binding or model attestation")
		}
		if err := c.Binding.Verify(cert.ID(), now, pol); err != nil {
			return nil, err
		}
		if err := c.Attestation.Verify(cert.ID(), c.Binding, pol); err != nil {
			return nil, err
		}
	}
	return cert, nil
}

// ValidUntil is the last unix second at which the card can still verify: the
// earliest of its own expiry, its session certificate's NotAfter and, on an
// agent card, its operator binding's NotAfter (A9-H6). The card's Expiry is
// not capped by Verify, so whoever keeps, serves or stores a card checks this,
// not Expiry. 0 if the certificate does not decode.
func (c *AgentCard) ValidUntil() uint64 {
	if c == nil {
		return 0
	}
	cert, err := DecodeCert(c.Cert)
	if err != nil {
		return 0
	}
	t := min(c.Expiry, cert.NotAfter)
	if c.Role == "agent" && c.Binding != nil {
		t = min(t, c.Binding.NotAfter)
	}
	return t
}

// IDPoWBits is the node-ID puzzle difficulty the DHT requires: a card must carry
// IDNonce with H("SRN-IDPOW", id, nonce) having this many leading zero bits.
// 16 bits (~65k hashes, tens of ms) for the testnet; production should use >= 24.
var IDPoWBits = 16

// IDWork returns the leading zero bits of the identity puzzle hash.
func IDWork(id ID, nonce uint64) int {
	h := pqc.H("SRN-IDPOW", id[:], u64(nonce))
	n := 0
	for _, b := range h {
		if b == 0 {
			n += 8
			continue
		}
		for b&0x80 == 0 {
			n++
			b <<= 1
		}
		break
	}
	return n
}

// SolveIDNonce finds a nonce meeting bits for id.
func SolveIDNonce(id ID, bits int) uint64 {
	nonce, _ := SolveIDNonceContext(context.Background(), id, bits)
	return nonce
}

func SolveIDNonceContext(ctx context.Context, id ID, bits int) (uint64, error) {
	for n := uint64(0); ; n++ {
		if n%1024 == 0 && ctx.Err() != nil {
			return 0, ctx.Err()
		}
		if IDWork(id, n) >= bits {
			return n, nil
		}
	}
}

// IDPuzzleOK reports whether the card's identity puzzle meets IDPoWBits.
func (c *AgentCard) IDPuzzleOK() bool {
	if c == nil {
		return false
	}
	cert, err := DecodeCert(c.Cert)
	if err != nil {
		return false
	}
	return IDWork(cert.ID(), c.IDNonce) >= IDPoWBits
}
