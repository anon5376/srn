// Package pqc holds SRN's cryptographic suite registry: post-quantum
// signatures (ML-DSA, SLH-DSA, AND-hybrids), ML-KEM, SHA-3 hashing and a
// SHAKE256-based KDF. No RSA or elliptic-curve code is imported anywhere.
package pqc

import (
	"crypto/mldsa"
	"crypto/sha3"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"sync"

	"github.com/cloudflare/circl/sign/slhdsa"
)

// Suite identifiers (2 bytes, carried by every key, signature and address).
const (
	SigSession uint16 = 0x0101 // ML-DSA-65
	SigHyb1    uint16 = 0x0201 // ML-DSA-65 AND SLH-DSA-SHAKE-128s
	SigHybRoot uint16 = 0x0202 // ML-DSA-87 AND SLH-DSA-SHAKE-256s
	SigHybFast uint16 = 0x0203 // ML-DSA-65 AND SLH-DSA-SHAKE-128f (test/demo speed profile)
	KEM1       uint16 = 0x0301 // ML-KEM-1024
	AEAD1      uint16 = 0x0401 // AES-256-GCM
	Hash1      uint16 = 0x0501 // SHA3-256 / SHAKE256
)

// Policy is the per-suite acceptance state (crypto agility, spec §1).
type Policy struct {
	Accepted map[uint16]bool
	// ForbiddenFrom maps a suite to the first height at which it is rejected.
	ForbiddenFrom map[uint16]uint64
	// Height is the node's current chain height, used for off-chain objects
	// (certificates, cards) so suite retirement applies to them too (review M4).
	Height uint64
}

// DefaultPolicy accepts every registered signature suite.
func DefaultPolicy() *Policy {
	return &Policy{
		Accepted:      map[uint16]bool{SigSession: true, SigHyb1: true, SigHybRoot: true, SigHybFast: true},
		ForbiddenFrom: map[uint16]uint64{},
	}
}

// Allows reports whether suite s is valid at chain height h.
func (p *Policy) Allows(s uint16, h uint64) bool {
	if !p.Accepted[s] {
		return false
	}
	if f, ok := p.ForbiddenFrom[s]; ok && h >= f {
		return false
	}
	return true
}

func SuiteName(s uint16) string {
	switch s {
	case SigSession:
		return "SIG-SESSION(ML-DSA-65)"
	case SigHyb1:
		return "SIG-HYB-1(ML-DSA-65+SLH-DSA-SHAKE-128s)"
	case SigHybRoot:
		return "SIG-HYB-ROOT(ML-DSA-87+SLH-DSA-SHAKE-256s)"
	case SigHybFast:
		return "SIG-HYB-FAST(ML-DSA-65+SLH-DSA-SHAKE-128f)"
	}
	return fmt.Sprintf("suite-0x%04x", s)
}

// ---------- hashing and KDF ----------

// lp appends a length-prefixed field (4-byte big-endian length).
func lp(dst []byte, b []byte) []byte {
	var l [4]byte
	binary.BigEndian.PutUint32(l[:], uint32(len(b)))
	return append(append(dst, l[:]...), b...)
}

// Encode is the canonical injective encoding of a list of byte strings.
func Encode(parts ...[]byte) []byte {
	var out []byte
	for _, p := range parts {
		out = lp(out, p)
	}
	return out
}

// H is domain-separated SHA3-256 over an injective encoding of parts.
func H(domain string, parts ...[]byte) [32]byte {
	h := sha3.New256()
	h.Write(Encode(append([][]byte{[]byte(domain)}, parts...)...))
	var out [32]byte
	h.Sum(out[:0])
	return out
}

// KDF derives n bytes with SHAKE256 over (domain, key, info...), injectively encoded.
func KDF(domain string, key []byte, n int, info ...[]byte) []byte {
	x := sha3.NewSHAKE256()
	x.Write(Encode(append([][]byte{[]byte("SRN-KDF"), []byte(domain), key}, info...)...))
	out := make([]byte, n)
	x.Read(out)
	return out
}

