package web

// Agent-readable pages on the server side (spec §5b.1): content negotiation
// (HTML for browsers, Markdown or plain text for agents), the generated
// /.well-known/agent.json manifest, the session certificate at CertPath, and
// the Srn-Content-Sig signature on every response. The converter, manifest
// builder and signature format live in markdown.go, manifest.go and
// contentsig.go.

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/textproto"
	"net/url"
	"os"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"srn/internal/ident"
)

const (
	ctMarkdown = "text/markdown; charset=utf-8"
	ctText     = "text/plain; charset=utf-8"
	ctJSON     = "application/json"
	ctCert     = "application/srn-session-cert"

	// ManifestPath is the generated site manifest (manifest.go).
	ManifestPath = "/.well-known/agent.json"
	// HdrContentUnsigned marks an upstream response relayed without a
	// signature because it is streamed (no Content-Length, too large, an event
	// stream, or a HEAD whose body the server never sees).
	HdrContentUnsigned = "Srn-Content-Unsigned"

	maxSigned   = 8 << 20         // upstream bodies buffered to be signed
	spillAfter  = 2 * time.Second // an upstream body still open after this is streamed unsigned
	manifestTTL = 10 * time.Second
)

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}

// requestPath is the path of an origin-form target ("" if it does not parse).
func requestPath(target string) string {
	u, err := url.ParseRequestURI(target)
	if err != nil {
		return ""
	}
	return u.Path
}

// visibleHeaderValue: printable ASCII, spaces and tabs; never CR or LF.
func visibleHeaderValue(s string) bool {
	for i := 0; i < len(s); i++ {
		if c := s[i]; (c < 0x20 && c != '\t') || c >= 0x7f {
			return false
		}
	}
	return true
}

// hostID is the id this server signs and builds absolute links with.
func (s *Server) hostID() ident.ID {
	if s.Sess != nil {
		return s.Sess.ID()
	}
	id, _ := ParseHostID(s.HostName)
	return id
}

// sigHeaders returns the Srn-Content-Sig and Srn-Content-Cert lines for one
// response, or "" without a session.
func (s *Server) sigHeaders(target string, code int, ctype string, body []byte) string {
	if s.Sess == nil || target == "" { // no request target to bind (unparsable request, upstream down before reading)
		return ""
	}
	sig, err := SignContent(s.Sess, target, code, ctype, body, time.Now())
	if err != nil {
		s.log("web_sign_error", map[string]any{"error": err.Error()})
		return ""
	}
	return HdrContentSig + ": " + sig + "\r\n" + HdrContentCert + ": " + CertHeader(s.Sess.Cert) + "\r\n"
}

// local answers a request in process: the certificate, the app, or a file.
func (s *Server) local(r *Request) *Reply {
	if s.Sess != nil && requestPath(r.Target) == CertPath {
		return &Reply{Code: 200, ContentType: ctCert, Body: s.Sess.Cert.Encode()}
	}
	if s.App != nil {
		if rp := s.App(r); rp != nil && statusText[rp.Code] != "" {
			return rp
		}
		return &Reply{Code: 500, ContentType: ctText, Body: []byte("internal error\n")}
	}
	return s.dirReply(r)
}

