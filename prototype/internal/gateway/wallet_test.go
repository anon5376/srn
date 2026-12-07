package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"srn/internal/agent"
	"srn/internal/ident"
	"srn/internal/node"
	"srn/internal/pqc"
	"srn/internal/transport"
	"sync/atomic"
	"testing"
	"time"

	"srn/internal/chain"
	"srn/internal/names"
	"srn/internal/netx"
)

func TestWalletNameExpiresAtEarliestCredential(t *testing.T) {
	now := time.Unix(1004, 0)
	f := newFake()
	record := f.records["post"].Record
	record.IssuedAt = 1000
	record.Expiry = 1017
	view := f.names["post"]
	view.V2 = true
	view.Policy = &chain.NamePolicy{CurPub: []byte{7}}
	view.Epoch = record.Epoch
	record.Delegation = &names.Delegation{Epoch: record.Epoch, OwnerPub: []byte{7}, IssuedAt: 1000, Expiry: 1006}
	s := newServer(f, func(c *Config) { c.Now = func() time.Time { return now } })
	lookup := func() map[string]any {
		t.Helper()
		code, b := s.WalletQuery("name/post")
		var m map[string]any
		if code != 200 || json.Unmarshal(b, &m) != nil {
			t.Fatalf("bad query: %d", code)
		}
		return m
	}
	if m := lookup(); m["record"] == nil || m["record"].(map[string]any)["source"] == nil {
		t.Fatal("missing resolver source")
	}
	n := f.calls
	now = time.Unix(1005, 0)
	lookup()
	if n != f.calls {
		t.Fatal("uncached fresh result")
	}
	now = time.Unix(1006, 0)
	if m := lookup(); m["record"] != nil || n == f.calls {
		t.Fatal("expired delegation returned as verified")
	}
}

func TestWalletNameOmitsRecordFromDifferentSnapshot(t *testing.T) {
	for _, change := range []func(*chain.NameView){
		func(v *chain.NameView) { a := chain.Address{8}; v.Owner = &a },
		func(v *chain.NameView) { v.Height++ },
		func(v *chain.NameView) { v.KeyEpoch++ },
		func(v *chain.NameView) { v.KeyPub = []byte{8} },
	} {
		f := newFake()
		change(f.names["post"])
		code, body := newServer(f, nil).WalletQuery("name/post")
		var result map[string]any
		if code != 200 || json.Unmarshal(body, &result) != nil || result["owner"] != f.names["post"].Owner.String() || result["record"] != nil {
			t.Fatalf("mixed snapshots: %s", body)
		}
	}
}

func TestWalletGatewayCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	started := make(chan struct{})
	be := &SRN{}
	release := be.BindWallet(ctx, func(ctx context.Context) (*netx.Client, error) {
		close(started)
		<-ctx.Done()
		return nil, ctx.Err()
	})
	defer release()
	done := make(chan struct{})
	go func() { defer close(done); newServer(be, nil).WalletQuery("account/" + owner.String()) }()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("dial did not start")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("gateway retained a cancelled wallet RPC")
	}
}

func TestWalletNameUsesResolverViewAtStableTip(t *testing.T) {
	root, err := ident.NewRoot(pqc.SigHybFast, bytes.Repeat([]byte{57}, 32))
	if err != nil {
		t.Fatal(err)
	}
	session, err := ident.NewSession(root, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	card := &ident.AgentCard{Role: "chain", Endpoint: ln.Addr().String(), Cert: session.Cert.Encode(), Expiry: session.Cert.NotAfter, Seq: 1}
	card.IDNonce = ident.SolveIDNonce(session.ID(), ident.IDPoWBits)
	if err := card.SignWith(session); err != nil {
		t.Fatal(err)
	}
	record := &names.Record{ChainID: "test", Name: "post", ServerID: session.ID().String(), Epoch: 1, Seq: 3, Expiry: session.Cert.NotAfter}
	if err := record.Sign(root.Signer); err != nil {
		t.Fatal(err)
	}
	const tip = uint64(42)
	confirmed := tip - agent.NameConfirmations + 1
	var observations atomic.Int32
	go netx.Serve(ln, session, nil, func(c *transport.Conn) {
		netx.ServeRPC(c, func(_ *ident.SessionCert, op string, body json.RawMessage) (any, error) {
			switch op {
			case "dht.ping":
				return card, nil
			case "chain.account":
				return node.AccountView{Address: owner, Height: tip}, nil
			case "dht.find_name":
				return map[string]any{"record": record}, nil
			case "chain.name":
				q, err := netx.Decode[node.NameQuery](body)
				if err != nil {
					return nil, err
				}
				height := tip
				if q.Confs == agent.NameConfirmations {
					height = confirmed
				} else {
					t.Errorf("unexpected separate tip lookup, confs=%d", q.Confs)
				}
				observations.Add(1)
				return chain.NameView{Name: "post", ChainID: "test", Owner: &owner, Status: chain.NameActive, Height: height, KeyEpoch: 1, KeyPub: root.Signer.Public(), KeySuite: root.Signer.Suite()}, nil
			default:
				return nil, fmt.Errorf("unexpected RPC %s", op)
			}
		})
	})
	b := &SRN{Addr: ln.Addr().String(), ID: session.ID().String()}
	app := newServer(b, func(cfg *Config) { cfg.Now = time.Now })
	code, body := app.WalletQuery("name/post")
	if b.rpc != nil {
		defer b.rpc.Close()
	}
	var got struct {
		Owner  string
		Height uint64
		Record *struct {
			Height   uint64
			Verified bool
		}
	}
	if code != 200 || json.Unmarshal(body, &got) != nil || got.Height != confirmed || got.Owner != owner.String() || got.Record == nil || got.Record.Height != got.Height || !got.Record.Verified || observations.Load() != 2 {
		t.Fatalf("expected one coherent confirmed owner and record, reads=%d, response=%d %s", observations.Load(), code, body)
	}
}
