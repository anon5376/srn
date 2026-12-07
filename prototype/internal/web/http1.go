package web

// Strict HTTP/1.1 message framing shared by Fetch, Server and Proxy. Every
// message that crosses a trust boundary is parsed here and re-serialized, never
// copied raw, so the two ends of a hop cannot disagree about where a message
// ends (request smuggling, response splitting, 1xx header forgery).

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"net/textproto"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	maxHead     = 64 << 10 // request line or status line plus headers
	maxBody     = 64 << 20 // bodies Fetch buffers, files Server reads
	maxInterim  = 8        // 1xx responses skipped before the final one
	remoteIdle  = 30 * time.Second
	bridgeIdle  = 60 * time.Second
	unlimitedRd = 1 << 62
)

var errMalformed = errors.New("web: malformed HTTP message")

// headReader reads heads with a size cap, then bodies without one.
type headReader struct {
	lr *io.LimitedReader
	br *bufio.Reader
}

func newHeadReader(r io.Reader) *headReader {
	lr := &io.LimitedReader{R: r, N: unlimitedRd}
	return &headReader{lr: lr, br: bufio.NewReader(lr)}
}

// readHead reads one start line and header block (at most maxHead new bytes)
// and rejects header names that are not RFC 9110 tokens, such as
// "Srn-Verified-Peer " with a trailing space, which net/textproto accepts.
func (r *headReader) readHead() (string, textproto.MIMEHeader, error) {
	r.lr.N = maxHead
	defer func() { r.lr.N = unlimitedRd }()
	line, h, err := readStrictHead(r.br)
	if err != nil {
		return "", nil, err
	}
	for k := range h {
		if !isToken(k) {
			return "", nil, fmt.Errorf("%w: header name %q", errMalformed, k)
		}
	}
	return line, h, nil
}

// readStrictHead reads a start line and header block in which every line
// ends in CRLF (a bare LF or a stray CR is malformed) and no header line
// starts with SP or HTAB (obs-fold, which RFC 9112 §5.2 says to reject):
// net/textproto accepts both, and hops that disagree about them can be made
// to see different headers (A9-M8). The checked block is then parsed by
// net/textproto, which still validates names and values. io.EOF means no
// byte arrived; a head cut short is io.ErrUnexpectedEOF.
func readStrictHead(br *bufio.Reader) (string, textproto.MIMEHeader, error) {
	var head []byte
	for n := 0; ; n++ {
		line, err := br.ReadBytes('\n')
		if err != nil {
			if errors.Is(err, io.EOF) {
				if n == 0 && len(line) == 0 {
					return "", nil, io.EOF
				}
				return "", nil, io.ErrUnexpectedEOF
			}
			return "", nil, err
		}
		body := line[:len(line)-1]
		if len(body) == 0 || body[len(body)-1] != '\r' {
			return "", nil, fmt.Errorf("%w: line not terminated by CRLF", errMalformed)
		}
		body = body[:len(body)-1]
		if bytes.IndexByte(body, '\r') >= 0 {
			return "", nil, fmt.Errorf("%w: bare CR in the message head", errMalformed)
		}
		if n > 0 && len(body) > 0 && (body[0] == ' ' || body[0] == '\t') {
			return "", nil, fmt.Errorf("%w: obsolete line folding", errMalformed)
		}
		head = append(head, line...)
		if n > 0 && len(body) == 0 {
			break
		}
		if n == 0 && len(body) == 0 {
			return "", nil, fmt.Errorf("%w: empty start line", errMalformed)
		}
	}
	tp := textproto.NewReader(bufio.NewReader(bytes.NewReader(head)))
	line, err := tp.ReadLine()
	if err != nil {
		return "", nil, fmt.Errorf("%w: %v", errMalformed, err)
	}
	h, err := tp.ReadMIMEHeader()
	if err != nil {
		return "", nil, fmt.Errorf("%w: %v", errMalformed, err)
	}
	return line, h, nil
}

