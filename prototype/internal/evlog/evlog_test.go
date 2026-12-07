package evlog

import (
	"bytes"
	"errors"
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

type failedSync struct {
	*os.File
	fail bool
}

func (f *failedSync) Sync() error {
	if f.fail {
		return os.ErrPermission
	}
	return f.File.Sync()
}

func TestRenewalRecoversFailedSyncWithoutDuplicateEvent(t *testing.T) {
	root, _ := ident.NewRoot(pqc.SigHybFast, bytes.Repeat([]byte{7}, 32))
	first, _ := ident.NewSession(root, time.Hour)
	next, _ := ident.NewSession(root, time.Hour)
	path := filepath.Join(t.TempDir(), "events")
	l, err := Open(path, "site", first)
	if err != nil {
		t.Fatal(err)
	}
	f := &failedSync{l.f.(*os.File), true}
	l.f = f
	if err := l.Rotate(next); err != os.ErrPermission {
		t.Fatalf("sync error lost: %v", err)
	}
	if err := l.Append("payment", nil); err == nil {
		t.Fatal("advanced chain after failed sync")
	}
	f.fail = false
	if err := l.Recover(); err != nil {
		t.Fatal(err)
	}
	if err := l.Append("recovered", nil); err != nil {
		t.Fatal(err)
	}
	l.Close()
	log, err := Read(path, pqc.DefaultPolicy())
	if err != nil || len(log.Events) != 3 || log.Events[1].Type != "session_renewed" || log.certs[next.Cert.Serial] == nil {
		t.Fatal("recovered chain failed", err)
	}
}

type stalledSync struct {
	*os.File
	entered, release chan struct{}
}

func (f *stalledSync) Sync() error {
	select {
	case <-f.entered:
	default:
		close(f.entered)
	}
	<-f.release
	return f.File.Sync()
}
func TestRenewalStagesSignerWhileAuditSyncStalls(t *testing.T) {
	root, _ := ident.NewRoot(pqc.SigHybFast, bytes.Repeat([]byte{12}, 32))
	old, _ := ident.NewSession(root, time.Hour)
	next, _ := ident.NewSession(root, time.Hour)
	path := filepath.Join(t.TempDir(), "events")
	l, err := Open(path, "site", old)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	f := &stalledSync{l.f.(*os.File), make(chan struct{}), make(chan struct{})}
	l.f = f
	done := make(chan error, 1)
	go func() { done <- l.Append("in_flight", nil) }()
	<-f.entered
	staged := make(chan error, 1)
	go func() { staged <- l.StageSigner(next) }()
	select {
	case err := <-staged:
		close(f.release)
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		close(f.release)
		t.Fatal("network signer transition waited for audit sync")
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if err := l.Recover(); err != nil {
		t.Fatal(err)
	}
	v, err := Read(path, pqc.DefaultPolicy())
	if err != nil || len(v.Find("session_renewed")) != 1 {
		t.Fatal("transition missing after recovery", err)
	}
}

func TestDiskReserveAndBoundedRotation(t *testing.T) {
	_, s := mk(t)
	path := filepath.Join(t.TempDir(), "node.log")
	l := New(path, "node", s)
	defer l.Close()
	var total, available uint64
	l.space = func(dir string) (uint64, uint64, error) {
		if dir != filepath.Dir(path) {
			t.Fatalf("disk lookup on %q", dir)
		}
		return available, total, nil
	}
	for _, capacity := range []uint64{4 << 30, 100 << 30} {
		total = capacity
		available = max(uint64(1<<30), total/20) - 1
		if err := l.Append("paused", nil); !errors.Is(err, ErrLowDisk) {
			t.Fatalf("capacity %d: %v", total, err)
		}
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatal("created a file below reserve", err)
		}
	}
	available = total
	if err := l.Append("before", nil); err != nil {
		t.Fatal(err)
	}
	before := l.offset
	available = total/20 + 1
	if err := l.Append("crosses_reserve", nil); !errors.Is(err, ErrLowDisk) || l.offset != before {
		t.Fatal("write crossed reserve", err, l.offset)
	}
	available = total
	l.limit = before + 1000
	for range 5 {
		if err := l.Append("after", nil); err != nil {
			t.Fatal(err)
		}
	}
	for _, p := range []string{path, path + ".prev"} {
		st, err := os.Stat(p)
		if err != nil || st.Size() > l.limit {
			t.Fatal("segment size", st, err)
		}
	}
	v, err := ReadRetained(path, pqc.DefaultPolicy())
	if err != nil || len(v.Find("after")) != 2 || len(v.Find("crosses_reserve")) != 0 {
		t.Fatal("retained segment contents", err)
	}
	files, err := os.ReadDir(filepath.Dir(path))
	if err != nil || len(files) != 2 {
		t.Fatal("rotation exceeded two files", files, err)
	}
}
