// Package evlog is a per-node, append-only, hash-linked event log in which every
// entry is signed by the node's root-certified ML-DSA-65 session key. A third
// party verifies it with nothing but the log files and the chain dump.
package evlog

import (
	"bufio"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"srn/internal/ident"
	"srn/internal/pqc"
)

type Event struct {
	Seq   uint64          `json:"seq"`
	Time  string          `json:"time"`
	Actor string          `json:"actor"`
	Name  string          `json:"name"` // human label: agent-a, relay, ...
	Type  string          `json:"type"`
	Data  json.RawMessage `json:"data"`
	Prev  string          `json:"prev"`
	Hash  string          `json:"hash"`
	Sig   []byte          `json:"sig"`
}

func (e *Event) digest() [32]byte {
	return pqc.H("SRN-Event", []byte(fmt.Sprint(e.Seq)), []byte(e.Time), []byte(e.Actor), []byte(e.Name), []byte(e.Type), e.Data, []byte(e.Prev))
}

type Log struct {
	mu sync.Mutex
	f  interface {
		WriteAt([]byte, int64) (int, error)
		Truncate(int64) error
		Sync() error
		Close() error
	}
	path            string
	space           func(string) (uint64, uint64, error)
	limit           int64
	previousSegment string
	closed          bool
	offset          int64
	dirty           bool
	pending         atomic.Pointer[ident.Session]
	root            ident.ID
	s               *ident.Session
	name            string
	seq             uint64
	prev            string
}

var ErrLowDisk = errors.New("audit disk reserve reached")

// New defers all filesystem work to the first writer.
func New(path, name string, s *ident.Session) *Log {
	return &Log{path: path, name: name, s: s, root: s.ID(), space: diskSpace, limit: 512 << 20}
}

func Open(path, name string, s *ident.Session) (*Log, error) {
	l := New(path, name, s)
	if err := l.Recover(); err != nil {
		l.Close()
		return nil, err
	}
	return l, nil
}

func (l *Log) guard(size int64) error {
	available, total, err := l.space(filepath.Dir(l.path))
	if err != nil {
		return err
	}
	reserve := max(uint64(1<<30), total/20)
	if available < reserve || available-reserve < uint64(size) {
		return ErrLowDisk
	}
	return nil
}

func (l *Log) startSegment() error {
	if l.closed {
		return os.ErrClosed
	}
	if l.f == nil {
		// Resolve an existing log link before checking its volume or renaming
		// a full segment. A dangling link cannot identify the target volume.
		if info, err := os.Lstat(l.path); err == nil && info.Mode()&os.ModeSymlink != 0 {
			target, err := filepath.EvalSymlinks(l.path)
			if err != nil {
				return err
			}
			l.path = target
		}
		if err := l.guard(0); err != nil {
			return err
		}
		f, err := os.Create(l.path)
		if err != nil {
			return err
		}
		l.f = f
	}
	if l.seq != 0 {
		return nil
	}
	l.prev = hex.EncodeToString(make([]byte, 32))
	header := map[string]any{"cert": l.s.Cert.Encode(), "root_suite": pqc.SuiteName(l.s.Cert.RootSuite)}
	if l.previousSegment != "" {
		header["previous_segment"] = l.previousSegment
	}
	return l.append("log_open", header)
}

func (l *Log) Append(typ string, data any) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := l.recover(); err != nil {
		return err
	}
	return l.append(typ, data)
}

// StageSigner records the latest certified signer without waiting on the log writer.
// The next append or recovery writes its certificate before any ordinary event.
func (l *Log) StageSigner(s *ident.Session) error {
	if s.ID() != l.root {
		return errors.New("event log: different root")
	}
	l.pending.Store(s)
	return nil
}

func (l *Log) Rotate(s *ident.Session) error {
	if err := l.StageSigner(s); err != nil {
		return err
	}
	return l.Recover()
}

