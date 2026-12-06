package web

import (
	"errors"
	"io"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// A9-M8: the bridge's own head reader (Server, Proxy, Fetch) rejects bare LF,
// stray CR and obs-fold, and still reads a strict head.
func TestA9StrictHeadReader(t *testing.T) {
	for name, raw := range map[string]string{
		"bare LF":         "GET / HTTP/1.1\nHost: a\n\n",
		"bare LF header":  "GET / HTTP/1.1\r\nHost: a\nX: b\r\n\r\n",
		"stray CR":        "GET / HTTP/1.1\r\nHost: a\rX: b\r\n\r\n",
		"obs-fold":        "GET / HTTP/1.1\r\nHost: a\r\nX: a\r\n b\r\n\r\n",
		"leading space":   "GET / HTTP/1.1\r\n Host: a\r\n\r\n",
		"response fold":   "HTTP/1.1 200 OK\r\nContent-Length: 0\r\nX: a\r\n\tb\r\n\r\n",
		"empty startline": "\r\nGET / HTTP/1.1\r\n\r\n",
	} {
		if _, _, err := newHeadReader(strings.NewReader(raw)).readHead(); !errors.Is(err, errMalformed) {
			t.Errorf("%s: got %v, want malformed", name, err)
		}
	}
	line, h, err := newHeadReader(strings.NewReader("GET /x HTTP/1.1\r\nHost: a\r\nX-Y: b c\r\n\r\nbody")).readHead()
	if err != nil || line != "GET /x HTTP/1.1" || h.Get("X-Y") != "b c" || h.Get("Host") != "a" {
		t.Fatalf("strict head: %q %v %v", line, h, err)
	}
	if _, _, err := newHeadReader(strings.NewReader("")).readHead(); err != io.EOF {
		t.Fatalf("empty stream: %v, want io.EOF", err)
	}
	if _, _, err := newHeadReader(strings.NewReader("GET / HTTP/1.1\r\nHost")).readHead(); err != io.ErrUnexpectedEOF {
		t.Fatalf("cut head: %v, want io.ErrUnexpectedEOF", err)
	}
}

type closeCount struct {
	net.Conn
	closed atomic.Int32
}

func (c *closeCount) Close() error { c.closed.Add(1); return c.Conn.Close() }

// A9-L2: after Stop, a write still to come (a background body copy) neither
// re-arms the idle timer nor closes the connection later.
func TestA9IdleWriterStop(t *testing.T) {
	a, b := net.Pipe() // nobody reads b: a write on a blocks
	defer b.Close()
	cc := &closeCount{Conn: a}
	w := newIdleWriter(cc, 50*time.Millisecond)
	w.Stop()
	done := make(chan error, 1)
	go func() { _, err := w.Write([]byte("late body bytes")); done <- err }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("write after Stop succeeded")
		}
	case <-time.After(300 * time.Millisecond):
		if cc.closed.Load() != 0 {
			t.Fatal("a write after Stop re-armed the idle timer, which closed the connection")
		}
		t.Fatal("write after Stop blocked")
	}
	time.Sleep(150 * time.Millisecond)
	if cc.closed.Load() != 0 {
		t.Fatal("connection closed by a stopped idle writer")
	}
}
