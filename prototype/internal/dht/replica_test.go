package dht

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"srn/internal/ident"
	"srn/internal/names"
	"srn/internal/netx"
	"srn/internal/pqc"
	"srn/internal/transport"
)

func TestReplicasSurviveRestarts(t *testing.T) {
	newRoot := func(b byte) *ident.Root {
		t.Helper()
		r, err := ident.NewRoot(pqc.SigHybFast, bytes.Repeat([]byte{b}, 32))
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	var missNameOnce atomic.Pointer[Node]
	missed := make(chan struct{}, 1)
	start := func(root *ident.Root, dir string) (*Node, func()) {
		t.Helper()
		s, err := ident.NewSession(root, time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		card := &ident.AgentCard{Cert: s.Cert.Encode(), Role: "relay", Endpoint: ln.Addr().String(), IDNonce: ident.SolveIDNonce(s.ID(), ident.IDPoWBits), Seq: uint64(time.Now().UnixNano()), Expiry: now() + 3600}
		if err := card.SignWith(s); err != nil {
			t.Fatal(err)
		}
		n := New(s, card, nil)
		if dir != "" {
			if err := n.LoadReplicas(dir); err != nil {
				t.Fatal(err)
			}
		}
		go netx.Serve(ln, s, nil, func(c *transport.Conn) {
			netx.ServeRPC(c, func(p *ident.SessionCert, op string, body json.RawMessage) (any, error) {
				if op == "dht.store_name" && missNameOnce.CompareAndSwap(n, nil) {
					missed <- struct{}{}
					return nil, errors.New("replica unavailable")
				}
				return n.Handle(p, op, body)
			})
		})
		stop := func() { ln.Close() }
		t.Cleanup(stop)
		return n, stop
	}
	author := newRoot(1)
	publisher, stopPublisher := start(author, "")
	session := publisher.Identity().Session
	card := *publisher.Identity().Card
	card.Role = "agent"
	card.Capabilities = []ident.Capability{{Name: "qa.answer"}}
	var err error
	card.Binding, err = ident.NewOperatorBinding(author, session.ID(), "fixture", "fixture", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	card.Attestation = ident.NewModelAttestation(author, session.ID(), "fixture", "fixture", "fixture", "fixture")
	if err := card.Attestation.SignBy(author); err != nil {
		t.Fatal(err)
	}
	if err := card.SignWith(session); err != nil {
		t.Fatal(err)
	}
	publisher.SetIdentity(session, &card)
	key := CapKey("qa.answer")
	rec := &names.Record{Name: "legacy", ChainID: "test", ServerID: strings.Repeat("ab", 32), Seq: 1, Expiry: now() + 3600}
	if err := rec.Sign(author.Signer); err != nil {
		t.Fatal(err)
	}
	nameKey := Key(names.NameKey(rec.Name, rec.SlotKeyID()))
	roots := []*ident.Root{newRoot(2), newRoot(3), newRoot(4)}
	dirs := make([]string, 3)
	nodes := make([]*Node, 3)
	stops := make([]func(), 3)
	for i, r := range roots {
		dirs[i] = filepath.Join(t.TempDir(), "records")
		nodes[i], stops[i] = start(r, dirs[i])
		if err := publisher.AddContact(nodes[i].Identity().Card); err != nil {
			t.Fatal(err)
		}
	}
	// The v0.1.0 publisher sends once, then stays offline for the whole test.
	if acks := publisher.PublishKeys(t.Context(), publisher.Identity(), []Key{key}); acks[key] != 3 {
		t.Fatal(acks)
	}
	if count, err := publisher.PublishName(rec); err != nil || count != 3 {
		t.Fatal(count, err)
	}
	stopPublisher()

	probe, _ := start(newRoot(5), "")
	hasBoth := func(n *Node) bool {
		t.Helper()
		target := n.Identity().Card
		var cards struct{ Values []*ident.AgentCard }
		if err := probe.call(target, "dht.find_value", map[string]Key{"Key": key}, &cards); err != nil {
			t.Fatal(err)
		}
		var name struct{ Record *names.Record }
		if err := probe.call(target, "dht.find_name", map[string]Key{"Key": nameKey}, &name); err != nil {
			t.Fatal(err)
		}
		return len(cards.Values) == 1 && bytes.Equal(mustJSON(cards.Values[0]), mustJSON(card)) && bytes.Equal(mustJSON(name.Record), mustJSON(rec))
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); nodes[0].Replicate(ctx, time.Hour) }()
	t.Cleanup(func() { cancel(); <-done })
	for i := 1; i < len(nodes); i++ {
		stops[i]()
		// Empty storage forces recovery over the network from the sole survivor.
		dirs[i] = filepath.Join(t.TempDir(), "records")
		nodes[i], stops[i] = start(roots[i], dirs[i])
		if hasBoth(nodes[i]) {
			t.Fatal("empty replica unexpectedly has publisher records")
		}
		if err := nodes[0].AddContact(nodes[i].Identity().Card); err != nil {
			t.Fatal(err)
		}
	}
	for _, n := range nodes {
		deadline := time.Now().Add(8 * time.Second)
		for !hasBoth(n) {
			if time.Now().After(deadline) {
				t.Fatal("returning replica missing publisher records")
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	cancel()
	<-done
	for _, stop := range stops {
		stop()
	}
	// All processes restart together, with no routing table or publisher.
	for i, r := range roots {
		restarted, _ := start(r, dirs[i])
		nodes[i] = restarted
		if !hasBoth(restarted) {
			t.Fatal("durable replica lost signed card or name", i)
		}
	}
	// Only the restored node has a routing entry. Its first name STORE
	// fails, so the periodic pass must repair it without another contact.
	if err := nodes[0].AddContact(probe.Identity().Card); err != nil {
		t.Fatal(err)
	}
	missNameOnce.Store(probe)
	ctx2, cancel2 := context.WithCancel(t.Context())
	done2 := make(chan struct{})
	go func() { defer close(done2); nodes[0].Replicate(ctx2, 200*time.Millisecond) }()
	defer func() { cancel2(); <-done2 }()
	select {
	case <-missed:
	case <-time.After(5 * time.Second):
		t.Fatal("restored replica never attempted to store at its known peer")
	}
	deadline := time.Now().Add(5 * time.Second)
	for !hasBoth(probe) {
		if time.Now().After(deadline) {
			t.Fatal("periodic replication failed to repair a missed name STORE")
		}
		time.Sleep(20 * time.Millisecond)
	}

}

func TestReplicaLoadRechecksSignatureAndExpiry(t *testing.T) {
	dir := t.TempDir()
	n := New(nil, nil, nil)
	signer, err := pqc.NewSigner(pqc.SigHybFast, bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatal(err)
	}
	r := &names.Record{Name: "legacy", ChainID: "test", ServerID: strings.Repeat("ab", 32), Seq: 1, Expiry: now() + 60}
	if err := r.Sign(signer); err != nil {
		t.Fatal(err)
	}
	k := Key(names.NameKey(r.Name, r.SlotKeyID()))
	if err := n.LoadReplicas(dir); err != nil {
		t.Fatal(err)
	}
	if _, err := n.storeName(k, r); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, nameFile(k))
	write := func() {
		b, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	r.Seq++
	write()
	restarted := New(nil, nil, nil)
	if err := restarted.LoadReplicas(dir); err != nil || restarted.localName(k) != nil {
		t.Fatal("corrupt replica prevented startup or was served", err)
	}
	r.Expiry = now() - 1
	if err := r.Sign(signer); err != nil {
		t.Fatal(err)
	}
	write()
	restored := New(nil, nil, nil)
	if err := restored.LoadReplicas(dir); err != nil || restored.localName(k) != nil {
		t.Fatal("expired record restored", err)
	}
}

func TestReplicaVersionAfterExpiry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		root, err := ident.NewRoot(pqc.SigHybFast, bytes.Repeat([]byte{8}, 32))
		if err != nil {
			t.Fatal(err)
		}
		session, err := ident.NewSession(root, 2*time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		card := &ident.AgentCard{Cert: session.Cert.Encode(), Role: "relay", Endpoint: "127.0.0.1:1", IDNonce: ident.SolveIDNonce(session.ID(), ident.IDPoWBits)}
		record := &names.Record{Name: "legacy", ChainID: "test", ServerID: strings.Repeat("ab", 32)}
		var key Key
		n := New(session, card, nil)
		dir := t.TempDir()
		if err := n.LoadReplicas(dir); err != nil {
			t.Fatal(err)
		}
		storeBoth := func(seq, expiry uint64) (error, error) {
			record.Seq, record.Expiry = seq, expiry
			if err := record.Sign(root.Signer); err != nil {
				t.Fatal(err)
			}
			key = Key(names.NameKey(record.Name, record.SlotKeyID()))
			_, nameErr := n.storeName(key, record)
			card.Seq, card.Expiry = seq, expiry
			if err := card.SignWith(session); err != nil {
				t.Fatal(err)
			}
			_, cardErr := n.Handle(nil, "dht.store", mustJSON(map[string]any{"Key": NodeKey(session.ID()), "Card": card}))
			return nameErr, cardErr
		}
		if a, b := storeBoth(2, now()+2); a != nil || b != nil {
			t.Fatal(a, b)
		}
		// Live retries must match the signed bytes, including after restart.
		replay := mustJSON(map[string]any{"Key": NodeKey(session.ID()), "Card": card})
		n = New(session, card, nil)
		if err := n.LoadReplicas(dir); err != nil {
			t.Fatal(err)
		}
		if _, err := n.Handle(nil, "dht.store", replay); err != nil {
			t.Fatal("identical retry", err)
		}
		card.Endpoint = "127.0.0.1:2"
		if a, b := storeBoth(2, now()+60); a == nil || b == nil {
			t.Fatal("same sequence replaced signed content", a, b)
		}
		time.Sleep(3 * time.Second)
		if a, b := storeBoth(1, now()+600); a == nil || b == nil {
			t.Fatal("older record admitted", a, b)
		}
		// The stale STORE triggered expiry cleanup. The payloads have gone;
		// restart again to exercise just the compact history index.
		for _, slot := range []string{nameFile(key), cardFile(NodeKey(session.ID()), session.ID().String())} {
			if _, err := os.Stat(filepath.Join(dir, slot)); !os.IsNotExist(err) {
				t.Fatal("expired payload still on disk", err)
			}
		}
		n = New(session, card, nil)
		if err := n.LoadReplicas(dir); err != nil {
			t.Fatal(err)
		}
		if a, b := storeBoth(1, now()+600); a == nil || b == nil {
			t.Fatal("stale record accepted after restart", a, b)
		}
		if a, b := storeBoth(3, now()+600); a != nil || b != nil {
			t.Fatal("newer record refused", a, b)
		}
	})
}

func TestReplicaLoadChargesOnlyReadableValidRecords(t *testing.T) {
	dir := t.TempDir()
	signer, err := pqc.NewSigner(pqc.SigHybFast, bytes.Repeat([]byte{10}, 32))
	if err != nil {
		t.Fatal(err)
	}
	rec := &names.Record{Name: "live", ChainID: "test", ServerID: strings.Repeat("ab", 32), Seq: 1, Expiry: now() + 600}
	if err := rec.Sign(signer); err != nil {
		t.Fatal(err)
	}
	key := Key(names.NameKey(rec.Name, rec.SlotKeyID()))
	raw := mustJSON(rec)
	put := func(name string, data []byte, mode os.FileMode) {
		if err := os.WriteFile(filepath.Join(dir, name), data, mode); err != nil {
			t.Fatal(err)
		}
	}
	put(nameFile(key), raw, 0600)
	bad := strings.Repeat("0", 64) + ".card"
	unreadable := strings.Repeat("1", 64) + ".name"
	put(bad, bytes.Repeat([]byte{'x'}, len(raw)), 0600)
	put(unreadable, []byte("unreadable"), 0000)
	put("unrelated", bytes.Repeat([]byte{'x'}, len(raw)*2), 0600)
	_, readErr := os.ReadFile(filepath.Join(dir, unreadable))
	var reports []string
	n := New(nil, nil, nil)
	n.Log = func(_ string, d any) { reports = append(reports, string(mustJSON(d))) }
	n.ReplicaLimit = int64(len(raw) + 1)
	if err := n.LoadReplicas(dir); err != nil {
		t.Fatal(err)
	}
	if n.localName(key) == nil || n.replicaBytes != int64(len(raw)) {
		t.Fatal("incorrect load or byte budget", n.replicaBytes)
	}
	for _, file := range []string{bad, unreadable} {
		if _, err := os.Lstat(filepath.Join(dir, file)); !os.IsNotExist(err) {
			t.Fatal("invalid replica retained", file, err)
		}
	}
	if len(reports) != 2 || readErr != nil && !strings.Contains(strings.Join(reports, " "), "permission denied") {
		t.Fatal("missing per-file errors", reports)
	}
	// Losing access to history must not authorize an older STORE for this slot.
	if err := os.WriteFile(filepath.Join(dir, "versions", nameFile(key)), []byte("truncated"), 0600); err != nil {
		t.Fatal(err)
	}
	restarted := New(nil, nil, nil)
	if err := restarted.LoadReplicas(dir); err != nil {
		t.Fatal(err)
	}
	if _, err := restarted.storeName(key, rec); err == nil || restarted.localName(key) != nil {
		t.Fatal("served slot with unreadable version history", err)
	}
	if _, err := os.Stat(filepath.Join(dir, nameFile(key))); err != nil {
		t.Fatal("lost recoverable payload", err)
	}

}

func TestReplicaDiskLimitIncludingTemporaryFile(t *testing.T) {
	signer, err := pqc.NewSigner(pqc.SigHybFast, bytes.Repeat([]byte{9}, 32))
	if err != nil {
		t.Fatal(err)
	}
	rec := &names.Record{Name: "legacy", ChainID: "test", ServerID: strings.Repeat("ab", 32), Seq: 1, Expiry: now() + 600}
	if err := rec.Sign(signer); err != nil {
		t.Fatal(err)
	}
	k := Key(names.NameKey(rec.Name, rec.SlotKeyID()))
	raw, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	n := New(nil, nil, nil)
	n.ReplicaLimit = int64(len(raw))
	if err := n.LoadReplicas(dir); err != nil {
		t.Fatal(err)
	}
	if _, err := n.storeName(k, rec); err != nil {
		t.Fatal(err)
	}
	for _, restart := range []bool{false, true} {
		if restart {
			n = New(nil, nil, nil)
			n.ReplicaLimit = int64(len(raw))
			if err := n.LoadReplicas(dir); err != nil {
				t.Fatal(err)
			}
		}
		rec.Seq++
		if err := rec.Sign(signer); err != nil {
			t.Fatal(err)
		}
		if _, err := n.storeName(k, rec); err == nil {
			t.Fatal("unbudgeted temporary file accepted")
		}
		stored, err := os.ReadFile(filepath.Join(dir, nameFile(k)))
		if err != nil || !bytes.Equal(raw, stored) || n.localName(k).Seq != 1 {
			t.Fatal("rejected replacement changed replica", err)
		}
	}
}

func TestReplicaCrashBetweenPayloadAndHistory(t *testing.T) {
	dir := t.TempDir()
	restart := func() *Node {
		t.Helper()
		n := New(nil, nil, nil)
		if err := n.LoadReplicas(dir); err != nil {
			t.Fatal(err)
		}
		return n
	}
	n := restart()
	signer, err := pqc.NewSigner(pqc.SigHybFast, bytes.Repeat([]byte{9}, 32))
	if err != nil {
		t.Fatal(err)
	}
	r := &names.Record{Name: "crash", ChainID: "test", ServerID: strings.Repeat("ab", 32), Seq: 1, Expiry: now() + 600}
	if err := r.Sign(signer); err != nil {
		t.Fatal(err)
	}
	k := Key(names.NameKey(r.Name, r.SlotKeyID()))
	old := mustJSON(r)
	if _, err := n.storeName(k, r); err != nil {
		t.Fatal(err)
	}
	// Deny creation of just the index's temporary file. Payload replacement
	// must already be durable when STORE reports this failure.
	slot := nameFile(k)
	block := filepath.Join(dir, "versions", slot+".tmp")
	if err := os.Mkdir(block, 0700); err != nil {
		t.Fatal(err)
	}
	r.Seq = 3
	if err := r.Sign(signer); err != nil {
		t.Fatal(err)
	}
	if _, err := n.storeName(k, r); err == nil {
		t.Fatal("history failure acknowledged")
	}
	if err := os.Remove(block); err != nil {
		t.Fatal(err)
	}
	n = restart()
	if got := n.localName(k); got == nil || got.Seq != 3 || n.seenVersions[slot].Seq != 3 {
		t.Fatal("did not recover the new payload")
	}
	// The legacy order can instead leave newer history beside the old payload.
	if err := os.WriteFile(filepath.Join(dir, slot), old, 0600); err != nil {
		t.Fatal(err)
	}
	n = restart()
	if got := n.localName(k); got == nil || got.Seq != 1 || n.seenVersions[slot].Seq != 3 {
		t.Fatal("lost the previous valid payload or its newer history fence")
	}
	if _, err := n.storeName(k, n.localName(k)); !errors.Is(err, errOlderReplica) {
		t.Fatal("cached payload bypassed newer history on STORE", err)
	}
	r.Seq = 2
	if err := r.Sign(signer); err != nil {
		t.Fatal(err)
	}
	if _, err := n.storeName(k, r); !errors.Is(err, errOlderReplica) {
		t.Fatal("network STORE crossed recovered fence", err)
	}
	// A temporarily inaccessible index directory can hide a fence higher
	// than the retained payload. Repair must read that fence before writing.
	versions := filepath.Join(dir, "versions")
	if err := os.Rename(versions, versions+".saved"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(versions, nil, 0600); err != nil {
		t.Fatal(err)
	}
	n = restart()
	n.retryHistory()
	if got := n.localName(k); got == nil || got.Seq != 1 {
		t.Fatal("lost signed payload during index outage")
	}
	if _, err := n.storeName(k, r); err == nil {
		t.Fatal("accepted STORE with unknown version fence")
	}
	if err := os.Remove(versions); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(versions+".saved", versions); err != nil {
		t.Fatal(err)
	}
	n.retryHistory()
	if _, err := n.storeName(k, r); !errors.Is(err, errOlderReplica) {
		t.Fatal("lost restored version fence", err)
	}

}