// dirReply serves the site directory with content negotiation. An HTML page
// asked for as Markdown is answered, in order, by its .md twin (page.md next
// to page.html) or by converting the HTML; as plain text by its .txt twin, its
// .md twin stripped of Markdown, or the HTML converted to text.
func (s *Server) dirReply(r *Request) *Reply {
	u, err := url.ParseRequestURI(r.Target)
	if err != nil {
		return &Reply{Code: 400, ContentType: ctText, Body: []byte("bad request\n")}
	}
	if u.Path == ManifestPath {
		b, err := s.manifest()
		if err != nil {
			s.log("web_manifest_error", map[string]any{"error": err.Error()})
			return &Reply{Code: 500, ContentType: ctText, Body: []byte("manifest unavailable\n")}
		}
		return &Reply{Code: 200, ContentType: ctJSON, Body: b}
	}
	body, ctype, code, rel := s.fileRel(r.Target)
	if code != 200 {
		return &Reply{Code: code, ContentType: ctype, Body: body}
	}
	ext := strings.ToLower(path.Ext(rel))
	isHTML := ext == ".html" || ext == ".htm"
	isMD := ext == ".md" || ext == ".markdown"
	isTxt := ext == ".txt"
	base := strings.TrimSuffix(rel, path.Ext(rel))
	twin := func(ext string) ([]byte, bool) {
		root, err := os.OpenRoot(s.Dir)
		if err != nil {
			return nil, false
		}
		defer root.Close()
		return readRootFile(root, base+ext)
	}
	// Links resolve against the page's own URL; a directory index reached
	// without its trailing slash (/docs) resolves as /docs/.
	pagePath := u.EscapedPath()
	if path.Base(rel) == "index.html" && rel != strings.TrimPrefix(path.Clean("/"+u.Path), "/") && !strings.HasSuffix(pagePath, "/") { // served for a directory
		pagePath += "/"
	}
	pageURL := "srn://" + HostID(s.hostID()) + pagePath
	if !isHTML {
		rp := &Reply{Code: 200, ContentType: ctype, Body: body, Vary: isMD}
		if isMD || isTxt { // a twin of a noindex HTML page carries its noindex
			for _, e := range []string{".html", ".htm", ".HTML", ".HTM"} {
				if b, ok := twin(e); ok && ConvertHTML(b, pageURL).NoIndex {
					rp.NoIndex = true // any HTML sibling that opts out
					break
				}
			}
		}
		if isMD && Negotiate(u.Query().Get("format"), r.Header.Values("Accept")) == "txt" {
			rp.ContentType, rp.Body = ctText, []byte(MarkdownToText(string(body)))
		}
		return rp
	}
	want := Negotiate(u.Query().Get("format"), r.Header.Values("Accept"))
	rp := &Reply{Code: 200, ContentType: ctype, Body: body, Vary: true}
	if want == "" {
		return rp
	}
	// The HTML page's robots meta travels as X-Robots-Tag, so a crawler
	// that asks for Markdown still sees a noindex (twins included).
	p := ConvertHTML(body, pageURL)
	rp.NoIndex = p.NoIndex
	switch want {
	case "md":
		if b, ok := mdTwin(twin); ok {
			rp.ContentType, rp.Body = ctMarkdown, b
		} else {
			rp.ContentType, rp.Body = ctMarkdown, []byte(p.Markdown)
		}
	case "txt":
		if b, ok := twin(".txt"); ok {
			rp.ContentType, rp.Body = ctText, b
		} else if b, ok := mdTwin(twin); ok {
			rp.ContentType, rp.Body = ctText, []byte(MarkdownToText(string(b)))
		} else {
			rp.ContentType, rp.Body = ctText, []byte(p.Text)
		}
	}
	return rp
}

// mdTwin reads page.md, else page.markdown.
func mdTwin(twin func(string) ([]byte, bool)) ([]byte, bool) {
	if b, ok := twin(".md"); ok {
		return b, true
	}
	return twin(".markdown")
}

// manifest returns the site's agent.json, rebuilt at most every manifestTTL.
func (s *Server) manifest() ([]byte, error) {
	s.manMu.Lock()
	defer s.manMu.Unlock()
	if s.manDoc != nil && time.Since(s.manAt) < manifestTTL {
		return s.manDoc, nil
	}
	m, err := BuildManifest(s.Dir, s.hostID())
	if err != nil {
		return nil, err
	}
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return nil, err
	}
	s.manDoc, s.manAt = append(b, '\n'), time.Now()
	return s.manDoc, nil
}

