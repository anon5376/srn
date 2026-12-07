// Package netx provides SRN listeners/dialers (TCP + SRN transport only) and
// a JSON request/response RPC carried in SRN records.
package netx

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"sync"
	"time"

	"srn/internal/ident"
	"srn/internal/pqc"
	"srn/internal/transport"
)

// WireObserver is told the first bytes of every raw TCP connection (G7 evidence).
type WireObserver func(dir, remote string, first []byte)

// peekConn lets us record the first bytes seen on a raw socket without consuming them.
type peekConn struct {
	net.Conn
	r *bufio.Reader
}

func (p *peekConn) Read(b []byte) (int, error) { return p.r.Read(b) }

// DialBudget bounds TCP connect + SRN handshake for Dial.
var DialBudget = 20 * time.Second

// Dial opens TCP, records the first outbound bytes, runs the SRN handshake.
func Dial(addr string, me *ident.Session, expect *ident.ID, obs WireObserver) (*transport.Conn, error) {
	return DialTimeout(addr, me, expect, obs, DialBudget)
}

// DialTimeout is Dial with one deadline d covering TCP connect and the whole SRN
// handshake, so a peer that stalls mid-handshake cannot outlast the caller's
// budget (review R-H9).
func DialTimeout(addr string, me *ident.Session, expect *ident.ID, obs WireObserver, d time.Duration) (*transport.Conn, error) {
	return DialContext(context.Background(), addr, me, expect, obs, d)
}

// DialContext ties the handshake and the returned session to ctx. Closing
// the session detaches the cancellation callback.
func DialContext(ctx context.Context, addr string, me *ident.Session, expect *ident.ID, obs WireObserver, d time.Duration) (*transport.Conn, error) {
	deadline := time.Now().Add(d)
	c, err := (&net.Dialer{Timeout: min(d, 5*time.Second)}).DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, err
	}
	c.SetDeadline(deadline)
	w := &recWriter{Conn: c, obs: obs, dir: "out", remote: addr}
	w.stop = context.AfterFunc(ctx, func() { c.Close() })
	tc, err := transport.Client(w, me, transport.Options{Expect: expect})
	if err != nil {
		w.Close()
		return nil, err
	}
	c.SetDeadline(time.Time{})
	return tc, nil
}

type recWriter struct {
	stop func() bool
	net.Conn
	obs    WireObserver
	dir    string
	remote string
	once   sync.Once
}

func (r *recWriter) Close() error {
	if r.stop != nil {
		r.stop()
	}
	return r.Conn.Close()
}

func (r *recWriter) Write(b []byte) (int, error) {
	r.once.Do(func() {
		if r.obs != nil {
			n := min(len(b), 12)
			r.obs(r.dir, r.remote, append([]byte{}, b[:n]...))
		}
	})
	return r.Conn.Write(b)
}

// Serve accepts SRN connections and calls handle for each authenticated session.
// Limits protect listeners from connection floods (spec/security.md, DoS).
type Limits struct {
	MaxHandshakes    int           // concurrent handshakes in progress
	PerIPBurst       float64       // token-bucket burst of new connections per source IP
	PerIPPerSecond   float64       // refill rate
	HandshakeTime    time.Duration // deadline for the whole handshake
	MaxSessions      int           // established sessions per listener (0 = unlimited)
	MaxSessionsPerIP int
}

var DefaultLimits = Limits{MaxHandshakes: 64, PerIPBurst: 200, PerIPPerSecond: 20, HandshakeTime: 5 * time.Second,
	MaxSessions: 512, MaxSessionsPerIP: 64}

// Per-session RPC rate limit (token bucket).
var RPCBurst, RPCPerSecond = 100, 50.0

// IdleTimeout closes RPC sessions with no request for this long (review M7).
var IdleTimeout = 5 * time.Minute

// ServeStats counts rejections (tests and logs).
type ServeStats struct {
	mu                      sync.Mutex
	RateLimited, Saturated  int
	Accepted, HandshakeFail int
}

func (s *ServeStats) inc(f *int) { s.mu.Lock(); *f++; s.mu.Unlock() }

