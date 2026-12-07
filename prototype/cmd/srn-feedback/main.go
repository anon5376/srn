// srn-feedback is a small feedback form meant to sit behind `srn web
// -upstream`. It listens on loopback only, serves the form at GET /, and
// appends each valid POST /submit as one JSON line to responses.jsonl (0600).
//
// A second loopback port (-owner-listen) shows the stored responses to the
// owner; srn web never forwards to it. `srn-feedback -print` prints them.
//
// Like srn gateway it speaks plain HTTP/1.1 through web.ReadRequestHead and
// never links net/http (which pulls in crypto/tls).
package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"html"
	"io"
	"net"
	"net/textproto"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"srn/internal/web"
)

const (
	maxHead    = 8 << 10
	maxText    = 4 << 10 // each free-text answer
	maxName    = 100
	maxBody    = 48 << 10 // three 4 KB texts percent-encoded (up to x3) plus the rest; larger bodies are refused unread
	ioTimeout  = 30 * time.Second
	maxConns   = 32
	maxRecords = 10_000 // refuse new writes past this many lines (disk guard)
)

var oses = []string{"Windows x64", "Windows ARM", "Mac", "Linux"}

var ratings = []struct{ key, label string }{
	{"overall", "Overall, how was it?"},
	{"setup", "How easy was the setup?"},
	{"browser", "SRN Browser"},
	{"agents", "Agents talking to each other"},
}

// Response is one stored answer.
type Response struct {
	Time    string         `json:"time"`
	Client  string         `json:"client,omitempty"` // authenticated SRN client id (Srn-Client from srn web)
	Name    string         `json:"name,omitempty"`
	OS      string         `json:"os,omitempty"`
	Ratings map[string]int `json:"ratings"`
	Worked  string         `json:"worked,omitempty"`
	Broke   string         `json:"broke,omitempty"`
	Other   string         `json:"other,omitempty"`
	Test    bool           `json:"test,omitempty"`
}

type store struct {
	mu   sync.Mutex
	path string
}

func (s *store) count() int {
	f, err := os.Open(s.path)
	if err != nil {
		return 0
	}
	defer f.Close()
	n, sc := 0, bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 64<<10)
	for sc.Scan() {
		n++
	}
	return n
}

