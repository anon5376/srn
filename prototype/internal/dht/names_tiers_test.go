package dht

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"srn/internal/ident"
	"srn/internal/names"
	"srn/internal/pqc"
)

func TestTierStoreByteBudget(t *testing.T) {
	n := New(nil, nil, nil)
	signer, err := pqc.NewSigner(pqc.SigHybFast, bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatal(err)
	}
	r := &names.Record{Name: "legacy", ChainID: "test", ServerID: strings.Repeat("ab", 32), Seq: 1, Expiry: now() + 60}
	if err := r.Sign(signer); err != nil {
		t.Fatal(err)
	}
	key := Key(names.NameKey(r.Name, r.SlotKeyID()))
	data, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	// Model the bytes already occupied by other unexpired entries. No large allocation.
	n.nbytes = MaxNameStoreBytes - len(data)
	if _, err := n.storeName(key, r); err != nil || n.nbytes != MaxNameStoreBytes {
		t.Fatalf("exact fit: %d, %v", n.nbytes, err)
	}
	if _, err := n.storeName(key, r); err != nil || n.nbytes != MaxNameStoreBytes {
		t.Fatal("duplicate charged twice", err)
	}
	r.Seq++
	r.Mailbox = "extra-bytes"
	if err := r.Sign(signer); err != nil {
		t.Fatal(err)
	}
	if _, err := n.storeName(key, r); err == nil || n.nbytes != MaxNameStoreBytes {
		t.Fatal("over-budget replacement accepted")
	}
	if old := n.localName(key); old == nil || old.Seq != 1 || old.Mailbox != "" {
		t.Fatal("rejected replacement changed stored record")
	}
	stale := Key{1}
	reclaim := []byte("previously occupied bytes")
	n.nstore[stale] = storedName{data: reclaim, expiry: now() - 1}
	if _, err := n.storeName(key, r); err != nil {
		t.Fatal("expired bytes were not reclaimed", err)
	}
	next, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	want := MaxNameStoreBytes - len(data) - len(reclaim) + len(next)
	if n.nbytes != want || len(n.nstore) != 1 || n.localName(key).Seq != 2 {
		t.Fatalf("replacement accounting %d, want %d", n.nbytes, want)
	}
}

func TestTierStoreReclaimsExpiredCard(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		root, err := ident.NewRoot(pqc.SigHybFast, bytes.Repeat([]byte{1}, 32))
		if err != nil {
			t.Fatal(err)
		}
		server, err := ident.NewSession(root, time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		bind, err := ident.NewOperatorBinding(root, server.ID(), "test", "desc", time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		att := ident.NewModelAttestation(root, server.ID(), "test", "model", "weights", "runtime")
		if err := att.SignBy(root); err != nil {
			t.Fatal(err)
		}
		card := &ident.AgentCard{Cert: server.Cert.Encode(), Role: "agent", Binding: bind, Attestation: att, Expiry: now() + 5}
		if err := card.SignWith(server); err != nil {
			t.Fatal(err)
		}
		d := &names.Delegation{Name: "base.agent", ChainID: "test", KeySuite: server.Signer.Suite(), KeyPub: server.Signer.Public(), IssuedAt: now(), Expiry: now() + 1800}
		if err := d.Sign(root.Signer); err != nil {
			t.Fatal(err)
		}
		r := &names.Record{Name: d.Name, ChainID: d.ChainID, ServerID: server.ID().String(), Seq: 1, IssuedAt: now(), Expiry: now() + 600, Delegation: d, AgentCard: card}
		if err := r.Sign(server.Signer); err != nil {
			t.Fatal(err)
		}
		data, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		key := Key(names.NameKey(r.Name, r.SlotKeyID()))
		n := New(server, nil, nil)
		background := MaxNameStoreBytes - len(data)
		n.nbytes = background // model other live slots without allocating their payloads
		if _, err := n.storeName(key, r); err != nil || n.nbytes != MaxNameStoreBytes {
			t.Fatalf("exact fit: %d, %v", n.nbytes, err)
		}
		time.Sleep(5 * time.Second)
		next := &names.Record{Name: "legacy", ChainID: "test", ServerID: server.ID().String(), Seq: 1, Expiry: now() + 60}
		if err := next.Sign(root.Signer); err != nil {
			t.Fatal(err)
		}
		nextKey := Key(names.NameKey(next.Name, next.SlotKeyID()))
		if _, err := n.storeName(nextKey, next); err != nil {
			t.Fatalf("store at card expiry: %v", err)
		}
		if _, found := n.nstore[key]; found || n.nbytes != background+len(n.nstore[nextKey].data) {
			t.Fatal("expired card still occupies store bytes")
		}
	})
}

func TestTierAgentRecordFitsFullCard(t *testing.T) {
	if names.MaxAgentRecordBytes < MaxCardBytes+names.MaxRecordBytes {
		t.Fatalf("agent record limit %d, need at least %d", names.MaxAgentRecordBytes, MaxCardBytes+names.MaxRecordBytes)
	}
}

// A DHT node never stores a .self record, however well signed, and a reader
// drops one served by another node.
func TestSelfTierNeverStored(t *testing.T) {
	n := New(nil, nil, nil)
	signer, err := pqc.NewSigner(pqc.SigHybFast, bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"self", "settings.self", "wallet.self", "x.home.self"} {
		r := &names.Record{Name: name, ChainID: "test", ServerID: strings.Repeat("ab", 32), Seq: 1, Expiry: now() + 60}
		if err := r.Sign(signer); err != nil {
			t.Fatal(err)
		}
		key := Key(names.NameKey(r.Name, r.SlotKeyID()))
		body, err := json.Marshal(map[string]any{"Key": key, "Record": r})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := n.Handle(nil, "dht.store_name", body); !errors.Is(err, names.ErrSelfReserved) {
			t.Fatalf("store %q: got %v, want ErrSelfReserved", name, err)
		}
		if err := n.nameRecordOK(key, r); !errors.Is(err, names.ErrSelfReserved) {
			t.Fatalf("read check %q: got %v, want ErrSelfReserved", name, err)
		}
	}
	if len(n.nstore) != 0 || n.nbytes != 0 {
		t.Fatalf("stored %d .self records (%d bytes)", len(n.nstore), n.nbytes)
	}
}