// Snapshot returns the counters.
func (s *ServeStats) Snapshot() (rate, sat, acc, fail int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.RateLimited, s.Saturated, s.Accepted, s.HandshakeFail
}

type bucket struct {
	tokens float64
	last   time.Time
}

// slotConn releases its listener session slot when closed, however the session
// ends: ServeRPC's own close, or a hijacked tunnel closing much later (R-H2).
type slotConn struct {
	*peekConn
	once    sync.Once
	release func()
}

func (s *slotConn) Close() error {
	err := s.peekConn.Close()
	s.once.Do(s.release)
	return err
}

// Serve accepts SRN connections and calls handle for each authenticated session.
func Serve(ln net.Listener, me *ident.Session, obs WireObserver, handle func(*transport.Conn)) {
	ServeLimited(ln, me, obs, handle, DefaultLimits, &ServeStats{})
}

// ServeLimited is Serve with explicit limits and counters.
func ServeLimited(ln net.Listener, me *ident.Session, obs WireObserver, handle func(*transport.Conn), lim Limits, st *ServeStats) {
	serveSessions(ln, func() (*ident.Session, func(*transport.Conn)) { return me, handle }, obs, lim, st)
}

// ServeSessions selects the identity and corresponding handler together for each handshake.
func ServeSessions(ln net.Listener, selectSession func() (*ident.Session, func(*transport.Conn)), obs WireObserver) {
	serveSessions(ln, selectSession, obs, DefaultLimits, &ServeStats{})
}

func serveSessions(ln net.Listener, selectSession func() (*ident.Session, func(*transport.Conn)), obs WireObserver, lim Limits, st *ServeStats) {
	sem := make(chan struct{}, lim.MaxHandshakes)
	var smu sync.Mutex
	sessions, perIP := 0, map[string]int{}
	var bmu sync.Mutex
	buckets := map[string]*bucket{}
	allow := func(ip string) bool {
		bmu.Lock()
		defer bmu.Unlock()
		now := time.Now()
		b, ok := buckets[ip]
		if !ok {
			if len(buckets) > 100000 {
				buckets = map[string]*bucket{}
			}
			b = &bucket{tokens: lim.PerIPBurst, last: now}
			buckets[ip] = b
		}
		b.tokens = min(lim.PerIPBurst, b.tokens+now.Sub(b.last).Seconds()*lim.PerIPPerSecond)
		b.last = now
		if b.tokens < 1 {
			return false
		}
		b.tokens--
		return true
	}
	for {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		ip, _, _ := net.SplitHostPort(c.RemoteAddr().String())
		if !allow(ip) {
			st.inc(&st.RateLimited)
			c.Close()
			continue
		}
		select {
		case sem <- struct{}{}:
		default:
			st.inc(&st.Saturated)
			c.Close()
			continue
		}
		go func() {
			br := bufio.NewReader(c)
			c.SetDeadline(time.Now().Add(lim.HandshakeTime))
			first, _ := br.Peek(12)
			if obs != nil {
				obs("in", c.RemoteAddr().String(), append([]byte{}, first...))
			}
			// The session slot is held until the connection is closed, not until
			// handle returns: hijacked tunnels outlive handle (review R-H2).
			// The expiry timer can close the socket between authentication and
			// admission. Protect both transitions with the slot counter lock.
			admitted, closed := false, false
			pc := &slotConn{peekConn: &peekConn{c, br}, release: func() {
				smu.Lock()
				defer smu.Unlock()
				closed = true
				if admitted {
					sessions--
					perIP[ip]--
					if perIP[ip] == 0 {
						delete(perIP, ip)
					}
				}
			}}

			me, handle := selectSession()
			tc, err := transport.Server(pc, me, transport.Options{})
			<-sem
			if err != nil {
				st.inc(&st.HandshakeFail)
				c.Close()
				return
			}
			smu.Lock()
			if closed || (lim.MaxSessions > 0 && sessions >= lim.MaxSessions) || (lim.MaxSessionsPerIP > 0 && perIP[ip] >= lim.MaxSessionsPerIP) {
				smu.Unlock()
				st.inc(&st.Saturated)
				tc.Close()
				return
			}
			admitted = true
			sessions++
			perIP[ip]++
			smu.Unlock()
			st.inc(&st.Accepted)
			c.SetDeadline(time.Time{})
			handle(tc)
		}()
	}
}