func (l *Log) Recover() error { l.mu.Lock(); defer l.mu.Unlock(); return l.recover() }
func (l *Log) recover() error {
	// After a prolonged disk outage the original signer can have expired.
	if l.seq == 0 {
		if next := l.pending.Load(); next != nil {
			l.s = next
		}
	}
	if err := l.startSegment(); err != nil {
		return err
	}
	s := l.pending.Load()
	if s == nil || s == l.s {
		return nil
	}
	old := l.s
	l.s = s
	if err := l.append("session_renewed", map[string]any{"cert": s.Cert.Encode()}); err != nil {
		l.s = old
		return err
	}
	l.pending.CompareAndSwap(s, nil)
	return nil
}

func (l *Log) append(typ string, data any) error {
	now := time.Now().UTC()
	if uint64(now.Unix()) > l.s.Cert.NotAfter {
		return errors.New("event log: expired signer")
	}
	d, err := json.Marshal(data)
	if err != nil {
		return err
	}
	e := Event{Seq: l.seq, Time: now.Format(time.RFC3339Nano), Actor: l.s.ID().String(), Name: l.name, Type: typ, Data: d, Prev: l.prev}
	h := e.digest()
	e.Hash = hex.EncodeToString(h[:])
	e.Sig, err = l.s.Sign("event", h[:])
	if err != nil {
		return err
	}
	b, _ := json.Marshal(e)
	size := int64(len(b) + 1)
	if err := l.guard(size); err != nil {
		return err
	}
	if size > l.limit {
		return errors.New("audit event exceeds segment limit")
	}
	// Roll back a partial or unsynced record before it can become the
	// predecessor segment's tail.
	if l.dirty {
		if err := l.f.Truncate(l.offset); err != nil {
			return err
		}
		l.dirty = false
	}
	if l.offset > l.limit-size {
		// Do not rotate a segment containing only its header for an oversized event.
		if l.seq <= 1 {
			return errors.New("audit event plus header exceeds segment limit")
		}
		if err := l.rotateFile(); err != nil {
			return err
		}
		if err := l.startSegment(); err != nil {
			return err
		}
		return l.append(typ, json.RawMessage(d))
	}
	l.dirty = true
	b = append(b, '\n')
	if _, err := l.f.WriteAt(b, l.offset); err != nil {
		return err
	}
	if err := l.f.Sync(); err != nil {
		return err
	}
	l.offset += int64(len(b))
	l.dirty = false
	l.seq++
	l.prev = e.Hash
	return nil
}

func (l *Log) rotateFile() error {
	// Close before rename for Windows. A failed rename reopens the same
	// segment at its committed offset, without truncating the existing log.
	if err := l.f.Close(); err != nil {
		return err
	}
	if err := os.Rename(l.path, l.path+".prev"); err != nil {
		f, openErr := os.OpenFile(l.path, os.O_WRONLY, 0)
		if openErr != nil {
			l.closed = true
			return errors.Join(err, openErr)
		}
		l.f = f
		return err
	}
	l.previousSegment = l.prev
	l.f = nil
	l.seq = 0
	l.offset = 0
	l.dirty = false
	return nil
}

func (l *Log) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return nil
	}
	l.closed = true
	if l.f != nil {
		return l.f.Close()
	}
	return nil
}

// Verified is a verified log: its events and the certified identity of its author.
type Verified struct {
	Path   string
	Name   string
	Cert   *ident.SessionCert
	certs  map[uint64]*ident.SessionCert
	Events []Event
}

