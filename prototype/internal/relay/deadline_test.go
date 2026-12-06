package relay_test

import (
	"bytes"
	"errors"
	"net"
	"testing"
	"time"

	"srn/internal/ident"
	"srn/internal/netx"
	"srn/internal/pqc"
	"srn/internal/relay"
	"srn/internal/transport"
)

func TestTunnelRPCBoundsSilentPeer(t *testing.T) {
	root, err := ident.NewRoot(pqc.SigHybFast, bytes.Repeat([]byte{1}, 32))
	if err != nil {
		t.Fatal(err)
	}
	me, err := ident.NewSession(root, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	id := me.ID()
	opt := transport.Options{Expect: &id}
	for _, blockWrite := range []bool{false, true} {
		a, b := net.Pipe()
		done := make(chan error, 1)
		release := make(chan struct{})
		go func() {
			outer, err := transport.Server(b, me, opt)
			if err == nil {
				var inner *transport.Conn
				inner, err = transport.Server(relay.NewTunnel(outer), me, opt)
				if err == nil && !blockWrite {
					_, err = inner.ReadRecord()
				}
			}
			<-release
			done <- err
		}()
		outer, err := transport.Client(a, me, opt)
		if err != nil {
			t.Fatal(err)
		}
		inner, err := transport.Client(relay.NewTunnel(outer), me, opt)
		if err != nil {
			t.Fatal(err)
		}
		fallback := time.AfterFunc(3*time.Second, func() { a.Close() })
		err = (&netx.Client{C: inner, Timeout: 100 * time.Millisecond}).Call("ping", nil, nil)
		fallback.Stop()
		close(release)
		a.Close()
		b.Close()
		if srvErr := <-done; srvErr != nil || !errors.Is(err, netx.ErrCallTimeout) {
			t.Fatalf("write blocked %v: client %v, peer %v", blockWrite, err, srvErr)
		}
	}
}