// readResponse returns the final response head, skipping 1xx interim
// responses. 101 Switching Protocols is refused: nothing here tunnels.
func (r *headReader) readResponse() (string, int, textproto.MIMEHeader, error) {
	for i := 0; i <= maxInterim; i++ {
		line, h, err := r.readHead()
		if err != nil {
			return "", 0, nil, err
		}
		code, ok := parseStatus(line)
		if !ok {
			return "", 0, nil, fmt.Errorf("%w: status line %q", errMalformed, line)
		}
		if code == 101 {
			return "", 0, nil, fmt.Errorf("%w: protocol upgrade refused", errMalformed)
		}
		if code >= 200 {
			return line, code, h, nil
		}
	}
	return "", 0, nil, fmt.Errorf("%w: too many 1xx responses", errMalformed)
}

func isToken(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.IndexByte("!#$%&'*+-.^_`|~", c) >= 0 {
			continue
		}
		return false
	}
	return true
}

// visibleASCII reports whether s is non-empty and has only bytes 0x21-0x7e: no
// spaces, CR, LF or other control characters, and no raw non-ASCII.
func visibleASCII(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] <= 0x20 || s[i] >= 0x7f {
			return false
		}
	}
	return true
}

// validTarget: an origin-form request target ("/path?query").
func validTarget(s string) bool { return strings.HasPrefix(s, "/") && visibleASCII(s) }

// validHostHeader: a host[:port] value with only DNS, IP-literal and port characters.
func validHostHeader(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.IndexByte(".-:[]", c) >= 0 {
			continue
		}
		return false
	}
	return true
}

// parseRequestLine accepts "METHOD /target HTTP/1.x" and the absolute form a
// proxy receives; it returns ok=false for anything else.
func parseRequestLine(line string) (method, target, proto string, ok bool) {
	parts := strings.Split(line, " ")
	if len(parts) != 3 {
		return "", "", "", false
	}
	method, target, proto = parts[0], parts[1], parts[2]
	if !isToken(method) || !visibleASCII(target) || (proto != "HTTP/1.1" && proto != "HTTP/1.0") {
		return "", "", "", false
	}
	return method, target, proto, true
}

// parseStatus accepts "HTTP/1.x NNN[ reason]".
func parseStatus(line string) (int, bool) {
	if !strings.HasPrefix(line, "HTTP/1.1 ") && !strings.HasPrefix(line, "HTTP/1.0 ") {
		return 0, false
	}
	rest := line[len("HTTP/1.1 "):]
	if len(rest) < 3 || (len(rest) > 3 && rest[3] != ' ') {
		return 0, false
	}
	code := 0
	for i := 0; i < 3; i++ {
		if rest[i] < '0' || rest[i] > '9' {
			return 0, false
		}
		code = code*10 + int(rest[i]-'0')
	}
	if code < 100 || code > 599 {
		return 0, false
	}
	for i := 4; i < len(rest); i++ {
		if c := rest[i]; (c < 0x20 && c != '\t') || c == 0x7f {
			return 0, false
		}
	}
	return code, true
}

// contentLength returns the declared length, or -1 if there is none. Any
// non-digit value, or two values that differ, is an error.
func contentLength(h textproto.MIMEHeader) (int64, error) {
	vs, ok := h["Content-Length"]
	if !ok {
		return -1, nil
	}
	n := int64(-1)
	for _, v := range vs {
		v = strings.Trim(v, " \t")
		if v == "" || len(v) > 18 || strings.TrimLeft(v, "0123456789") != "" {
			return 0, fmt.Errorf("%w: Content-Length %q", errMalformed, v)
		}
		x, err := strconv.ParseInt(v, 10, 64)
		if err != nil || (n >= 0 && x != n) {
			return 0, fmt.Errorf("%w: Content-Length %q", errMalformed, vs)
		}
		n = x
	}
	return n, nil
}

// requestBodyLen: requests carry no body or a Content-Length body. Chunked
// request bodies are refused (501) rather than half-supported.
func requestBodyLen(h textproto.MIMEHeader) (int64, int, error) {
	if _, ok := h["Transfer-Encoding"]; ok {
		return 0, 501, errors.New("web: Transfer-Encoding request bodies are not supported")
	}
	n, err := contentLength(h)
	if err != nil {
		return 0, 400, err
	}
	if n < 0 {
		n = 0
	}
	return n, 0, nil
}