func (s *store) add(r *Response) error {
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.count() >= maxRecords {
		return errors.New("store full")
	}
	f, err := os.OpenFile(s.path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(append(b, '\n')); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

func (s *store) all() ([]Response, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []Response
	for _, line := range bytes.Split(b, []byte("\n")) {
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		var r Response
		if err := json.Unmarshal(line, &r); err == nil {
			out = append(out, r)
		}
	}
	return out, nil
}

// limiter is a token bucket per key plus one global bucket, so a visitor
// who changes SRN identity per request still hits the global cap.
type limiter struct {
	mu     sync.Mutex
	rate   float64 // tokens per second per key
	burst  float64
	b      map[string]*bucket
	global bucket
	grate  float64
	gburst float64
}

type bucket struct {
	tokens float64
	last   time.Time
}

func (b *bucket) take(rate, burst float64, now time.Time) bool {
	if b.last.IsZero() {
		b.tokens, b.last = burst, now
	}
	b.tokens = min(burst, b.tokens+now.Sub(b.last).Seconds()*rate)
	b.last = now
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

func newLimiter() *limiter {
	// Per client: 3 submissions at once, then one per 10 minutes.
	// Everyone together: 20 at once, then 30 per hour.
	return &limiter{rate: 1.0 / 600, burst: 3, b: map[string]*bucket{}, grate: 30.0 / 3600, gburst: 20}
}

func (l *limiter) allow(key string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.b) > 4096 {
		l.b = map[string]*bucket{} // bounded memory; the global bucket still holds
	}
	bk := l.b[key]
	if bk == nil {
		bk = &bucket{}
		l.b[key] = bk
	}
	// Check both before taking from either, so a refused key does not drain the global bucket.
	g := l.global
	if !g.take(l.grate, l.gburst, now) {
		return false
	}
	if !bk.take(l.rate, l.burst, now) {
		return false
	}
	l.global = g
	return true
}

type server struct {
	st  *store
	lim *limiter
	now func() time.Time
}

func writeResp(w io.Writer, code int, ctype string, body []byte, extra string) {
	var sb strings.Builder
	fmt.Fprintf(&sb, "HTTP/1.1 %d %s\r\nContent-Type: %s\r\nContent-Length: %d\r\n", code, statusText(code), ctype, len(body))
	sb.WriteString("Cache-Control: no-store\r\nX-Content-Type-Options: nosniff\r\nReferrer-Policy: no-referrer\r\n" +
		"Content-Security-Policy: default-src 'none'; style-src 'unsafe-inline'; base-uri 'none'; frame-ancestors 'none'\r\n")
	sb.WriteString(extra)
	sb.WriteString("Connection: close\r\n\r\n")
	sb.Write(body)
	io.WriteString(w, sb.String())
}

func statusText(code int) string {
	switch code {
	case 200:
		return "OK"
	case 400:
		return "Bad Request"
	case 404:
		return "Not Found"
	case 405:
		return "Method Not Allowed"
	case 413:
		return "Content Too Large"
	case 429:
		return "Too Many Requests"
	case 431:
		return "Request Header Fields Too Large"
	case 503:
		return "Service Unavailable"
	}
	return "Internal Server Error"
}

func serve(ln net.Listener, handle func(net.Conn)) error {
	sem := make(chan struct{}, maxConns)
	for {
		c, err := ln.Accept()
		if err != nil {
			return err
		}
		select {
		case sem <- struct{}{}:
			go func() { defer func() { <-sem }(); handle(c) }()
		default:
			c.Close()
		}
	}
}

// oneByte hands out one byte per Read, so a reader layered on top never
// takes more than it asked for (the head is at most maxHead bytes).
type oneByte struct{ r *bufio.Reader }

func (o oneByte) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	b, err := o.r.ReadByte()
	if err != nil {
		return 0, err
	}
	p[0] = b
	return 1, nil
}

func readRequest(c net.Conn) (method, path string, h textproto.MIMEHeader, body []byte, code int) {
	c.SetDeadline(time.Now().Add(ioTimeout))
	br := bufio.NewReader(c)
	// ReadRequestHead buffers its input; byte-at-a-time reads keep the body in br.
	method, target, h, err := web.ReadRequestHead(oneByte{br}, maxHead)
	if err != nil {
		if errors.Is(err, web.ErrHeadTooLarge) {
			return "", "", nil, nil, 431
		}
		return "", "", nil, nil, 400
	}
	path, _, _ = strings.Cut(target, "?")
	n, code, err := web.RequestBodyLen(h)
	if err != nil {
		return "", "", nil, nil, code
	}
	if n > maxBody {
		return "", "", nil, nil, 413
	}
	if n > 0 {
		body = make([]byte, n)
		if _, err := io.ReadFull(br, body); err != nil {
			return "", "", nil, nil, 400
		}
	}
	return method, path, h, body, 0
}

// handlePublic serves the form. It is the only port srn web forwards to.
func (s *server) handlePublic(c net.Conn) {
	defer c.Close()
	method, path, h, body, code := readRequest(c)
	if code != 0 {
		writeResp(c, code, "text/plain; charset=utf-8", []byte(statusText(code)+"\n"), "")
		return
	}
	switch {
	case path == "/" && (method == "GET" || method == "HEAD"):
		page := formPage("", nil)
		if method == "HEAD" {
			page = nil
		}
		writeResp(c, 200, "text/html; charset=utf-8", page, "")
	case path == "/submit" && method == "POST":
		s.submit(c, h, body)
	case path == "/" || path == "/submit":
		writeResp(c, 405, "text/plain; charset=utf-8", []byte("method not allowed\n"), "Allow: GET, HEAD, POST\r\n")
	default:
		writeResp(c, 404, "text/html; charset=utf-8", page("Not found", `<p>There is nothing here. <a href="/">Back to the form</a>.</p>`), "")
	}
}

func (s *server) submit(c net.Conn, h textproto.MIMEHeader, body []byte) {
	ct, _, _ := strings.Cut(h.Get("Content-Type"), ";")
	if !strings.EqualFold(strings.TrimSpace(ct), "application/x-www-form-urlencoded") {
		writeResp(c, 400, "text/html; charset=utf-8", formPage("Please send the form from this page.", nil), "")
		return
	}
	v, err := url.ParseQuery(string(body))
	if err != nil {
		writeResp(c, 400, "text/html; charset=utf-8", formPage("The form data could not be read. Please try again.", nil), "")
		return
	}
	if v.Get("website") != "" { // honeypot: people never see this field
		writeResp(c, 200, "text/html; charset=utf-8", thanksPage(), "")
		return
	}
	r, problems := validate(v)
	if len(problems) > 0 {
		writeResp(c, 400, "text/html; charset=utf-8", formPage(strings.Join(problems, " "), v), "")
		return
	}
	client := h.Get("Srn-Client") // set by srn web from the SRN handshake; client-sent copies are dropped there
	key := client
	if key == "" {
		key = "local"
	}
	now := s.now()
	if !s.lim.allow(key, now) {
		writeResp(c, 429, "text/html; charset=utf-8", page("Slow down", `<p>Too many answers in a short time. Please wait a few minutes and try again.</p>`), "Retry-After: 600\r\n")
		return
	}
	r.Time, r.Client = now.UTC().Format(time.RFC3339), client
	if err := s.st.add(r); err != nil {
		fmt.Fprintln(os.Stderr, "srn-feedback: store:", err)
		writeResp(c, 503, "text/html; charset=utf-8", page("Not saved", `<p>Your answer could not be saved. Please try again later.</p>`), "")
		return
	}
	writeResp(c, 200, "text/html; charset=utf-8", thanksPage(), "")
}

func validate(v url.Values) (*Response, []string) {
	var problems []string
	r := &Response{Ratings: map[string]int{}}
	for _, q := range ratings {
		s := v.Get(q.key)
		if s == "" || s == "skip" {
			continue
		}
		n, err := strconv.Atoi(s)
		if err != nil || n < 1 || n > 5 {
			problems = append(problems, "Ratings go from 1 to 5.")
			continue
		}
		r.Ratings[q.key] = n
	}
	if _, ok := r.Ratings["overall"]; !ok {
		problems = append(problems, "Please give an overall rating.")
	}
	if o := v.Get("os"); o != "" {
		ok := false
		for _, x := range oses {
			ok = ok || o == x
		}
		if !ok {
			problems = append(problems, "Please pick your computer from the list.")
		}
		r.OS = o
	}
	text := func(field string, max int, label string) string {
		s := strings.TrimSpace(strings.ReplaceAll(v.Get(field), "\r\n", "\n"))
		if len(s) > max {
			problems = append(problems, fmt.Sprintf("%s is too long (at most %d bytes).", label, max))
		}
		return s
	}
	r.Name = text("name", maxName, "Name")
	r.Worked = text("worked", maxText, "What worked")
	r.Broke = text("broke", maxText, "What broke")
	r.Other = text("other", maxText, "Anything else")
	r.Test = v.Get("test") == "1"
	return r, problems
}

// ---------------- pages ----------------

const style = `<style>
/* srn site style v2: one readable column, paper tones, no scripts */
:root{--bg:#f4efe6;--fg:#2b2925;--muted:#6b6459;--link:#8a3b12;--line:#d8cdb9;--field:#fbf8f2;--err:#9b1c1c}
@media (prefers-color-scheme:dark){:root{--bg:#1b1916;--fg:#e6dfd3;--muted:#a69e90;--link:#eaa66b;--line:#3a352e;--field:#24211d;--err:#f08a8a}}
html{background:var(--bg)}
body{max-width:40rem;margin:0 auto;padding:3.5rem 1.25rem 4rem;color:var(--fg);
  font:18px/1.6 system-ui,-apple-system,"Segoe UI",Roboto,"Helvetica Neue",sans-serif}
h1{font-size:2rem;line-height:1.2;margin:0 0 1.2rem;letter-spacing:-.01em}
p{margin:0 0 1.1rem}
a{color:var(--link);text-underline-offset:.15em}
fieldset{border:0;border-top:1px solid var(--line);margin:0;padding:1.1rem 0 1.2rem}
legend{font-weight:600;padding:0 .4rem 0 0}
.scale{display:flex;flex-wrap:wrap;gap:.4rem 1rem;margin-top:.4rem}
.scale label{white-space:nowrap}
.hint{color:var(--muted);font-size:.85em}
label.block{display:block;font-weight:600;margin:0 0 .3rem}
textarea,input[type=text],select{width:100%;box-sizing:border-box;font:inherit;color:inherit;background:var(--field);
  border:1px solid var(--line);border-radius:4px;padding:.45rem .6rem}
textarea{min-height:6.5rem;resize:vertical}
button{font:inherit;font-weight:600;color:var(--bg);background:var(--link);border:0;border-radius:4px;padding:.6rem 1.4rem;cursor:pointer}
.err{color:var(--err);font-weight:600}
.hp{position:absolute;left:-10000px;width:1px;height:1px;overflow:hidden}
</style>`

func page(title, inner string) []byte {
	return []byte(`<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<meta name="color-scheme" content="light dark">
<title>` + html.EscapeString(title) + `</title>
` + style + `
</head>
<body>
<main>
<h1>` + html.EscapeString(title) + `</h1>
` + inner + `
</main>
</body>
</html>
`)
}

func thanksPage() []byte {
	return page("Thank you", `<p>Your answer is saved. It went over SRN to the owner's laptop and nowhere else.</p>
<p><a href="/">Send another answer</a></p>`)
}

// formPage renders the form; v refills it after a validation error.
func formPage(errMsg string, v url.Values) []byte {
	get := func(k string) string {
		if v == nil {
			return ""
		}
		return v.Get(k)
	}
	var b strings.Builder
	b.WriteString(`<p>You tried SRN. Tell us how it went: what worked, what broke, what confused you. Every question is optional except the first. Your name is optional too.</p>
<p class="hint">Answers travel over SRN to the owner's laptop and are stored there. Nothing else is collected.</p>
`)
	if errMsg != "" {
		b.WriteString(`<p class="err">` + html.EscapeString(errMsg) + "</p>\n")
	}
	b.WriteString(`<form method="post" action="/submit">
`)
	for _, q := range ratings {
		b.WriteString("<fieldset>\n<legend>" + html.EscapeString(q.label) + "</legend>\n")
		b.WriteString(`<div class="hint">1 = bad, 5 = great</div>` + "\n<div class=\"scale\">\n")
		for i := 1; i <= 5; i++ {
			s := strconv.Itoa(i)
			checked := ""
			if get(q.key) == s {
				checked = " checked"
			}
			req := ""
			if q.key == "overall" && i == 1 {
				req = " required"
			}
			fmt.Fprintf(&b, `<label><input type="radio" name="%s" value="%s"%s%s> %s</label>`+"\n", q.key, s, checked, req, s)
		}
		if q.key != "overall" {
			checked := ""
			if get(q.key) == "skip" {
				checked = " checked"
			}
			fmt.Fprintf(&b, `<label><input type="radio" name="%s" value="skip"%s> didn't try</label>`+"\n", q.key, checked)
		}
		b.WriteString("</div>\n</fieldset>\n")
	}
	b.WriteString("<fieldset>\n<label class=\"block\" for=\"os\">Your computer</label>\n<select id=\"os\" name=\"os\">\n<option value=\"\">(choose)</option>\n")
	for _, o := range oses {
		sel := ""
		if get("os") == o {
			sel = " selected"
		}
		fmt.Fprintf(&b, "<option%s>%s</option>\n", sel, html.EscapeString(o))
	}
	b.WriteString("</select>\n</fieldset>\n")
	area := func(name, label string) {
		fmt.Fprintf(&b, "<fieldset>\n<label class=\"block\" for=\"%s\">%s</label>\n<textarea id=\"%s\" name=\"%s\" maxlength=\"%d\">%s</textarea>\n</fieldset>\n",
			name, html.EscapeString(label), name, name, maxText, html.EscapeString(get(name)))
	}
	area("worked", "What worked?")
	area("broke", "What broke or confused you?")
	area("other", "Anything else?")
	fmt.Fprintf(&b, "<fieldset>\n<label class=\"block\" for=\"name\">Your name <span class=\"hint\">(optional)</span></label>\n<input type=\"text\" id=\"name\" name=\"name\" maxlength=\"%d\" value=\"%s\" autocomplete=\"off\">\n</fieldset>\n",
		maxName, html.EscapeString(get("name")))
	b.WriteString(`<div class="hp" aria-hidden="true"><label>Leave this empty <input type="text" name="website" tabindex="-1" autocomplete="off"></label></div>
<p><button type="submit">Send</button></p>
</form>
`)
	return page("How did SRN go?", b.String())
}

// ---------------- owner view (loopback port, never forwarded) ----------------

func (s *server) handleOwner(c net.Conn) {
	defer c.Close()
	method, path, h, _, code := readRequest(c)
	if code != 0 {
		writeResp(c, code, "text/plain; charset=utf-8", []byte(statusText(code)+"\n"), "")
		return
	}
	// srn web always adds Srn-Client: if it shows up here, someone pointed
	// an SRN site at the owner port. Refuse rather than leak the answers.
	if h.Get("Srn-Client") != "" || h.Get("X-Forwarded-Proto") != "" {
		writeResp(c, 403, "text/plain; charset=utf-8", []byte("owner view is local only\n"), "")
		return
	}
	if method != "GET" || path != "/" {
		writeResp(c, 404, "text/plain; charset=utf-8", []byte("not found\n"), "")
		return
	}
	rs, err := s.st.all()
	if err != nil {
		writeResp(c, 500, "text/plain; charset=utf-8", []byte(err.Error()+"\n"), "")
		return
	}
	var b strings.Builder
	fmt.Fprintf(&b, "<p class=\"hint\">%d answers, newest first. File: %s</p>\n", len(rs), html.EscapeString(s.st.path))
	for i := len(rs) - 1; i >= 0; i-- {
		r := rs[i]
		b.WriteString("<fieldset>\n<legend>" + html.EscapeString(r.Time))
		if r.Name != "" {
			b.WriteString(" · " + html.EscapeString(r.Name))
		}
		if r.Test {
			b.WriteString(" · TEST")
		}
		b.WriteString("</legend>\n<p>")
		for _, q := range ratings {
			val := "–"
			if n, ok := r.Ratings[q.key]; ok {
				val = strconv.Itoa(n)
			}
			fmt.Fprintf(&b, "%s: <b>%s</b> &nbsp; ", html.EscapeString(q.key), val)
		}
		if r.OS != "" {
			b.WriteString("· " + html.EscapeString(r.OS))
		}
		b.WriteString("</p>\n")
		for _, t := range []struct{ l, v string }{{"Worked", r.Worked}, {"Broke / confusing", r.Broke}, {"Other", r.Other}} {
			if t.v != "" {
				b.WriteString("<p><b>" + t.l + ":</b> " + strings.ReplaceAll(html.EscapeString(t.v), "\n", "<br>") + "</p>\n")
			}
		}
		if r.Client != "" {
			b.WriteString(`<p class="hint">SRN client ` + html.EscapeString(r.Client) + "</p>\n")
		}
		b.WriteString("</fieldset>\n")
	}
	writeResp(c, 200, "text/html; charset=utf-8", page("Feedback answers", b.String()), "")
}

func printAll(st *store, w io.Writer) error {
	rs, err := st.all()
	if err != nil {
		return err
	}
	if len(rs) == 0 {
		fmt.Fprintln(w, "no answers yet in", st.path)
		return nil
	}
	for _, r := range rs {
		fmt.Fprintf(w, "== %s", r.Time)
		if r.Name != "" {
			fmt.Fprintf(w, "  %s", r.Name)
		}
		if r.Test {
			fmt.Fprint(w, "  [test]")
		}
		fmt.Fprintln(w)
		for _, q := range ratings {
			if n, ok := r.Ratings[q.key]; ok {
				fmt.Fprintf(w, "%s=%d  ", q.key, n)
			}
		}
		if r.OS != "" {
			fmt.Fprintf(w, "os=%s", r.OS)
		}
		fmt.Fprintln(w)
		for _, t := range []struct{ l, v string }{{"worked", r.Worked}, {"broke", r.Broke}, {"other", r.Other}} {
			if t.v != "" {
				fmt.Fprintf(w, "%s: %s\n", t.l, t.v)
			}
		}
		fmt.Fprintln(w)
	}
	return nil
}

func loopbackOnly(addr string) error {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return err
	}
	if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() {
		return fmt.Errorf("%s is not a loopback address (127.0.0.1 or ::1)", addr)
	}
	return nil
}

