package netx

import (
	"encoding/json"
	"errors"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"srn/internal/ident"
	"srn/internal/transport"
)

func a9Server(t *testing.T) (dial func() (*transport.Conn, error)) {
	srv := testSession(t, 31)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go Serve(ln, srv, nil, func(c *transport.Conn) {
		ServeRPC(c, func(_ *ident.SessionCert, op string, _ json.RawMessage) (any, error) {
			switch op {
			case "slow":
				time.Sleep(300 * time.Millisecond)
			case "big":
				return strings.Repeat("x", 64<<10), nil
			}
			return op, nil
		})
	})
	id, cli := srv.ID(), testSession(t, 32)
	return func() (*transport.Conn, error) { return Dial(ln.Addr().String(), cli, &id, nil) }
}

// A9-L1: Close lets the call in flight finish, then later calls fail with
// ErrClientClosed and never redial.
func TestA9ClientCloseWaitsForCall(t *testing.T) {
	dial := a9Server(t)
	tc, err := dial()
	if err != nil {
		t.Fatal(err)
	}
	var redials atomic.Int32
	c := &Client{C: tc, Timeout: 5 * time.Second, Redial: func() (*transport.Conn, error) { redials.Add(1); return dial() }}
	done := make(chan error, 1)
	go func() {
		var s string
		done <- c.Call("slow", nil, &s)
	}()
	time.Sleep(50 * time.Millisecond) // the slow call holds the client
	c.Close()
	if err := <-done; err != nil {
		t.Fatalf("call in flight was cut by Close: %v", err)
	}
	if err := c.Call("echo", nil, nil); !errors.Is(err, ErrClientClosed) {
		t.Fatalf("call after Close: %v", err)
	}
	if redials.Load() != 0 {
		t.Fatalf("closed client redialled %d times", redials.Load())
	}
}

// A9-M6: MaxResponse refuses a reply larger than the cap before decoding it,
// and closes the half-read session.
func TestA9ClientMaxResponse(t *testing.T) {
	dial := a9Server(t)
	tc, err := dial()
	if err != nil {
		t.Fatal(err)
	}
	c := &Client{C: tc, Timeout: 5 * time.Second, MaxResponse: 32 << 10}
	var s string
	if err := c.Call("big", nil, &s); err == nil || len(s) != 0 {
		t.Fatalf("64 KiB reply under a 32 KiB cap: err %v, decoded %d bytes", err, len(s))
	}
	c.MaxResponse = 0
	if err := c.Call("echo", nil, &s); err == nil {
		t.Fatal("session still used after a half-read reply")
	}
}

// A9-M7: CallWithin ends a call by the caller's own deadline even when the
// client's Timeout is longer (WaitConfs polls with it).
func TestA9CallWithinShortensDeadline(t *testing.T) {
	dial := a9Server(t)
	tc, err := dial()
	if err != nil {
		t.Fatal(err)
	}
	c := &Client{C: tc, Timeout: 5 * time.Second}
	start := time.Now()
	if err := c.CallWithin("slow", nil, nil, 100*time.Millisecond); !errors.Is(err, ErrCallTimeout) {
		t.Fatalf("slow call under a 100 ms budget: %v", err)
	}
	if el := time.Since(start); el > 250*time.Millisecond {
		t.Fatalf("call took %s under a 100 ms budget", el)
	}
}
