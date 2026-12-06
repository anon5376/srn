//go:build darwin || linux

package transport

import (
	"bytes"
	"crypto/hmac"
	"crypto/mlkem"
	"crypto/rand"
	"io"
	"iter"
	"syscall"
	"testing"
	"time"

	"srn/internal/ident"
	"srn/internal/pqc"
)

// Process CPU includes user and kernel time. Only one protocol role runs at a
// time in this harness. Run with -cpu=1 for reproducible stage attribution.
func a8CPU(b *testing.B) int64 {
	var usage syscall.Rusage
	if err := syscall.Getrusage(syscall.RUSAGE_SELF, &usage); err != nil {
		b.Fatal(err)
	}
	return usage.Utime.Nano() + usage.Stime.Nano()
}

// Writes accumulate in the peer's buffer. An empty read transfers control to
// the peer without timing any network wait or changing Client or Server.
type a8Stream struct {
	io.Writer
	in   *bytes.Buffer
	fill func() bool
}

func (s *a8Stream) Read(p []byte) (int, error) {
	if s.in.Len() == 0 && !s.fill() {
		return 0, io.EOF
	}
	return s.in.Read(p)
}

func (*a8Stream) Close() error { return nil }

type a8Sample struct {
	cpu   [4]int64
	frame [3]int
}

func a8Exchange(b *testing.B, initiator, responder *ident.Session, pin *ident.ID) a8Sample {
	var toClient, toServer bytes.Buffer
	var serverConn *Conn
	var serverErr error
	next, stop := iter.Pull(func(yield func(struct{}) bool) {
		wire := &a8Stream{Writer: &toClient, in: &toServer, fill: func() bool { return yield(struct{}{}) }}
		serverConn, serverErr = Server(wire, responder, Options{})
	})
	defer stop()

	var sample a8Sample
	var clock [5]int64
	wire := &a8Stream{Writer: &toServer, in: &toClient}
	wire.fill = func() bool {
		sample.frame[0] = toServer.Len()
		clock[1] = a8CPU(b)
		_, waitingForM3 := next()
		clock[2] = a8CPU(b)
		sample.frame[1] = toClient.Len()
		return waitingForM3
	}
	clock[0] = a8CPU(b)
	clientConn, err := Client(wire, initiator, Options{Expect: pin})
	clock[3] = a8CPU(b)
	if err != nil {
		b.Fatalf("client: %v (server: %v)", err, serverErr)
	}
	sample.frame[2] = toServer.Len()
	_, waiting := next()
	clock[4] = a8CPU(b)
	if serverErr != nil || waiting || serverConn == nil {
		b.Fatalf("server failed to complete: waiting=%v, error=%v", waiting, serverErr)
	}
	if clientConn.SID != serverConn.SID || clientConn.Peer.ID() != *pin || serverConn.Peer.ID() != initiator.ID() {
		b.Fatal("handshake endpoints disagree")
	}
	for i := range sample.cpu {
		sample.cpu[i] = clock[i+1] - clock[i]
	}
	return sample
}

func BenchmarkA8Handshake(b *testing.B) {
	session := func() *ident.Session {
		seed := make([]byte, 32)
		rand.Read(seed)
		root, err := ident.NewRoot(pqc.SigHybRoot, seed)
		if err != nil {
			b.Fatal(err)
		}
		s, err := ident.NewSession(root, time.Hour)
		if err != nil {
			b.Fatal(err)
		}
		return s
	}
	i, r := session(), session()
	pin := r.ID()
	var total [4]int64
	var frames [3]int
	for b.Loop() {
		sample := a8Exchange(b, i, r, &pin)
		frames = sample.frame
		for j, v := range sample.cpu {
			total[j] += v
		}
	}
	for j, label := range []string{"I-M1", "R-M2", "I-M3", "R-finish"} {
		b.ReportMetric(float64(total[j])/float64(b.N), label+"-cpu-ns/op")
	}
	for j, label := range []string{"M1", "M2", "M3"} {
		b.ReportMetric(float64(frames[j]), label+"-wire-B/op")
	}
}

// These are proposed admission primitives, timed as a batch to amortize the
// CPU-clock read. They do not include a listener, timers or admission queues.
func BenchmarkA8Admission(b *testing.B) {
	dk, err := mlkem.GenerateKey1024()
	if err != nil {
		b.Fatal(err)
	}
	hello := append([]byte("SRN/0.2\x00"), pqc.Encode([]byte("F1"), SuiteList, dk.EncapsulationKey().Bytes(), make([]byte, 32))...)
	var key, listener [32]byte
	var ip, socketNonce [16]byte
	rand.Read(key[:])
	var kid, difficulty [1]byte
	var expiry, solution [8]byte
	tag := func() []byte {
		h := pqc.H("A8/hello", hello)
		return mac(key[:], pqc.Encode([]byte("A8/cookie"), listener[:], ip[:], socketNonce[:], h[:], kid[:], expiry[:], difficulty[:]))
	}
	batch := func(b *testing.B, run func()) {
		b.ResetTimer()
		start := a8CPU(b)
		for j := 0; j < b.N; j++ {
			run()
		}
		elapsed := a8CPU(b) - start
		b.ReportMetric(float64(elapsed)/float64(b.N), "cpu-ns/op")
	}
	b.Run("Issue", func(b *testing.B) {
		batch(b, func() {
			rand.Read(socketNonce[:])
			_ = tag()
		})
	})
	cookie := tag()
	b.Run("Verify", func(b *testing.B) {
		batch(b, func() {
			if !hmac.Equal(cookie, tag()) {
				b.Fatal("valid cookie rejected")
			}
		})
	})
	b.Run("PuzzleHash", func(b *testing.B) {
		batch(b, func() { _ = pqc.H("A8/work", cookie, solution[:]) })
	})
}