// DetReader is a deterministic byte stream (SHAKE256) used to derive keys from seeds.
func DetReader(seed []byte, label string) io.Reader {
	x := sha3.NewSHAKE256()
	x.Write(Encode([]byte("SRN-DETRNG"), []byte(label), seed))
	return x
}

// ---------- signatures ----------

// Signer is a private signing key of some suite.
type Signer interface {
	Suite() uint16
	Public() []byte // encoded public key (suite-specific, without suite prefix)
	Sign(msg []byte) ([]byte, error)
}

func mldsaParams(s uint16) mldsa.Parameters {
	if s == SigHybRoot {
		return mldsa.MLDSA87()
	}
	return mldsa.MLDSA65()
}

func slhID(s uint16) slhdsa.ID {
	switch s {
	case SigHybRoot:
		return slhdsa.SHAKE_256s
	case SigHybFast:
		return slhdsa.SHAKE_128f
	}
	return slhdsa.SHAKE_128s
}

// SignatureSize returns the exact encoded witness size for a registered signer.
func SignatureSize(s uint16) uint64 {
	n := mldsaParams(s).SignatureSize()
	if s != SigSession {
		n += 8 + slhID(s).Scheme().SignatureSize() // two length-prefixed components
	}
	return uint64(n)
}

func ctx(s uint16) string { return fmt.Sprintf("SRN/%04x", s) }

// hybMsg is the domain-separated message both halves of a hybrid sign.
func hybMsg(s uint16, m []byte) []byte {
	var sb [2]byte
	binary.BigEndian.PutUint16(sb[:], s)
	return Encode([]byte("SRN-HYB"), sb[:], m)
}

type mldsaSigner struct {
	suite uint16
	sk    *mldsa.PrivateKey
}

func (k *mldsaSigner) Suite() uint16  { return k.suite }
func (k *mldsaSigner) Public() []byte { return k.sk.PublicKey().Bytes() }
func (k *mldsaSigner) Sign(m []byte) ([]byte, error) {
	return k.sk.Sign(nil, m, &mldsa.Options{Context: ctx(k.suite)})
}

type hybSigner struct {
	suite uint16
	a     *mldsa.PrivateKey
	b     slhdsa.PrivateKey
	bpub  []byte
}

func (k *hybSigner) Suite() uint16 { return k.suite }
func (k *hybSigner) Public() []byte {
	return Encode(k.a.PublicKey().Bytes(), k.bpub)
}
func (k *hybSigner) Sign(m []byte) ([]byte, error) {
	mm := hybMsg(k.suite, m)
	s1, err := k.a.Sign(nil, mm, &mldsa.Options{Context: ctx(k.suite)})
	if err != nil {
		return nil, err
	}
	s2, err := slhdsa.SignDeterministic(&k.b, slhdsa.NewMessage(mm), []byte(ctx(k.suite)))
	if err != nil {
		return nil, err
	}
	return Encode(s1, s2), nil
}

// NewSigner deterministically derives a key of the given suite from a 32-byte seed.
func NewSigner(suite uint16, seed []byte) (Signer, error) {
	if len(seed) != 32 {
		return nil, errors.New("pqc: seed must be 32 bytes")
	}
	switch suite {
	case SigSession:
		sk, err := mldsa.NewPrivateKey(mldsa.MLDSA65(), KDF("mldsa-seed", seed, 32))
		if err != nil {
			return nil, err
		}
		return &mldsaSigner{suite, sk}, nil
	case SigHyb1, SigHybRoot, SigHybFast:
		sk, err := mldsa.NewPrivateKey(mldsaParams(suite), KDF("mldsa-seed", seed, 32))
		if err != nil {
			return nil, err
		}
		pub, priv, err := slhdsa.GenerateKey(DetReader(seed, "slh"), slhID(suite))
		if err != nil {
			return nil, err
		}
		pb, _ := pub.MarshalBinary()
		return &hybSigner{suite, sk, priv, pb}, nil
	}
	return nil, fmt.Errorf("pqc: unknown signature suite 0x%04x", suite)
}

