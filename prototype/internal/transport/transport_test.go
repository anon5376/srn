package transport

import (
	"bytes"
	"io"
	"net"
	"testing"
	"time"

	"srn/internal/ident"
	"srn/internal/pqc"
)

func mkSession(t *testing.T, b byte) *ident.Session {
	r, err := ident.NewRoot(pqc.SigHybFast, bytes.Repeat([]byte{b}, 32))
	if err != nil {
		t.Fatal(err)
	}
	s, err := ident.NewSession(r, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func pair(t *testing.T, a, b *ident.Session, expect *ident.ID) (*Conn, *Conn, error, error) {
	c1, c2 := net.Pipe()
	type res struct {
		c   *Conn
		err error
	}
	ch := make(chan res, 1)
	go func() {
		c, err := Server(c2, b, Options{})
		ch <- res{c, err}
		if err != nil {
			c2.Close()
		}
	}()
	ca, errA := Client(c1, a, Options{Expect: expect})
	if errA != nil {
		c1.Close()
	}
	r := <-ch
	return ca, r.c, errA, r.err
}

func TestHandshakeAndRecords(t *testing.T) {
	a, b := mkSession(t, 1), mkSession(t, 2)
	id := b.ID()
	ca, cb, e1, e2 := pair(t, a, b, &id)
	if e1 != nil || e2 != nil {
		t.Fatal(e1, e2)
	}
	if ca.SID != cb.SID || ca.Peer.ID() != b.ID() || cb.Peer.ID() != a.ID() {
		t.Fatal("session mismatch")
	}
	go ca.WriteRecord([]byte("ping"))
	got, err := cb.ReadRecord()
	if err != nil || string(got) != "ping" {
		t.Fatal(err, got)
	}
	// large stream through Read/Write
	big := bytes.Repeat([]byte("x"), 200000)
	go ca.Write(big)
	buf := make([]byte, len(big))
	if _, err := io.ReadFull(cb, buf); err != nil || !bytes.Equal(buf, big) {
		t.Fatal("stream mismatch", err)
	}
}

func TestWrongIdentityRejected(t *testing.T) {
	a, b, c := mkSession(t, 1), mkSession(t, 2), mkSession(t, 3)
	wrong := c.ID()
	_, _, e1, _ := pair(t, a, b, &wrong)
	if e1 == nil {
		t.Fatal("client accepted responder with unexpected identity")
	}
}

// mitm forwards frames between two pipes and lets f mutate frame number n.
func mitm(t *testing.T, a, b *ident.Session, n int, f func([]byte) []byte) (error, error) {
	cA, mA := net.Pipe()
	mB, cB := net.Pipe()
	go relayFrames(mA, mB, n, f, 0)
	go relayFrames(mB, mA, n, f, 1)
	ch := make(chan error, 1)
	go func() { _, err := Server(cB, b, Options{}); cB.Close(); ch <- err }()
	_, errA := Client(cA, a, Options{AllowUnpinned: true})
	cA.Close()
	return errA, <-ch
}

// frame indices: 0 = M1 (A->B), 1 = M2 (B->A), 2 = M3 (A->B)
func relayFrames(src, dst net.Conn, target int, f func([]byte) []byte, dir int) {
	idx := dir
	for {
		fr, err := readFrame(src, MaxFrame)
		if err != nil {
			dst.Close()
			return
		}
		if idx == target {
			fr = f(fr)
		}
		writeFrame(dst, fr)
		idx += 2
	}
}

func TestTamperEveryHandshakeMessage(t *testing.T) {
	a, b := mkSession(t, 1), mkSession(t, 2)
	for n := 0; n < 3; n++ {
		for _, pos := range []int{9, 50, 2000, -20} {
			e1, e2 := mitm(t, a, b, n, func(fr []byte) []byte {
				p := pos
				if p < 0 {
					p = len(fr) + p
				}
				p %= len(fr)
				fr = append([]byte{}, fr...)
				fr[p] ^= 0x01
				return fr
			})
			if e1 == nil && e2 == nil {
				t.Fatalf("tampering frame %d at %d went undetected", n, pos)
			}
		}
	}
}

func TestSuiteDowngradeRejected(t *testing.T) {
	a, b := mkSession(t, 1), mkSession(t, 2)
	e1, e2 := mitm(t, a, b, 0, func(fr []byte) []byte {
		fr = append([]byte{}, fr...)
		i := bytes.Index(fr, SuiteList)
		fr[i+1] = 0x02 // pretend weaker KEM
		return fr
	})
	if e1 == nil && e2 == nil {
		t.Fatal("suite list modification undetected")
	}
}

func TestRecordReplayAndReorderRejected(t *testing.T) {
	a, b := mkSession(t, 1), mkSession(t, 2)
	c1, m1 := net.Pipe()
	m2, c2 := net.Pipe()
	var captured [][]byte
	done := make(chan struct{})
	go func() { // A->B, capture post-handshake records and replay the first one
		i := 0
		for {
			fr, err := readFrame(m1, MaxFrame)
			if err != nil {
				m2.Close()
				close(done)
				return
			}
			writeFrame(m2, fr)
			if i >= 2 { // after M1, M3
				captured = append(captured, fr)
				if len(captured) == 1 {
					writeFrame(m2, fr) // replay
				}
			}
			i++
		}
	}()
	go func() { // B->A plain forward
		for {
			fr, err := readFrame(m2, MaxFrame)
			if err != nil {
				m1.Close()
				return
			}
			writeFrame(m1, fr)
		}
	}()
	var cb *Conn
	ch := make(chan error, 1)
	go func() { var err error; cb, err = Server(c2, b, Options{}); ch <- err }()
	ca, err := Client(c1, a, Options{AllowUnpinned: true})
	if err != nil || <-ch != nil {
		t.Fatal("handshake failed", err)
	}
	go ca.WriteRecord([]byte("pay 1"))
	if r, err := cb.ReadRecord(); err != nil || string(r) != "pay 1" {
		t.Fatal("first record", err)
	}
	if _, err := cb.ReadRecord(); err == nil {
		t.Fatal("replayed record accepted")
	}
}

func TestBadMagic(t *testing.T) {
	c1, c2 := net.Pipe()
	go writeFrame(c1, []byte("GET / HTTP/1.1\r\n"))
	if _, err := Server(c2, mkSession(t, 2), Options{}); err == nil {
		t.Fatal("accepted non-SRN connection")
	}
}

func TestRenewalAbsoluteExpiryWithoutTimer(t *testing.T) {
	a, b := mkSession(t, 3), mkSession(t, 4)
	id := b.ID()
	client, server, e1, e2 := pair(t, a, b, &id)
	if e1 != nil || e2 != nil {
		t.Fatal(e1, e2)
	}
	defer client.Close()
	defer server.Close()
	server.expiry.Stop()
	go client.WriteRecord([]byte("buffered bytes"))
	if _, err := server.Read(make([]byte, 1)); err != nil {
		t.Fatal(err)
	}
	server.expires = time.Now().Add(-time.Second)
	if _, err := server.Read(make([]byte, 1)); err == nil {
		t.Fatal("expired buffered stream returned bytes")
	}
	if _, err := server.ReadRecord(); err == nil {
		t.Fatal("read accepted after absolute expiry")
	}
	if err := server.WriteRecord([]byte("late")); err == nil {
		t.Fatal("write accepted after absolute expiry")
	}
}
