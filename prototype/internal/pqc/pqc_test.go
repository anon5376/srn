package pqc

import (
	"bytes"
	"testing"
	"time"
)

func TestSignVerifyAllSuites(t *testing.T) {
	for _, s := range []uint16{SigSession, SigHyb1, SigHybFast, SigHybRoot} {
		seed := bytes.Repeat([]byte{byte(s)}, 32)
		k, err := NewSigner(s, seed)
		if err != nil {
			t.Fatal(err)
		}
		msg := []byte("hello srn")
		t0 := time.Now()
		sig, err := k.Sign(msg)
		if err != nil {
			t.Fatal(err)
		}
		if SignatureSize(s) != uint64(len(sig)) {
			t.Fatal("fee quote witness size differs from signed witness", s)
		}
		dt := time.Since(t0)
		t1 := time.Now()
		if err := Verify(s, k.Public(), msg, sig); err != nil {
			t.Fatalf("%s: %v", SuiteName(s), err)
		}
		t.Logf("%s: pub=%dB sig=%dB sign=%v verify=%v", SuiteName(s), len(k.Public()), len(sig), dt, time.Since(t1))
		// tamper message
		if Verify(s, k.Public(), []byte("hello srN"), sig) == nil {
			t.Fatalf("%s: accepted tampered message", SuiteName(s))
		}
		// determinism of key derivation
		k2, _ := NewSigner(s, seed)
		if !bytes.Equal(k.Public(), k2.Public()) {
			t.Fatal("key derivation not deterministic")
		}
	}
}

// A hybrid signature must not verify under another suite id (suite binding),
// and a single half must not verify as a SIG-SESSION signature (stripping).
func TestHybridStrippingAndCrossSuite(t *testing.T) {
	k, _ := NewSigner(SigHybFast, bytes.Repeat([]byte{7}, 32))
	msg := []byte("transfer 10")
	sig, _ := k.Sign(msg)
	if Verify(SigHyb1, k.Public(), msg, sig) == nil {
		t.Fatal("cross-suite verification accepted")
	}
	parts, _ := Decode(sig, 2)
	pubs, _ := Decode(k.Public(), 2)
	if Verify(SigSession, pubs[0], msg, parts[0]) == nil {
		t.Fatal("stripped ML-DSA half verified as plain session signature")
	}
	// Corrupt only the SLH-DSA half: whole signature must fail.
	bad := append([]byte{}, parts[1]...)
	bad[100] ^= 1
	if Verify(SigHybFast, k.Public(), msg, Encode(parts[0], bad)) == nil {
		t.Fatal("hybrid accepted with invalid SLH-DSA half")
	}
	bad0 := append([]byte{}, parts[0]...)
	bad0[100] ^= 1
	if Verify(SigHybFast, k.Public(), msg, Encode(bad0, parts[1])) == nil {
		t.Fatal("hybrid accepted with invalid ML-DSA half")
	}
}

// Astra A3 §1: the AND-hybrid is EUF but not, in general, strongly unforgeable:
// two signatures on one message whose halves BOTH differ can be recombined into a
// third valid one. SRN signs the SLH-DSA half deterministically, so recombining
// honest outputs only reproduces an existing signature. Strong unforgeability is
// still NOT claimed (deterministic signing does not imply unique valid
// signatures); consensus never keys on signature bytes (tx IDs exclude witnesses).
func TestHybridRecombinationOfHonestSignatures(t *testing.T) {
	k, _ := NewSigner(SigHybFast, bytes.Repeat([]byte{3}, 32))
	msg := []byte("same message")
	s1, _ := k.Sign(msg) // ML-DSA half hedged (randomized); SLH-DSA half deterministic
	s2, _ := k.Sign(msg)
	a, _ := Decode(s1, 2)
	b, _ := Decode(s2, 2)
	if !bytes.Equal(a[1], b[1]) {
		t.Fatal("SLH-DSA half expected deterministic")
	}
	mixed := Encode(b[0], a[1])
	if Verify(SigHybFast, k.Public(), msg, mixed) != nil {
		t.Fatal("recombined signature should verify")
	}
	if !bytes.Equal(mixed, s2) {
		t.Fatal("with a deterministic SLH half, recombination must not yield a new byte string")
	}
}