var (
	vcMu    sync.Mutex
	vcCache = map[[32]byte]struct{}{}
)

// Verify checks sig on msg under pub for the given suite. Successful checks are
// cached by H(suite, pub, msg, sig), so re-validating pending transactions does
// not repeat millisecond-scale hybrid verifications (quadratic mempool DoS).
func Verify(suite uint16, pub, msg, sig []byte) error {
	var sb [2]byte
	binary.BigEndian.PutUint16(sb[:], suite)
	k := H("SRN-VerifyCache", sb[:], pub, msg, sig)
	vcMu.Lock()
	_, hit := vcCache[k]
	vcMu.Unlock()
	if hit {
		return nil
	}
	err := verify(suite, pub, msg, sig)
	if err == nil {
		vcMu.Lock()
		if len(vcCache) > 1<<16 {
			vcCache = map[[32]byte]struct{}{}
		}
		vcCache[k] = struct{}{}
		vcMu.Unlock()
	}
	return err
}

func verify(suite uint16, pub, msg, sig []byte) error {
	switch suite {
	case SigSession:
		pk, err := mldsa.NewPublicKey(mldsa.MLDSA65(), pub)
		if err != nil {
			return err
		}
		return mldsa.Verify(pk, msg, sig, &mldsa.Options{Context: ctx(suite)})
	case SigHyb1, SigHybRoot, SigHybFast:
		parts, err := Decode(pub, 2)
		if err != nil {
			return fmt.Errorf("pqc: bad hybrid pubkey: %w", err)
		}
		sigs, err := Decode(sig, 2)
		if err != nil {
			return fmt.Errorf("pqc: bad hybrid signature: %w", err)
		}
		mm := hybMsg(suite, msg)
		pk, err := mldsa.NewPublicKey(mldsaParams(suite), parts[0])
		if err != nil {
			return err
		}
		if err := mldsa.Verify(pk, mm, sigs[0], &mldsa.Options{Context: ctx(suite)}); err != nil {
			return fmt.Errorf("pqc: ML-DSA half invalid: %w", err)
		}
		var spk slhdsa.PublicKey
		spk.ID = slhID(suite)
		if err := spk.UnmarshalBinary(parts[1]); err != nil {
			return fmt.Errorf("pqc: bad SLH-DSA key: %w", err)
		}
		if !slhdsa.Verify(&spk, slhdsa.NewMessage(mm), sigs[1], []byte(ctx(suite))) {
			return errors.New("pqc: SLH-DSA half invalid")
		}
		return nil
	}
	return fmt.Errorf("pqc: unknown signature suite 0x%04x", suite)
}

// Decode splits an Encode()d byte string into exactly n parts.
func Decode(b []byte, n int) ([][]byte, error) {
	var out [][]byte
	for len(b) > 0 {
		if len(b) < 4 {
			return nil, errors.New("pqc: truncated field length")
		}
		l := binary.BigEndian.Uint32(b[:4])
		b = b[4:]
		if uint64(l) > uint64(len(b)) {
			return nil, errors.New("pqc: truncated field")
		}
		out = append(out, b[:l])
		b = b[l:]
	}
	if n >= 0 && len(out) != n {
		return nil, fmt.Errorf("pqc: expected %d fields, got %d", n, len(out))
	}
	return out, nil
}

// KeyID is the identity/address digest of a public key: SHA3-256("SRN-ID", suite, pub).
func KeyID(suite uint16, pub []byte) [32]byte {
	var sb [2]byte
	binary.BigEndian.PutUint16(sb[:], suite)
	return H("SRN-ID", sb[:], pub)
}
