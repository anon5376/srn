package web

import (
	"bytes"
	"crypto/sha3"
	"encoding/base64"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"srn/internal/ident"
	"srn/internal/pqc"
)

func csSess(t *testing.T, seed byte) *ident.Session {
	t.Helper()
	root, err := ident.NewRoot(pqc.SigHybFast, bytes.Repeat([]byte{seed}, 32))
	if err != nil {
		t.Fatal(err)
	}
	s, err := ident.NewSession(root, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestContentSignature(t *testing.T) {
	s := csSess(t, 95)
	now := time.Now().Truncate(time.Second)
	const target = "/notes?a=1"
	const ctype = "text/plain; charset=utf-8"
	body := []byte("hello\n")
	header, err := SignContent(s, target, 200, ctype, body, now)
	if err != nil {
		t.Fatal(err)
	}
	// 4,638 bytes for the value with a ten-digit Unix timestamp (no field name or CRLF).
	if len(header) != 4638 || len(header) >= 5<<10 {
		t.Fatalf("header is %d bytes", len(header))
	}
	sig, err := VerifyContent(s.Cert, target, 200, ctype, body, header)
	if err != nil {
		t.Fatal(err)
	}
	if sig.Target != target || sig.Host != s.ID() || sig.Status != 200 || sig.ContentType != ctype ||
		sig.Time != now.Unix() || sig.BodyHash != sha3.Sum256(body) || sig.CertHash != pqc.H("SRN-Content-Cert", s.Cert.Encode()) {
		t.Fatalf("verified fields do not match")
	}
	if v := CertHeader(s.Cert); v != fmt.Sprintf("</.well-known/srn-cert>; sha3=%x", sig.CertHash) {
		t.Fatal(v)
	}
	other := csSess(t, 96)
	altered := append([]byte(nil), sig.Sig...)
	altered[0] ^= 1
	fields := strings.Split(header, "; ")
	for _, tc := range []struct {
		name, target string
		status       int
		ctype        string
		body         []byte
		cert         *ident.SessionCert
		header       string
	}{
		{"body", target, 200, ctype, []byte("Hello\n"), s.Cert, header},
		{"target", "/notes?a=2", 200, ctype, body, s.Cert, header},
		{"status", target, 201, ctype, body, s.Cert, header},
		{"content-type", target, 200, "text/plain", body, s.Cert, header},
		{"time", target, 200, ctype, body, s.Cert, strings.Replace(header, fields[2], fmt.Sprintf("t=%d", sig.Time+1), 1)},
		{"host", target, 200, ctype, body, s.Cert, strings.Replace(header, fields[1], "id="+other.ID().String(), 1)},
		{"body-hash", target, 200, ctype, body, s.Cert, strings.Replace(header, fields[3], "h="+strings.Repeat("0", 64), 1)},
		{"cert-hash", target, 200, ctype, body, s.Cert, strings.Replace(header, fields[4], "c="+strings.Repeat("0", 64), 1)},
		{"signature", target, 200, ctype, body, s.Cert, strings.Replace(header, fields[5], "s="+base64.RawStdEncoding.EncodeToString(altered), 1)},
		{"copied-header", target, 200, ctype, body, other.Cert, header},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := VerifyContent(tc.cert, tc.target, tc.status, tc.ctype, tc.body, tc.header); err == nil {
				t.Fatal("accepted changed response")
			}
		})
	}
}
func TestContentSigningTime(t *testing.T) {
	s := csSess(t, 97)
	for _, at := range []uint64{s.Cert.NotBefore - 1, s.Cert.NotBefore, s.Cert.NotAfter, s.Cert.NotAfter + 1} {
		h, err := SignContent(s, "/", 200, "text/plain", nil, time.Unix(int64(at), 0))
		if err != nil {
			t.Fatal(err)
		}
		_, err = VerifyContent(s.Cert, "/", 200, "text/plain", nil, h)
		want := at >= s.Cert.NotBefore && at <= s.Cert.NotAfter
		if (err == nil) != want {
			t.Fatalf("at %d: %v", at, err)
		}
	}
}
func TestParseContentSigStrict(t *testing.T) {
	h, err := SignContent(csSess(t, 98), "/", 200, "text/plain", nil, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	fields := strings.Split(h, "; ")
	slices.Reverse(fields)
	if _, err := ParseContentSig(strings.Join(fields, "; ")); err != nil {
		t.Fatal(err)
	}
	for name, bad := range map[string]string{
		"missing": strings.TrimSuffix(h, "; "+fields[0]), "duplicate": strings.Replace(h, "c=", "h=", 1),
		"version": strings.Replace(h, "v=1", "v=2", 1), "hex-length": strings.Replace(h, "id=", "id=0", 1),
		"padding": h + "=", "extra": h + "; x=1", "short-signature": h[:len(h)-2],
		"newline": h + "\r\n", "timestamp": strings.Replace(h, "t=", "t=+", 1),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := ParseContentSig(bad); err == nil {
				t.Fatal("accepted")
			}
		})
	}
}
