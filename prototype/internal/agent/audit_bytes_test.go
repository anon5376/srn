package agent

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"srn/internal/evlog"
	"srn/internal/pqc"
)

func TestAuditQueueOwnsBoundedData(t *testing.T) {
	q := newAuditQueue() // no consumer, just as when the disk writer stalls
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	for range 32 {
		backing := bytes.Repeat([]byte{' '}, 2<<20)
		copy(backing, `{ "question": "ok" }`)
		params := json.RawMessage(backing)
		q.submit("request_served", "request_served", map[string]any{"params": params})
	}
	// Fill the remaining byte budget before exhausting the event slots.
	body := strings.Repeat("x", 60<<10)
	for range auditCapacity {
		q.submit("request_served", "request_served", body)
	}
	runtime.GC()
	runtime.GC() // expire temporary encoder buffers in sync.Pool
	runtime.ReadMemStats(&after)
	growth := int64(after.HeapAlloc) - int64(before.HeapAlloc)
	retained := q.bytes.Load()
	t.Logf("retained heap delta %d bytes, charged %d bytes", growth, retained)
	if growth > 2*auditMaxBytes || retained <= auditMaxBytes-evlog.MaxAuditData || retained > auditMaxBytes {
		t.Fatalf("retained heap delta %d, charged %d", growth, retained)
	}
	if q.buckets["request_served"].queueFull.Load() == 0 || len(q.events) >= auditCapacity {
		t.Fatal("total byte limit did not refuse admission before the slot limit")
	}
}

func TestAuditSignedEncodingAndStop(t *testing.T) {
	path := filepath.Join(t.TempDir(), "node.log")
	l := evlog.New(path, "node", a7Session(t, 52))
	n := &Node{queue: newAuditQueue(), auditDone: make(chan struct{}), auditStop: make(chan string, 1)}
	params := json.RawMessage(` { "question": "<x>&", "context": "\u2028" } `)
	fixtures := []any{
		map[string]any{"req_id": "A&B", "params": params, "sig": []byte{0, 255}},
		struct{ Z, A string }{"<html>", "line\u2029next"},
		nil,
	}
	for _, d := range fixtures {
		if err := l.Append("direct", d); err != nil {
			t.Fatal(err)
		}
		n.observe("queued", d)
	}
	copy(params, bytes.Repeat([]byte{'x'}, len(params)))
	n.observe("request_served", map[string]any{"req_id": strings.Repeat("x", evlog.MaxAuditData)})
	n.auditStop <- "test"
	n.runAudit(l)
	v, err := evlog.Read(path, pqc.DefaultPolicy())
	if err != nil {
		t.Fatal(err)
	}
	direct, queued := v.Find("direct"), v.Find("queued")
	if len(queued) != len(fixtures) || len(direct) != len(fixtures) {
		t.Fatal("missing signed records")
	}
	for i := range direct {
		if !bytes.Equal(direct[i].Data, queued[i].Data) {
			t.Fatalf("signed data differs: direct %s, queued %s", direct[i].Data, queued[i].Data)
		}
	}
	drops := v.Find("audit_observations_dropped")
	var d auditDrops
	if len(drops) != 1 || json.Unmarshal(drops[0].Data, &d) != nil || d.Count != 1 || d.ByType["request_served"] != 1 {
		t.Fatal("oversized metadata must cause a counted drop")
	}
	n.observe("claim_failed", nil)
	var late auditDrops
	n.queue.collect(&late)
	if late.Count != 1 || late.ByType["claim_failed"] != 1 || len(n.queue.events) != 0 || len(n.queue.diagnostics) != 0 || n.queue.bytes.Load() != 0 {
		t.Fatalf("post-stop submission stranded or uncounted: %+v", late)
	}
}
