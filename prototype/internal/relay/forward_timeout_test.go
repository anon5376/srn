package relay

import (
	"bytes"
	"net"
	"testing"
	"time"

	"srn/internal/ident"
	"srn/internal/pqc"
	"srn/internal/transport"
)

func TestSpliceClosesBothLegsOnBlockedWrite(t *testing.T) {
	root, err := ident.NewRoot(pqc.SigHybFast, bytes.Repeat([]byte{1}, 32))
	if err != nil {
		t.Fatal(err)
	}
	session, err := ident.NewSession(root, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	pair := func() (*transport.Conn, *transport.Conn) {
		l, r := net.Pipe()
		t.Cleanup(func() { l.Close(); r.Close() })
		srv := make(chan *transport.Conn, 1)
		go func() { c, _ := transport.Server(r, session, transport.Options{}); srv <- c }()
		id := session.ID()
		c, err := transport.Client(l, session, transport.Options{Expect: &id})
		if err != nil {
			t.Fatal(err)
		}
		return c, <-srv
	}
	for _, reverse := range []bool{false, true} {
		client, a := pair()
		target, b := pair()
		done := make(chan struct{})
		go func() {
			splice(a, b, NewMeter(0, 10, 1000), nil, func(string, any) {}, 40*time.Millisecond)
			close(done)
		}()
		if reverse {
			err = target.WriteRecord([]byte("reply"))
		} else {
			err = client.WriteRecord([]byte("Drequest"))
		}
		if err != nil {
			t.Fatal(err)
		}
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Fatal("blocked forwarder held circuit")
		}
		for _, p := range []*transport.Conn{client, target} {
			if _, err := p.ReadRecord(); err == nil {
				t.Fatal("circuit remained open")
			}
		}
	}
}
