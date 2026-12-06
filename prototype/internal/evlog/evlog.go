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
	"sync"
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
	mu   sync.Mutex
	f    *os.File
	s    *ident.Session
	name string
	seq  uint64
	prev string
}

// Open creates the log and writes the "log_open" event containing the session cert.
func Open(path, name string, s *ident.Session) (*Log, error) {
	f, err := os.Create(path)
	if err != nil {
		return nil, err
	}
	l := &Log{f: f, s: s, name: name, prev: hex.EncodeToString(make([]byte, 32))}
	return l, l.Append("log_open", map[string]any{"cert": s.Cert.Encode(), "root_suite": pqc.SuiteName(s.Cert.RootSuite)})
}

func (l *Log) Append(typ string, data any) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	d, err := json.Marshal(data)
	if err != nil {
		return err
	}
	e := Event{Seq: l.seq, Time: time.Now().UTC().Format(time.RFC3339Nano), Actor: l.s.ID().String(), Name: l.name, Type: typ, Data: d, Prev: l.prev}
	h := e.digest()
	e.Hash = hex.EncodeToString(h[:])
	e.Sig, err = l.s.Sign("event", h[:])
	if err != nil {
		return err
	}
	b, _ := json.Marshal(e)
	if _, err := l.f.Write(append(b, '\n')); err != nil {
		return err
	}
	l.f.Sync()
	l.seq++
	l.prev = e.Hash
	return nil
}

func (l *Log) Close() error { return l.f.Close() }

// Verified is a verified log: its events and the certified identity of its author.
type Verified struct {
	Path   string
	Name   string
	Cert   *ident.SessionCert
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
	v := &Verified{Path: path}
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
		if e.Seq == 0 {
			var d struct {
				Cert []byte `json:"cert"`
			}
			if e.Type != "log_open" || json.Unmarshal(e.Data, &d) != nil {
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
			v.Cert, v.Name = c, e.Name
		}
		if u := uint64(ts.Unix()); u < v.Cert.NotBefore || u > v.Cert.NotAfter {
			return nil, fmt.Errorf("%s: event %d: outside the session cert's validity", path, e.Seq)
		}
		if e.Actor != v.Cert.ID().String() {
			return nil, fmt.Errorf("%s: event %d: actor mismatch", path, e.Seq)
		}
		if err := ident.VerifySession(v.Cert.SessionPub, "event", h[:], e.Sig); err != nil {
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