// IsSRNMagic reports whether the first bytes are an SRN frame header + magic.
func IsSRNMagic(first []byte) bool {
	return len(first) >= 12 && bytes.Equal(first[4:12], transport.Magic)
}

// ---------- RPC ----------

type Msg struct {
	ID    uint64          `json:"id"`
	Op    string          `json:"op"`
	Body  json.RawMessage `json:"body,omitempty"`
	Error string          `json:"error,omitempty"`
}

// RemoteError is an error string returned by the peer's handler; the session is still usable.
type RemoteError struct{ Msg string }

func (e *RemoteError) Error() string { return e.Msg }

// Client is a synchronous RPC client over one SRN session.
type Client struct {
	C *transport.Conn
	// Redial, if set, replaces a dead session (peer idle timeout, reset) and the call
	// is retried once. Only for idempotent services such as chain.* (submit is
	// idempotent while the tx is pending).
	Redial func() (*transport.Conn, error)
	// Timeout, if positive, bounds a whole Call: waiting behind other calls on
	// this client, the request write, the reply read and any redial with its
	// retry. A call that runs out of time closes the session, so a silent peer
	// cannot hold the client past the caller's deadline (A7 Medium 2).
	Timeout time.Duration
	// MaxResponse, if positive, caps one reply line below MaxLine, so a reply
	// is refused before it is decoded (A9-M6: a 32 KiB names proof must not
	// cost a 16 MiB read and decode).
	MaxResponse int
	once        sync.Once
	lock        chan struct{} // one call at a time; a channel so waiting can time out
	id          uint64
	closed      bool // set by Close under lock
}

// ErrClientClosed is returned by a Call on a client after Close.
var ErrClientClosed = errors.New("rpc: client closed")

// Close waits for the call in flight (bounded by Timeout when set), then
// closes the session; later calls fail with ErrClientClosed and never redial.
// Unlike closing C directly it never cuts a call short or races a redial
// swapping C (A9-L1).
func (c *Client) Close() {
	var deadline time.Time
	if c.Timeout > 0 {
		deadline = time.Now().Add(c.Timeout)
	}
	if !c.acquire(deadline) {
		c.C.Close() // the call in flight overran its own deadline
		return
	}
	defer func() { <-c.lock }()
	c.closed = true
	c.C.Close()
}

// ErrCallTimeout is returned when a Call exceeds Client.Timeout.
var ErrCallTimeout = errors.New("rpc: call timeout")

// CallTimeout is Call with a deadline; on timeout the session is closed (review H6).
// Do not use CallTimeout on a client with Redial: the timeout closes c.C while
// Call may be swapping it in a redial.
func (c *Client) CallTimeout(op string, req, resp any, d time.Duration) error {
	done := make(chan error, 1)
	go func() { done <- c.Call(op, req, resp) }()
	select {
	case err := <-done:
		return err
	case <-time.After(d):
		c.C.Close()
		return errors.New("rpc: timeout")
	}
}

func (c *Client) Call(op string, req, resp any) error {
	return c.CallWithin(op, req, resp, 0)
}

// CallWithin is Call with its deadline shortened to d when d is positive and
// below Timeout, so a caller with its own deadline never overruns it by a
// whole Timeout.
func (c *Client) CallWithin(op string, req, resp any, d time.Duration) error {
	t := c.Timeout
	if d > 0 && (t <= 0 || d < t) {
		t = d
	}
	var deadline time.Time
	if t > 0 {
		deadline = time.Now().Add(t)
	}
	if !c.acquire(deadline) {
		return ErrCallTimeout
	}
	defer func() { <-c.lock }()
	if c.closed {
		return ErrClientClosed
	}
	err := c.callBy(op, req, resp, deadline)
	var re *RemoteError
	if err != nil && c.Redial != nil && !errors.As(err, &re) {
		tc, derr := c.redialBy(deadline)
		if derr != nil {
			return err
		}
		c.C.Close()
		c.C = tc
		err = c.callBy(op, req, resp, deadline)
	}
	return err
}

