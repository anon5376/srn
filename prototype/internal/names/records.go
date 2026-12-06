package names

// SRN Names v0.2 records (research/names-council.md §2, §4).
//
// A v0.2 record lives at most RecordLifetime seconds (expiry - issued_at),
// is refreshed every RecordRefresh seconds with a new seq, carries the
// on-chain epoch, and is signed by a short-lived record key. The owner key
// K_cur (on chain) certifies that record key in a Delegation bound to (chain,
// name, epoch) and valid for at most DelegationMaxLife, so K_cur can stay
// offline while the publisher refreshes hourly. An epoch change (transfer,
// recovery, re-registration) voids every older record and delegation at once.

import (
	"errors"
	"fmt"

	"srn/internal/pqc"
)

// Record-freshness constants (council §2 table).
const (
	RecordLifetime    = 3600                          // s: expiry - issued_at
	RecordRefresh     = 1800                          // s: honest publishers re-sign this often
	RecordSkew        = 30                            // s: accepted clock skew each way
	StaleBound        = RecordLifetime + 2*RecordSkew // 3,660 s: a cold resolver drops a replaced record by then
	QueryNodes        = 8                             // DHT nodes a resolver asks (dht.K); highest valid seq wins
	DelegationMaxLife = 30 * 24 * 3600                // s: a record key certificate lives at most 30 days
)

// Delegation certifies a record key for one name and epoch, signed by the
// name's owner key K_cur. It travels inside every v0.2 record so DHT storers
// can check the slot (keyed by the owner key) without the chain.
type Delegation struct {
	ChainID    string `json:"chain_id"`
	Name       string `json:"name"` // top-level name
	Epoch      uint64 `json:"epoch"`
	KeySuite   uint16 `json:"key_suite"` // record key (ML-DSA-65 session suite or hybrid)
	KeyPub     []byte `json:"key_pub"`
	IssuedAt   uint64 `json:"issued_at"`
	Expiry     uint64 `json:"expiry"`
	OwnerSuite uint16 `json:"owner_suite"` // K_cur
	OwnerPub   []byte `json:"owner_pub"`
	Sig        []byte `json:"sig"`
}

// SigningBytes is what K_cur signs.
func (d *Delegation) SigningBytes() []byte {
	return pqc.Encode([]byte("SRN-NameDelegation-v2"), []byte(d.ChainID), []byte(d.Name), u64(d.Epoch), u16(d.KeySuite), d.KeyPub,
		u64(d.IssuedAt), u64(d.Expiry), u16(d.OwnerSuite), d.OwnerPub)
}

// Sign sets the owner key fields and signs with K_cur.
func (d *Delegation) Sign(owner pqc.Signer) error {
	d.OwnerSuite, d.OwnerPub = owner.Suite(), owner.Public()
	sig, err := owner.Sign(d.SigningBytes())
	d.Sig = sig
	return err
}

// VerifySig checks K_cur's signature.
func (d *Delegation) VerifySig() error {
	if err := pqc.Verify(d.OwnerSuite, d.OwnerPub, d.SigningBytes(), d.Sig); err != nil {
		return fmt.Errorf("names: delegation signature: %w", err)
	}
	return nil
}

func (d *Delegation) digest() [32]byte { return pqc.H("SRN-NameDelegationID", d.SigningBytes(), d.Sig) }

func (r *Record) signingBytesV2() []byte {
	dg := r.Delegation.digest()
	base := pqc.Encode([]byte("SRN-NameRecord-v2"), []byte(r.ChainID), []byte(r.Name), []byte(r.ServerID),
		list(r.Endpoints), []byte(r.Mailbox), list(r.Capabilities), list(r.Schemas),
		u16(r.NextKeySuite), r.NextKeyPub, u64(r.Epoch), u64(r.Seq), u64(r.IssuedAt), u64(r.Expiry), u16(r.KeySuite), r.KeyPub, dg[:])
	return append(base, r.tierSigningBytes()...)
}