// Negotiate picks the representation of an HTML or Markdown page: "md",
// "txt", or "" for the page as stored. ?format= wins over Accept. From
// Accept, Markdown or plain text is chosen only when named explicitly (not
// through */* or text/*) with a q above HTML's, or equal to it when HTML is
// not named; so browsers keep getting HTML and `Accept: text/markdown` gets
// Markdown. Between the two, the higher q wins and Markdown wins a tie.
func Negotiate(format string, accept []string) string {
	switch strings.ToLower(format) {
	case "md", "markdown":
		return "md"
	case "txt", "text":
		return "txt"
	case "html":
		return ""
	}
	// Each type takes the q of its most specific matching range (RFC 9110
	// 12.5.1): text/html, then text/*, then */*.
	qMD, qTxt := -1.0, -1.0
	qExact, qXHTML, qText, qAny := -1.0, -1.0, -1.0, -1.0
	htmlNamed := false
	for _, part := range strings.Split(strings.Join(accept, ","), ",") {
		mt, params, err := mime.ParseMediaType(strings.TrimSpace(part))
		if err != nil {
			continue
		}
		q := 1.0
		if v, ok := params["q"]; ok {
			if f, err := strconv.ParseFloat(v, 64); err == nil && f >= 0 && f <= 1 {
				q = f
			} else {
				continue
			}
		}
		switch mt {
		case "text/markdown", "text/x-markdown":
			qMD = max(qMD, q)
		case "text/plain":
			qTxt = max(qTxt, q)
		case "text/html":
			qExact, htmlNamed = max(qExact, q), true
		case "application/xhtml+xml":
			qXHTML, htmlNamed = max(qXHTML, q), true
		case "text/*":
			qText = max(qText, q)
		case "*/*":
			qAny = max(qAny, q)
		}
	}
	qHTML := 0.0
	switch {
	case qExact >= 0:
		qHTML = qExact
	case qXHTML >= 0:
		qHTML = qXHTML
	case qText >= 0:
		qHTML = qText
	case qAny >= 0:
		qHTML = qAny
	}
	best, qBest := "", 0.0
	if qMD > 0 {
		best, qBest = "md", qMD
	}
	if qTxt > 0 && qTxt > qBest {
		best, qBest = "txt", qTxt
	}
	if best == "" || qBest < qHTML || (qBest == qHTML && htmlNamed) {
		return ""
	}
	return best
}

// relaySigned relays an upstream response. With a session, a body of known
// length up to maxSigned, or a chunked or close-delimited body that ends
// within maxSigned, is buffered, signed and sent with a Content-Length. Larger
// bodies, event streams and HEAD responses are streamed unsigned and marked
// with Srn-Content-Unsigned. Copies of the Srn-Content-* headers sent by the
// upstream are always removed: only this server signs.
func (s *Server) relaySigned(w io.Writer, br *bufio.Reader, method, status string, code int, h textproto.MIMEHeader, f framing, target string) error {
	drop := func(k string) bool {
		return k == HdrContentSig || k == HdrContentCert || k == HdrContentUnsigned
	}
	if s.Sess == nil {
		return relayResponse(w, br, status, h, f, drop, "")
	}
	ctype := h.Get("Content-Type")
	if hopByHop(h)("Content-Type") { // listed in Connection: relayHead drops it, so the client sees none
		ctype = ""
	}
	unsigned := func(reason string) string { return HdrContentUnsigned + ": " + reason + "\r\n" }
	mt, _, _ := mime.ParseMediaType(ctype)
	switch {
	case method == "HEAD": // the body is never seen
		return relayResponse(w, br, status, h, f, drop, unsigned("head"))
	case !f.body:
		return relayResponse(w, br, status, h, f, drop, s.sigHeaders(target, code, ctype, nil))
	case mt == "text/event-stream":
		return relayResponse(w, br, status, h, f, drop, unsigned("stream"))
	case !f.chunked && f.length > maxSigned:
		return relayResponse(w, br, status, h, f, drop, unsigned("too-large"))
	}
	// Buffer up to maxSigned bytes and spillAfter of time, then stream the
	// rest unsigned (a slow or endless response must keep flowing; only a
	// body that ends soon is signed). A declared length is kept; other
	// bodies are re-chunked.
	out := framing{body: true, chunked: true, length: -1}
	if !f.chunked && f.length >= 0 {
		out = f
	}
	sb := &spillBuffer{limit: maxSigned, start: func(buffered []byte, reason string) (io.Writer, error) {
		if _, err := io.WriteString(w, relayHead(status, h, out, drop, unsigned(reason))); err != nil {
			return nil, err
		}
		var dst io.Writer = w
		if out.chunked {
			dst = chunkWriter{w}
		}
		_, err := dst.Write(buffered)
		return dst, err
	}}
	t := time.AfterFunc(spillAfter, func() { sb.spill("stream") })
	defer t.Stop()
	var err error
	switch {
	case f.chunked:
		_, err = copyChunked(sb, br, unlimitedRd)
	case f.length >= 0:
		_, err = io.CopyN(sb, br, f.length)
		err = unexpected(err)
	default:
		_, err = io.Copy(sb, br)
	}
	streaming, serr := sb.finish()
	if serr != nil { // the head may be half written: never write a second one
		return serr
	}
	if streaming {
		if err != nil { // no terminating chunk: the receiver sees a truncated body
			return err
		}
		if out.chunked {
			_, err = io.WriteString(w, "0\r\n\r\n")
		}
		return err
	}
	if err != nil {
		return err
	}
	body := sb.buf.Bytes()
	return relayResponse(w, bufio.NewReader(bytes.NewReader(body)), status, h, framing{body: true, length: int64(len(body))}, drop, s.sigHeaders(target, code, ctype, body))
}