// framing says how a response body is delimited.
type framing struct {
	body    bool  // false for HEAD, 1xx, 204, 304
	chunked bool  // Transfer-Encoding: chunked
	length  int64 // Content-Length, or -1 (then: chunked, or until EOF)
}

func responseFraming(method string, code int, h textproto.MIMEHeader) (framing, error) {
	n, err := contentLength(h)
	if err != nil {
		return framing{}, err
	}
	f := framing{body: method != "HEAD" && code >= 200 && code != 204 && code != 304, length: n}
	if te, ok := h["Transfer-Encoding"]; ok {
		if n >= 0 {
			return framing{}, fmt.Errorf("%w: both Content-Length and Transfer-Encoding", errMalformed)
		}
		if len(te) != 1 || !strings.EqualFold(strings.Trim(te[0], " \t"), "chunked") {
			return framing{}, fmt.Errorf("%w: Transfer-Encoding %q", errMalformed, te)
		}
		f.chunked = true
	}
	return f, nil
}

// copyChunked decodes a chunked body from br into w, at most max bytes, and
// consumes the trailer section.
func copyChunked(w io.Writer, br *bufio.Reader, max int64) (int64, error) {
	var total int64
	for {
		line, err := readCRLF(br)
		if err != nil {
			return total, err
		}
		sz, _, _ := strings.Cut(line, ";") // chunk extensions are ignored
		sz = strings.TrimRight(sz, " \t")
		if sz == "" || len(sz) > 15 || strings.TrimLeft(sz, "0123456789abcdefABCDEF") != "" {
			return total, fmt.Errorf("%w: chunk size %q", errMalformed, line)
		}
		n, _ := strconv.ParseInt(sz, 16, 64)
		if n == 0 {
			for i := 0; ; i++ { // trailers: read and drop
				t, err := readCRLF(br)
				if err != nil {
					return total, err
				}
				if t == "" {
					return total, nil
				}
				if i > 64 {
					return total, fmt.Errorf("%w: too many trailers", errMalformed)
				}
			}
		}
		if total+n > max {
			return total, ErrBodyTooLarge
		}
		k, err := io.CopyN(w, br, n)
		total += k
		if err != nil {
			return total, unexpected(err)
		}
		if crlf, err := readCRLF(br); err != nil || crlf != "" {
			return total, fmt.Errorf("%w: missing CRLF after chunk", errMalformed)
		}
	}
}

// readCRLF reads one CRLF-terminated line of at most the reader's buffer size.
func readCRLF(br *bufio.Reader) (string, error) {
	b, err := br.ReadSlice('\n')
	if err != nil {
		return "", unexpected(err)
	}
	if len(b) < 2 || b[len(b)-2] != '\r' {
		return "", fmt.Errorf("%w: bare LF", errMalformed)
	}
	return string(b[:len(b)-2]), nil
}

func unexpected(err error) error {
	if err == io.EOF {
		return io.ErrUnexpectedEOF
	}
	return err
}

// chunkWriter re-encodes each Write as one chunk.
type chunkWriter struct{ w io.Writer }

func (c chunkWriter) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	buf := make([]byte, 0, len(p)+20)
	buf = strconv.AppendInt(buf, int64(len(p)), 16)
	buf = append(buf, '\r', '\n')
	buf = append(buf, p...)
	buf = append(buf, '\r', '\n')
	if _, err := c.w.Write(buf); err != nil {
		return 0, err
	}
	return len(p), nil
}

// hopByHop reports whether a header applies only to one connection and so is
// never forwarded (RFC 9110 7.6.1), including names listed in Connection.
func hopByHop(h textproto.MIMEHeader) func(string) bool {
	listed := map[string]bool{}
	for _, v := range h["Connection"] {
		for _, k := range strings.Split(v, ",") {
			listed[textproto.CanonicalMIMEHeaderKey(strings.TrimSpace(k))] = true
		}
	}
	return func(k string) bool {
		switch k {
		case "Connection", "Keep-Alive", "Proxy-Connection", "Transfer-Encoding", "Te", "Trailer",
			"Upgrade", "Proxy-Authenticate", "Proxy-Authorization", "Content-Length":
			return true
		}
		return listed[k]
	}
}