// Digest identifies a record's content (signature excluded: ML-DSA signs
// with fresh randomness), for the resolver's equal-seq conflict check.
func (r *Record) Digest() [32]byte { return pqc.H("SRN-NameRecordDigest", r.SigningBytes()) }

// checkRecordKey accepts a hybrid key (CheckKey) or a bare ML-DSA-65 session
// key, which v0.2 allows for the short-lived record key only.
func checkRecordKey(pol *pqc.Policy, suite uint16, pub []byte) error {
	if suite == pqc.SigSession {
		if !pol.Allows(suite, pol.Height) || len(pub) == 0 || len(pub) > MaxKeyBytes {
			return errors.New("names: bad record key")
		}
		return nil
	}
	return CheckKey(pol, suite, pub)
}

// FreshAt checks a v0.2 lifetime window at unix time now:
// issuedAt <= now + skew and now - skew < expiry, with expiry - issuedAt in
// (0, life]. So a record a resolver could accept at time t stops being
// accepted before t + life + 2*skew.
func FreshAt(issuedAt, expiry, life, now uint64) error {
	if expiry <= issuedAt || expiry-issuedAt > life {
		return fmt.Errorf("names: lifetime must be in (0, %d] s", life)
	}
	if issuedAt > now+RecordSkew {
		return errors.New("names: issued in the future (presigned)")
	}
	if now >= expiry+RecordSkew {
		return errors.New("names: record expired")
	}
	return nil
}

func (r *Record) checkFormatV2(now uint64, pol *pqc.Policy) error {
	d := r.Delegation
	if err := checkRecordKey(pol, r.KeySuite, r.KeyPub); err != nil {
		return err
	}
	if err := CheckKey(pol, d.OwnerSuite, d.OwnerPub); err != nil {
		return fmt.Errorf("names: delegation owner key: %w", err)
	}
	if d.ChainID != r.ChainID || d.Name != Registrable(r.Name) || d.Epoch != r.Epoch || d.KeySuite != r.KeySuite || string(d.KeyPub) != string(r.KeyPub) {
		return errors.New("names: delegation does not cover this record (chain, name, epoch or key)")
	}
	return r.FreshV2(now)
}

// FreshV2 re-checks a v0.2 record's and delegation's windows at unix time
// now (the bridge calls it again just before sending Srn-Verified-Name).
func (r *Record) FreshV2(now uint64) error {
	if r.Delegation == nil {
		if r.Expiry <= now {
			return errors.New("names: record expired")
		}
		return nil
	}
	if Tier(r.Name) == "agent" {
		expiry, err := r.agentExpiry()
		if err != nil || now >= expiry {
			return errors.New("names: agent credentials missing, malformed or expired")
		}
	}
	if err := FreshAt(r.Delegation.IssuedAt, r.Delegation.Expiry, DelegationMaxLife, now); err != nil {
		return err
	}
	return FreshAt(r.IssuedAt, r.Expiry, RecordLifetime, now)
}

// ServeUntil is the earliest signed expiry of a verified record and its
// credentials. Local storage and caches stop serving at this instant.
func (r *Record) ServeUntil() uint64 {
	expiry := r.Expiry
	if d := r.Delegation; d != nil {
		expiry = min(expiry, d.Expiry)
	}
	if r.AgentCard != nil {
		cardExpiry, _ := r.agentExpiry() // malformed credentials expire immediately
		expiry = min(expiry, cardExpiry)
	}
	return expiry
}

func (r *Record) checkOwnerV2(e *ChainEntry) error {
	d := r.Delegation
	if r.ChainID != e.ChainID {
		return errors.New("names: record is for another chain")
	}
	if len(e.KeyPub) == 0 || d.OwnerSuite != e.KeySuite || string(d.OwnerPub) != string(e.KeyPub) {
		return errors.New("names: record key not certified by the name's on-chain owner key")
	}
	if r.Epoch != e.Epoch || d.Epoch != e.Epoch {
		return errors.New("names: record from an earlier epoch")
	}
	if r.Seq < e.MinSeq {
		return fmt.Errorf("names: record seq %d is below the on-chain min_seq %d", r.Seq, e.MinSeq)
	}
	return nil
}