// acquire takes the client lock, giving up at deadline (zero: wait forever).
func (c *Client) acquire(deadline time.Time) bool {
	c.once.Do(func() { c.lock = make(chan struct{}, 1) })
	if deadline.IsZero() {
		c.lock <- struct{}{}
		return true
	}
	t := time.NewTimer(time.Until(deadline))
	defer t.Stop()
	select {
	case c.lock <- struct{}{}:
		return true
	case <-t.C:
		return false
	}
}

// callBy is call under the socket deadline. A transport error under a deadline
// may leave half a reply unread, so the session is closed.
func (c *Client) callBy(op string, req, resp any, deadline time.Time) error {
	if deadline.IsZero() {
		return c.call(op, req, resp)
	}
	if !time.Now().Before(deadline) {
		return ErrCallTimeout
	}
	c.C.SetDeadline(deadline)
	err := c.call(op, req, resp)
	var re *RemoteError
	if err != nil && !errors.As(err, &re) {
		c.C.Close()
		if errors.Is(err, os.ErrDeadlineExceeded) {
			err = ErrCallTimeout
		}
		return err
	}
	c.C.SetDeadline(time.Time{})
	return err
}

// redialBy runs Redial, abandoning it at deadline (a late session is closed).
func (c *Client) redialBy(deadline time.Time) (*transport.Conn, error) {
	if deadline.IsZero() {
		return c.Redial()
	}
	left := time.Until(deadline)
	if left <= 0 {
		return nil, ErrCallTimeout
	}
	type res struct {
		tc  *transport.Conn
		err error
	}
	ch := make(chan res, 1)
	go func() { tc, err := c.Redial(); ch <- res{tc, err} }()
	t := time.NewTimer(left)
	defer t.Stop()
	select {
	case r := <-ch:
		return r.tc, r.err
	case <-t.C:
		go func() {
			if r := <-ch; r.tc != nil {
				r.tc.Close()
			}
		}()
		return nil, ErrCallTimeout
	}
}

func (c *Client) call(op string, req, resp any) error {
	c.id++
	b, _ := json.Marshal(req)
	m, _ := json.Marshal(Msg{ID: c.id, Op: op, Body: b})
	if _, err := c.C.Write(append(m, '\n')); err != nil {
		return err
	}
	max := MaxLine
	if c.MaxResponse > 0 && c.MaxResponse < max {
		max = c.MaxResponse
	}
	line, err := readLineCap(c.C, max, max, nil)
	if err != nil {
		if errors.Is(err, errLineTooLong) {
			c.C.Close() // the rest of the reply is still unread: the session is unusable
		}
		return err
	}
	var r Msg
	if err := json.Unmarshal(line, &r); err != nil {
		return err
	}
	if r.Error != "" {
		return &RemoteError{r.Error}
	}
	if resp != nil {
		return json.Unmarshal(r.Body, resp)
	}
	return nil
}

// MaxLine caps one RPC line; MaxThrottledLine caps a request on a session that
// is over its RPC rate.
const (
	MaxLine          = 16 << 20
	MaxThrottledLine = 64 << 10
)

var errLineTooLong = errors.New("rpc: line too long")

// readLineCap reads one line of at most soft bytes; past soft it asks extend
// once whether the line may grow to hard.
func readLineCap(c *transport.Conn, soft, hard int, extend func() bool) ([]byte, error) {
	var buf []byte
	one := make([]byte, 1)
	for {
		// records are small JSON lines; read byte-wise through the buffered record reader
		n, err := c.Read(one)
		if err != nil {
			return nil, err
		}
		if n == 1 {
			if one[0] == '\n' {
				return buf, nil
			}
			buf = append(buf, one[0])
			if len(buf) > soft {
				if soft >= hard || extend == nil || !extend() {
					return nil, errLineTooLong
				}
				soft = hard
			}
		}
	}
}

// Handler maps an op to a function of the raw body.
type Handler func(peer *ident.SessionCert, op string, body json.RawMessage) (any, error)