// Read verifies hash links, signatures and that the first event carries the cert.
func Read(path string, pol *pqc.Policy) (*Verified, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 64<<20)
	v := &Verified{Path: path, certs: make(map[uint64]*ident.SessionCert)}
	var active *ident.SessionCert
	prev := hex.EncodeToString(make([]byte, 32))
	var last time.Time
	for sc.Scan() {
		var e Event
		if err := json.Unmarshal(sc.Bytes(), &e); err != nil {
			return nil, fmt.Errorf("%s: line %d: %w", path, len(v.Events)+1, err)
		}
		if e.Seq != uint64(len(v.Events)) || e.Prev != prev {
			return nil, fmt.Errorf("%s: event %d: broken hash chain / sequence", path, e.Seq)
		}
		h := e.digest()
		if hex.EncodeToString(h[:]) != e.Hash {
			return nil, fmt.Errorf("%s: event %d: hash mismatch (tampered)", path, e.Seq)
		}
		ts, err := time.Parse(time.RFC3339Nano, e.Time)
		if err != nil {
			return nil, fmt.Errorf("%s: event %d: bad time", path, e.Seq)
		}
		if ts.Before(last) {
			return nil, fmt.Errorf("%s: event %d: time goes backwards", path, e.Seq)
		}
		last = ts
		if e.Seq == 0 || e.Type == "session_renewed" {
			var d struct {
				Cert []byte `json:"cert"`
			}
			if (e.Seq == 0 && e.Type != "log_open") || json.Unmarshal(e.Data, &d) != nil {
				return nil, fmt.Errorf("%s: first event must be log_open", path)
			}
			c, err := ident.DecodeCert(d.Cert)
			if err != nil {
				return nil, err
			}
			// Validity is checked at the event's own timestamp.
			if err := c.Verify(uint64(ts.Unix()), pol); err != nil {
				return nil, fmt.Errorf("%s: cert: %w", path, err)
			}
			if e.Seq == 0 {
				v.Cert, v.Name = c, e.Name
			} else if c.ID() != v.Cert.ID() {
				return nil, errors.New("event log: renewal changed root")
			}
			active = c
			v.certs[c.Serial] = c
		}
		if u := uint64(ts.Unix()); u < active.NotBefore || u > active.NotAfter {
			return nil, fmt.Errorf("%s: event %d: outside the session cert's validity", path, e.Seq)
		}
		if e.Actor != v.Cert.ID().String() {
			return nil, fmt.Errorf("%s: event %d: actor mismatch", path, e.Seq)
		}
		if err := ident.VerifySession(active.SessionPub, "event", h[:], e.Sig); err != nil {
			return nil, fmt.Errorf("%s: event %d: bad signature", path, e.Seq)
		}
		v.Events = append(v.Events, e)
		prev = e.Hash
	}
	if len(v.Events) == 0 {
		return nil, errors.New(path + ": empty log")
	}
	return v, sc.Err()
}

// Find returns events of a type.
func (v *Verified) Find(typ string) []Event {
	var out []Event
	for _, e := range v.Events {
		if e.Type == typ {
			out = append(out, e)
		}
	}
	return out
}

// VerifySignature verifies a connection-bound artifact at its logged time. Logs
// written before session rotation was supported do not contain a signer serial.
func (v *Verified) VerifySignature(e Event, serial *uint64, purpose string, body, sig []byte) bool {
	cert := v.Cert
	if serial != nil {
		cert = v.certs[*serial]
	}
	ts, err := time.Parse(time.RFC3339Nano, e.Time)
	return err == nil && cert != nil && uint64(ts.Unix()) >= cert.NotBefore && uint64(ts.Unix()) <= cert.NotAfter && ident.VerifySession(cert.SessionPub, purpose, body, sig) == nil
}

// ReadRetained verifies both retained segments when the current signed header
// names a predecessor. A .prev from a different run is ignored.
func ReadRetained(path string, pol *pqc.Policy) (*Verified, error) {
	current, err := Read(path, pol)
	if err != nil {
		return nil, err
	}
	var header struct {
		Previous string `json:"previous_segment"`
	}
	if err := json.Unmarshal(current.Events[0].Data, &header); err != nil {
		return nil, err
	}
	if header.Previous == "" {
		return current, nil
	}
	target, err := filepath.EvalSymlinks(path)
	if err != nil {
		return nil, err
	}
	prev, err := Read(target+".prev", pol)
	if err != nil {
		return nil, err
	}
	tail := prev.Events[len(prev.Events)-1]
	if tail.Hash != header.Previous || prev.Name != current.Name || prev.Cert.ID() != current.Cert.ID() {
		return nil, errors.New("audit segment predecessor mismatch")
	}
	end, _ := time.Parse(time.RFC3339Nano, tail.Time)
	start, _ := time.Parse(time.RFC3339Nano, current.Events[0].Time)
	if start.Before(end) {
		return nil, errors.New("audit segment time goes backwards")
	}
	for serial, cert := range prev.certs {
		current.certs[serial] = cert
	}
	current.Cert = prev.Cert
	current.Events = append(prev.Events, current.Events...)
	return current, nil
}
