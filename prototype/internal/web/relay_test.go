package web

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"strings"
	"testing"

	"srn/internal/ident"
	"srn/internal/netx"
	"srn/internal/transport"
)

func TestBridgeRejectsOldRelayAndWrongInnerPeer(t *testing.T) {
	site, relay, visitor := sess(t, 21), sess(t, 22), sess(t, 23)
	dir := t.TempDir()
	for _, legacy := range []bool{true, false} {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { ln.Close() })
		go netx.Serve(ln, relay, nil, func(c *transport.Conn) {
			netx.ServeRPC(c, func(_ *ident.SessionCert, op string, _ json.RawMessage) (any, error) {
				if legacy || op != "relay.web" {
					return nil, errors.New("relay: unknown op")
				}
				return netx.Hijack{Reply: "ok", Take: func(leg *transport.Conn) {
					defer leg.Close()
					// Answer the inner handshake with the relay's own identity.
					if inner, err := transport.Server(leg, relay, transport.Options{}); err == nil {
						netx.ServeRPC(inner, (&Server{Dir: dir}).Handle)
					}
				}}, nil
			})
		})
		id := site.ID()
		ep := "relay:" + relay.ID().String() + "@" + ln.Addr().String()
		p := &Proxy{Me: visitor, AllowPrivate: true, Hints: map[ident.ID]string{id: ep}}
		var reply strings.Builder
		if c, ok := p.dialByID(context.Background(), bridgeWriter{Writer: &reply}, id, false); ok {
			c.Close()
			t.Fatal("accepted a circuit without the site's identity")
		}
		want := "could not reach this server or verify its identity"
		if legacy {
			want = "does not support free web circuits (relay.web)"
		}
		if !strings.Contains(reply.String(), want) {
			t.Fatalf("bridge response: %q", reply.String())
		}
	}
}

func TestWebBridgeRejectsWrongOuterRelay(t *testing.T) {
	site, actual, visitor := sess(t, 21), sess(t, 22), sess(t, 23)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go netx.Serve(ln, actual, nil, func(c *transport.Conn) {
		defer c.Close()
		netx.ServeRPC(c, func(_ *ident.SessionCert, _ string, _ json.RawMessage) (any, error) {
			return nil, errors.New("unexpected RPC after outer pin mismatch")
		})
	})
	ep := "relay:" + visitor.ID().String() + "@" + ln.Addr().String()
	c, err := dialWebRelay(context.Background(), visitor, site.ID(), ep, nil)
	if c != nil {
		c.Close()
	}
	if !errors.Is(err, transport.ErrAuth) {
		t.Fatalf("expected outer identity rejection, got %v", err)
	}
}