// ErrDropSession, returned by a handler, sends the error and closes the session.
var ErrDropSession = errors.New("session dropped: protocol violation")

// Hijack, returned by a handler, sends Reply and hands the raw session to Take.
// Take is always called exactly once: if Reply cannot be delivered, Take gets the
// already-closed session, so state reserved before returning Hijack is released
// on Take's normal teardown path (review R-H2). The session keeps its listener
// slot until Take's owner closes it.
type Hijack struct {
	Reply any
	Take  func(*transport.Conn)
}

// AfterReply runs Written after the reply was successfully written to the transport.
type AfterReply struct {
	Reply   any
	Written func()
	// Record an admitted operation even when its acknowledgement is lost.
	OnWriteError func()
}

// safeCall runs a handler; a panic becomes ErrDropSession (logged), never a process crash.
func safeCall(h Handler, c *transport.Conn, op string, body json.RawMessage) (out any, err error) {
	defer func() {
		if r := recover(); r != nil {
			out, err = nil, ErrDropSession
			fmt.Fprintf(os.Stderr, "netx: handler panic in %s: %v\n", op, r)
		}
	}()
	if err := c.CheckExpiry(); err != nil {
		return nil, ErrDropSession
	}
	return h(c.Peer, op, body)
}

// ServeRPC reads requests on c until EOF.
func ServeRPC(c *transport.Conn, h Handler) {
	hijacked := false
	defer func() {
		if !hijacked {
			c.Close()
		}
	}()
	tokens, last := float64(RPCBurst), time.Now()
	refill := func() {
		now := time.Now()
		tokens = min(float64(RPCBurst), tokens+now.Sub(last).Seconds()*RPCPerSecond)
		last = now
	}
	for {
		// Per-session throttle (review M7), decided when the request arrives.
		// A session that is out of tokens may only send MaxThrottledLine bytes
		// unless it has earned a token by the time the line grows past that, so a
		// rate-limited peer cannot make us read and parse 16 MiB per rejected
		// frame (review R-M8).
		soft := MaxLine
		if refill(); tokens < 1 {
			soft = MaxThrottledLine
		}
		c.SetReadDeadline(time.Now().Add(IdleTimeout))
		line, err := readLineCap(c, soft, MaxLine, func() bool { refill(); return tokens >= 1 })
		if err != nil {
			return
		}
		var m Msg
		if err := json.Unmarshal(line, &m); err != nil {
			return
		}
		refill()
		var out any
		if tokens < 1 {
			err = errors.New("rpc: rate limited")
		} else {
			tokens--
			out, err = safeCall(h, c, m.Op, m.Body)
		}
		r := Msg{ID: m.ID, Op: m.Op}
		after, hasAfter := out.(AfterReply)
		if hasAfter {
			out = after.Reply
		}
		hj, isHijack := out.(Hijack)
		if err != nil {
			r.Error = err.Error()
		} else if isHijack {
			r.Body, _ = json.Marshal(hj.Reply)
		} else {
			r.Body, _ = json.Marshal(out)
		}
		b, _ := json.Marshal(r)
		if _, werr := c.Write(append(b, '\n')); werr != nil {
			if hasAfter && after.OnWriteError != nil {
				after.OnWriteError()
			}
			if err == nil && isHijack {
				hijacked = true
				c.Close()
				hj.Take(c) // release what the handler reserved (review R-H2)
			}
			return
		}
		if hasAfter {
			after.Written()
		}
		if errors.Is(err, ErrDropSession) {
			return
		}
		if err == nil && isHijack {
			hijacked = true
			c.SetReadDeadline(time.Time{}) // tunnels manage their own liveness
			hj.Take(c)                     // the connection now belongs to Take (tunnel mode)
			return
		}
	}
}

// Decode is a helper for handlers.
func Decode[T any](body json.RawMessage) (T, error) {
	var v T
	err := json.Unmarshal(body, &v)
	if err != nil {
		err = fmt.Errorf("rpc: bad body: %w", err)
	}
	return v, err
}

// Ensure pqc is linked for policy defaults used by callers.
var _ = pqc.DefaultPolicy
