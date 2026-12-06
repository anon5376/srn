package evlog

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"srn/internal/ident"
	"srn/internal/pqc"
)

func mk(t *testing.T) (string, *ident.Session) {
	r, _ := ident.NewRoot(pqc.SigHybFast, bytes.Repeat([]byte{9}, 32))
	s, _ := ident.NewSession(r, time.Hour)
	p := filepath.Join(t.TempDir(), "x.log")
	l, err := Open(p, "x", s)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 4; i++ {
		l.Append("payment", map[string]any{"units": 50 * (i + 1)})
	}
	l.Close()
	return p, s
}

func TestLogVerifiesAndDetectsTampering(t *testing.T) {
	p, _ := mk(t)
	if _, err := Read(p, pqc.DefaultPolicy()); err != nil {
		t.Fatal(err)
	}
	orig, _ := os.ReadFile(p)
	lines := strings.Split(strings.TrimSpace(string(orig)), "\n")
	cases := map[string]string{
		"edit a value":  strings.Replace(string(orig), `"units":100`, `"units":900`, 1),
		"delete a line": strings.Join(append(append([]string{}, lines[:2]...), lines[3:]...), "\n") + "\n",
		"reorder lines": strings.Join([]string{lines[0], lines[2], lines[1], lines[3], lines[4]}, "\n") + "\n",
		"truncate head": strings.Join(lines[1:], "\n") + "\n",
	}
	for name, body := range cases {
		os.WriteFile(p, []byte(body), 0o644)
		if _, err := Read(p, pqc.DefaultPolicy()); err == nil {
			t.Fatalf("%s: tampered log verified", name)
		}
	}
	// Re-signing an edited event with another key fails (actor/cert mismatch).
	r2, _ := ident.NewRoot(pqc.SigHybFast, bytes.Repeat([]byte{8}, 32))
	s2, _ := ident.NewSession(r2, time.Hour)
	p2 := filepath.Join(t.TempDir(), "y.log")
	l2, _ := Open(p2, "x", s2)
	l2.Append("payment", map[string]any{"units": 999})
	l2.Close()
	other, _ := os.ReadFile(p2)
	ol := strings.Split(strings.TrimSpace(string(other)), "\n")
	os.WriteFile(p, []byte(strings.Join([]string{lines[0], ol[1]}, "\n")+"\n"), 0o644)
	if _, err := Read(p, pqc.DefaultPolicy()); err == nil {
		t.Fatal("event from another author spliced in and verified")
	}
}
