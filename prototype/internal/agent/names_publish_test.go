package agent

import (
	"bytes"
	"crypto/mlkem"
	"crypto/rand"
	"errors"
	"strings"
	"testing"
	"time"

	"srn/internal/dht"
	"srn/internal/ident"
	"srn/internal/names"
	"srn/internal/pqc"
)

// A7 Medium 10: publishing a record that no remote DHT node accepted is an
// error, not a success with zero copies.
func TestPublishRecordNeedsARemoteCopy(t *testing.T) {
	seed := make([]byte, 32)
	rand.Read(seed)
	root, err := ident.NewRoot(pqc.SigHybFast, seed)
	if err != nil {
		t.Fatal(err)
	}
	sess, err := ident.NewSession(root, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	card := &ident.AgentCard{Cert: sess.Cert.Encode(), Role: "client", Endpoint: "nat-pending", Seq: 1, Expiry: uint64(time.Now().Add(time.Hour).Unix())}
	n := &Net{Sess: sess, DHT: dht.New(sess, card, nil)} // no contacts: nobody to store at
	key, err := pqc.NewSigner(pqc.SigHybFast, bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatal(err)
	}
	r := &names.Record{ChainID: "c", Name: "alice", ServerID: sess.ID().String(), Epoch: 1, Seq: 1, Expiry: uint64(time.Now().Add(time.Hour).Unix())}
	if err := r.Sign(key); err != nil {
		t.Fatal(err)
	}
	if _, stored, err := publishRecord(n, r); !errors.Is(err, ErrNoRemoteCopy) {
		t.Fatalf("publish with no remote copy: stored=%d err=%v", stored, err)
	}
	bad := *r
	bad.Seq = 2 // signature no longer covers the record
	if _, _, err := publishRecord(n, &bad); err == nil || errors.Is(err, ErrNoRemoteCopy) {
		t.Fatalf("a record the local store refuses must report that error: %v", err)
	}
}

// The publisher must carry the tier fields into the signed subname.
func TestSignRecordV2TierFields(t *testing.T) {
	owner, err := pqc.NewSigner(pqc.SigHybFast, bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatal(err)
	}
	key, err := mlkem.GenerateKey1024()
	if err != nil {
		t.Fatal(err)
	}
	id := strings.Repeat("ab", 32)
	box := &names.BoxPointer{RelayID: id, MailboxID: make([]byte, 16), EK: key.EncapsulationKey().Bytes()}
	price := &names.Price{Currency: "srn", Fixed: 3, PerChunk: 2, PerKiB: 1, MaxTotal: 9}
	for _, spec := range []RecordSpec{
		{Name: "notes.base.box", Server: id, Box: box},
		{Name: "notes.base.svc", Server: id, Price: price, Schemas: []string{id}},
	} {
		t.Run(spec.Name, func(t *testing.T) {
			f, err := NewDelegation("local", names.Registrable(spec.Name), 1, owner, time.Hour)
			if err != nil {
				t.Fatal(err)
			}
			r, err := SignRecordV2(f, spec, time.Minute)
			if err != nil {
				t.Fatal(err)
			}
			if r.Box != spec.Box || r.Price != spec.Price {
				t.Fatal("tier data lost during signing")
			}
		})
	}
}