func writeHeaders(b *strings.Builder, h textproto.MIMEHeader, drop func(string) bool) {
	for k, vs := range h {
		if drop(k) {
			continue
		}
		for _, v := range vs {
			fmt.Fprintf(b, "%s: %s\r\n", k, v)
		}
	}
}

// relayResponse re-serializes a parsed response onto w: hop-by-hop headers and
// anything drop selects are removed, extra (complete "K: v\r\n" lines) is
// added, framing is re-declared, and the connection is marked to close.
func relayResponse(w io.Writer, br *bufio.Reader, status string, h textproto.MIMEHeader, f framing, drop func(string) bool, extra string) error {
	if _, err := io.WriteString(w, relayHead(status, h, f, drop, extra)); err != nil {
		return err
	}
	switch {
	case !f.body:
		return nil
	case f.chunked:
		if _, err := copyChunked(chunkWriter{w}, br, unlimitedRd); err != nil {
			return err // no terminating chunk: the receiver sees a truncated body
		}
		_, err := io.WriteString(w, "0\r\n\r\n")
		return err
	case f.length >= 0:
		_, err := io.CopyN(w, br, f.length)
		return unexpected(err)
	default:
		_, err := io.Copy(w, br) // delimited by close
		return err
	}
}

// relayHead is the re-serialized head relayResponse sends.
func relayHead(status string, h textproto.MIMEHeader, f framing, drop func(string) bool, extra string) string {
	hop := hopByHop(h)
	var b strings.Builder
	b.WriteString("HTTP/1.1" + status[len("HTTP/1.x"):] + "\r\n") // our hop speaks 1.1 (chunked may be added)
	writeHeaders(&b, h, func(k string) bool { return hop(k) || drop(k) })
	if f.chunked {
		b.WriteString("Transfer-Encoding: chunked\r\n")
	} else if f.length >= 0 {
		fmt.Fprintf(&b, "Content-Length: %d\r\n", f.length)
	}
	b.WriteString(extra)
	b.WriteString("Connection: close\r\n\r\n")
	return b.String()
}

// ---------------- deadlines ----------------

type readDeadliner interface {
	io.Reader
	SetReadDeadline(time.Time) error
}

// idleReader fails a read that waits longer than d for data.
type idleReader struct {
	c readDeadliner
	d time.Duration
}

func (r idleReader) Read(p []byte) (int, error) {
	r.c.SetReadDeadline(time.Now().Add(r.d))
	return r.c.Read(p)
}

// idleWriter closes the connection if one write blocks longer than d (a peer
// that stops reading). It works on streams without write deadlines. Stop ends
// it: a write still running in another goroutine (a body copy) can no longer
// re-arm the timer, and later writes fail (A9-L2).
type idleWriter struct {
	w       io.Writer
	d       time.Duration
	mu      sync.Mutex
	t       *time.Timer
	stopped bool
}

var errWriterStopped = errors.New("web: writer stopped")

func newIdleWriter(w io.WriteCloser, d time.Duration) *idleWriter {
	t := time.AfterFunc(time.Hour, func() { w.Close() })
	t.Stop()
	return &idleWriter{w: w, d: d, t: t}
}

func (w *idleWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	if w.stopped {
		w.mu.Unlock()
		return 0, errWriterStopped
	}
	w.t.Reset(w.d)
	w.mu.Unlock()
	n, err := w.w.Write(p)
	w.mu.Lock()
	if !w.stopped {
		w.t.Stop()
	}
	w.mu.Unlock()
	return n, err
}

// Stop disarms the timer for good.
func (w *idleWriter) Stop() {
	w.mu.Lock()
	w.stopped = true
	w.t.Stop()
	w.mu.Unlock()
}

// ---------------- endpoint policy ----------------

var nonPublic = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"), // carrier-grade NAT, VPN overlays
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("64:ff9b::/96"), // NAT64 maps onto IPv4, including private ranges
	netip.MustParsePrefix("64:ff9b:1::/48"),
	netip.MustParsePrefix("100::/64"),
	netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("2002::/16"), // 6to4 embeds an IPv4 address
}