// spillBuffer keeps writes in memory up to limit. Past the limit, or when
// spill is called (the time bound), it calls start with what was buffered
// and sends everything after to the writer start returns.
type spillBuffer struct {
	mu    sync.Mutex
	limit int
	buf   bytes.Buffer
	start func(buffered []byte, reason string) (io.Writer, error)
	out   io.Writer
	err   error // from a spill started by the timer
	done  bool  // finish was called: no more spills
}

func (b *spillBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.err != nil {
		return 0, b.err
	}
	if b.out == nil {
		if b.buf.Len()+len(p) <= b.limit {
			return b.buf.Write(p)
		}
		if b.spillLocked("too-large"); b.err != nil {
			return 0, b.err
		}
	}
	return b.out.Write(p)
}

// spill switches to streaming now, unless finished or already streaming.
func (b *spillBuffer) spill(reason string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.done && b.out == nil && b.err == nil {
		b.spillLocked(reason)
	}
}

func (b *spillBuffer) spillLocked(reason string) {
	out, err := b.start(b.buf.Bytes(), reason)
	if err != nil {
		b.err = err
		return
	}
	b.out = out
	b.buf = bytes.Buffer{}
}

// finish ends the buffering phase: it reports whether the body was streamed.
func (b *spillBuffer) finish() (bool, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.done = true
	return b.out != nil, b.err
}

// VerifyResponse checks a fetched response's Srn-Content-Sig against the
// certificate its handshake authenticated. A response without the header
// gives ErrUnsigned.
func VerifyResponse(r *Response) (*ContentSig, error) {
	v := r.Header.Get(HdrContentSig)
	if v == "" {
		return nil, ErrUnsigned
	}
	if r.PeerCert == nil {
		return nil, fmt.Errorf("web: no handshake certificate to verify against")
	}
	sig, err := VerifyContent(r.PeerCert, r.Target, r.Code, r.Header.Get("Content-Type"), r.Body, v)
	if err != nil {
		return nil, err
	}
	if sig.Host != r.PeerID {
		return nil, fmt.Errorf("web: content signed for another server")
	}
	return sig, nil
}

// ErrUnsigned: the response carries no Srn-Content-Sig (servers built before
// signed content, or a streamed upstream response).
var ErrUnsigned = fmt.Errorf("web: response is not signed (no %s header)", HdrContentSig)

// ProofFile is a stored signed response: everything VerifyContent needs, so
// anyone can check later what a server served (srn fetch -save-proof,
// srn verify-proof). It proves what the server signed, not that it is true.
type ProofFile struct {
	URL         string `json:"url"`
	Target      string `json:"target"`
	Status      int    `json:"status"`
	ContentType string `json:"content_type"`
	ContentSig  string `json:"content_sig"`
	Body        []byte `json:"body"`
	Cert        []byte `json:"cert"` // the session certificate the handshake authenticated
}

// NewProofFile captures a fetched response; it must verify now.
func NewProofFile(url string, r *Response) (*ProofFile, error) {
	if _, err := VerifyResponse(r); err != nil {
		return nil, err
	}
	return &ProofFile{URL: url, Target: r.Target, Status: r.Code, ContentType: r.Header.Get("Content-Type"),
		ContentSig: r.Header.Get(HdrContentSig), Body: r.Body, Cert: r.PeerCert.Encode()}, nil
}

// Verify checks the stored signature against the stored certificate.
func (p *ProofFile) Verify() (*ContentSig, error) {
	cert, err := ident.DecodeCert(p.Cert)
	if err != nil {
		return nil, err
	}
	return VerifyContent(cert, p.Target, p.Status, p.ContentType, p.Body, p.ContentSig)
}
