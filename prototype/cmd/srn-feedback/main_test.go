package main

import (
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func roundTrip(t *testing.T, handle func(net.Conn), req string) string {
	t.Helper()
	a, b := net.Pipe()
	go handle(b)
	go io.WriteString(a, req)
	a.SetDeadline(time.Now().Add(5 * time.Second))
	out, _ := io.ReadAll(a)
	return string(out)
}

func post(body string, extra string) string {
	return "POST /submit HTTP/1.1\r\nHost: x\r\nContent-Type: application/x-www-form-urlencoded\r\n" + extra +
		"Content-Length: " + strconv.Itoa(len(body)) + "\r\n\r\n" + body
}

func TestSubmit(t *testing.T) {
	dir := t.TempDir()
	s := &server{st: &store{path: filepath.Join(dir, "responses.jsonl")}, lim: newLimiter(), now: time.Now}
	lines := func() int { return s.st.count() }

	if r := roundTrip(t, s.handlePublic, "GET / HTTP/1.1\r\nHost: x\r\n\r\n"); !strings.HasPrefix(r, "HTTP/1.1 200") || !strings.Contains(r, `action="/submit"`) {
		t.Fatalf("GET /: %.200s", r)
	}
	good := url.Values{"overall": {"5"}, "setup": {"skip"}, "browser": {"4"}, "os": {"Mac"}, "worked": {"<b>all</b>"}, "name": {"F"}}
	if r := roundTrip(t, s.handlePublic, post(good.Encode(), "Srn-Client: abc\r\n")); !strings.HasPrefix(r, "HTTP/1.1 200") || !strings.Contains(r, "Thank you") {
		t.Fatalf("valid submit: %.300s", r)
	}
	if st, err := os.Stat(s.st.path); err != nil || st.Mode().Perm() != 0o600 || lines() != 1 {
		t.Fatalf("store: %v %v lines=%d", st, err, lines())
	}
	rs, _ := s.st.all()
	if r := rs[0]; r.Ratings["overall"] != 5 || r.Ratings["browser"] != 4 || r.Ratings["setup"] != 0 || r.Client != "abc" || r.Worked != "<b>all</b>" {
		t.Fatalf("stored %+v", r)
	}
	for name, body := range map[string]string{
		"no overall": url.Values{"setup": {"3"}}.Encode(),
		"bad rating": url.Values{"overall": {"6"}}.Encode(),
		"bad os":     url.Values{"overall": {"3"}, "os": {"BeOS"}}.Encode(),
		"long text":  url.Values{"overall": {"3"}, "other": {strings.Repeat("x", maxText+1)}}.Encode(),
	} {
		if r := roundTrip(t, s.handlePublic, post(body, "")); !strings.HasPrefix(r, "HTTP/1.1 400") {
			t.Errorf("%s: want 400, got %.100s", name, r)
		}
	}
	// Honeypot: looks like success, stores nothing.
	hp := url.Values{"overall": {"5"}, "website": {"spam"}}.Encode()
	if r := roundTrip(t, s.handlePublic, post(hp, "")); !strings.HasPrefix(r, "HTTP/1.1 200") || lines() != 1 {
		t.Fatalf("honeypot stored or failed: lines=%d %.100s", lines(), r)
	}
	// Rate limit: client abc has used 1 of its burst of 3.
	ok := url.Values{"overall": {"3"}}.Encode()
	for i := 0; i < 2; i++ {
		roundTrip(t, s.handlePublic, post(ok, "Srn-Client: abc\r\n"))
	}
	if r := roundTrip(t, s.handlePublic, post(ok, "Srn-Client: abc\r\n")); !strings.HasPrefix(r, "HTTP/1.1 429") || lines() != 3 {
		t.Fatalf("rate limit: lines=%d %.100s", lines(), r)
	}
	// Owner view: works locally, refuses anything that came through srn web.
	if r := roundTrip(t, s.handleOwner, "GET / HTTP/1.1\r\nHost: x\r\n\r\n"); !strings.Contains(r, "3 answers") || strings.Contains(r, "<b>all</b>") {
		t.Fatalf("owner view (must escape): %.400s", r)
	}
	if r := roundTrip(t, s.handleOwner, "GET / HTTP/1.1\r\nHost: x\r\nSrn-Client: abc\r\n\r\n"); !strings.HasPrefix(r, "HTTP/1.1 403") {
		t.Fatalf("owner view via srn: %.100s", r)
	}
	// The public port never serves the answers.
	if r := roundTrip(t, s.handlePublic, "GET /responses.jsonl HTTP/1.1\r\nHost: x\r\n\r\n"); !strings.HasPrefix(r, "HTTP/1.1 404") {
		t.Fatalf("public leak: %.100s", r)
	}
}

func TestLoopbackOnly(t *testing.T) {
	for addr, ok := range map[string]bool{"127.0.0.1:1": true, "[::1]:1": true, "0.0.0.0:1": false, "192.168.1.2:1": false, ":1": false} {
		if (loopbackOnly(addr) == nil) != ok {
			t.Errorf("%s: want ok=%v", addr, ok)
		}
	}
}