func isPublic(a netip.Addr) bool {
	a = a.Unmap()
	if !a.IsValid() || a.IsUnspecified() || a.IsLoopback() || a.IsPrivate() || a.IsLinkLocalUnicast() ||
		a.IsLinkLocalMulticast() || a.IsInterfaceLocalMulticast() || a.IsMulticast() {
		return false
	}
	for _, p := range nonPublic {
		if p.Contains(a) {
			return false
		}
	}
	return true
}

// publicEndpoint resolves host:port and returns ip:port if every address the
// name resolves to is public. Dialing the checked IP, not the name, keeps a
// second DNS answer (rebinding) from reaching a private address.
func publicEndpoint(ep string) (string, error) {
	return PublicEndpointContext(context.Background(), ep)
}

var errNonPublicAddress = errors.New("non-public address")

// PublicEndpointContext applies the public-address policy with cancellable DNS.
func PublicEndpointContext(ctx context.Context, ep string) (string, error) {
	host, port, err := net.SplitHostPort(ep)
	if err != nil {
		return "", err
	}
	var addrs []netip.Addr
	if a, err := netip.ParseAddr(host); err == nil {
		addrs = []netip.Addr{a}
	} else {
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		if addrs, err = net.DefaultResolver.LookupNetIP(ctx, "ip", host); err != nil {
			return "", err
		}
	}
	if len(addrs) == 0 {
		return "", errors.New("no address")
	}
	for _, a := range addrs {
		if !isPublic(a) {
			return "", fmt.Errorf("%w %s", errNonPublicAddress, a)
		}
	}
	return net.JoinHostPort(addrs[0].Unmap().String(), port), nil
}

// PublicEndpoint is publicEndpoint for other packages (the crawler's DHT
// dial filter): host:port to a checked public ip:port, or an error.
func PublicEndpoint(ep string) (string, error) { return publicEndpoint(ep) }

// ---------------- request heads for other servers ----------------

// ErrMalformed wraps every framing error this file reports.
var ErrMalformed = errMalformed

// ErrHeadTooLarge: a request head did not fit the caller's cap.
var ErrHeadTooLarge = errors.New("web: request head too large")

// ReadRequestHead reads one request head of at most max bytes with the same
// rules as the bridge: RFC 9110 token header names, a "METHOD /target
// HTTP/1.x" line, and only the origin form ("/path?query"), so a proxy-style
// absolute target is refused. It returns the method, target and headers; the
// caller can use ReadRequestHeadWithBody to consume a framed body.
func ReadRequestHead(r io.Reader, max int64) (method, target string, h textproto.MIMEHeader, err error) {
	method, target, h, _, err = ReadRequestHeadWithBody(r, max)
	return
}

// ReadRequestHeadWithBody preserves any body bytes buffered while reading the
// capped head. Callers must validate framing and bound their body read.
func ReadRequestHeadWithBody(r io.Reader, max int64) (method, target string, h textproto.MIMEHeader, body io.Reader, err error) {
	lr := &io.LimitedReader{R: r, N: max}
	br := bufio.NewReader(lr)
	line, h, err := readStrictHead(br)
	if err != nil {
		if lr.N <= 0 && !errors.Is(err, errMalformed) {
			return "", "", nil, nil, ErrHeadTooLarge
		}
		return "", "", nil, nil, err
	}
	for k := range h {
		if !isToken(k) {
			return "", "", nil, nil, fmt.Errorf("%w: header name %q", errMalformed, k)
		}
	}
	method, target, _, ok := parseRequestLine(line)
	if !ok || !validTarget(target) {
		return "", "", nil, nil, fmt.Errorf("%w: request line %q", errMalformed, line)
	}
	lr.N = unlimitedRd
	return method, target, h, br, nil
}

// RequestBodyLen reports the declared request body length (0 if none), or an
// HTTP status and error for chunked or malformed framing.
func RequestBodyLen(h textproto.MIMEHeader) (int64, int, error) { return requestBodyLen(h) }