func main() {
	home, _ := os.UserHomeDir()
	listen := flag.String("listen", "127.0.0.1:47160", "form address (loopback only); point `srn web -upstream` here")
	owner := flag.String("owner-listen", "127.0.0.1:47161", "owner view address (loopback only; never give it to srn web); empty disables it")
	dir := flag.String("dir", filepath.Join(home, "srn-feedback"), "data directory (responses.jsonl)")
	pr := flag.Bool("print", false, "print the stored answers and exit")
	flag.Parse()
	if err := os.MkdirAll(*dir, 0o700); err != nil {
		fail(err)
	}
	st := &store{path: filepath.Join(*dir, "responses.jsonl")}
	if *pr {
		if err := printAll(st, os.Stdout); err != nil {
			fail(err)
		}
		return
	}
	s := &server{st: st, lim: newLimiter(), now: time.Now}
	if err := loopbackOnly(*listen); err != nil {
		fail(err)
	}
	ln, err := net.Listen("tcp", *listen)
	if err != nil {
		fail(err)
	}
	if *owner != "" {
		if err := loopbackOnly(*owner); err != nil {
			fail(err)
		}
		oln, err := net.Listen("tcp", *owner)
		if err != nil {
			fail(err)
		}
		go func() { fail(serve(oln, s.handleOwner)) }()
		fmt.Printf("owner view on http://%s/ (local only)\n", oln.Addr())
	}
	fmt.Printf("feedback form on http://%s/ -> %s\n", ln.Addr(), st.path)
	fail(serve(ln, s.handlePublic))
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "srn-feedback:", err)
	os.Exit(1)
}
