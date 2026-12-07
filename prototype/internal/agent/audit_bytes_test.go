package agent

import (
	"encoding/json"
	"strings"
	"testing"
)

// A stalled writer must never let queued audit data grow past auditMaxBytes,
// even when every event carries a huge payload (review: request_served params
// up to the 16 MiB RPC line limit).
func TestAuditQueueBytesBounded(t *testing.T) {
	q := newAuditQueue()
	big := strings.Repeat("x", 4<<20) // 4 MiB per event
	for i := 0; i < 1000; i++ {
		q.submit("request_served", "request_served", map[string]any{"params": big, "i": i})
	}
	if got := q.bytes.Load(); got > auditMaxBytes {
		t.Fatalf("queued bytes %d exceed cap %d", got, auditMaxBytes)
	}
	if len(q.events) == 0 {
		t.Fatal("expected some events queued (as truncated summaries)")
	}
	e := <-q.events
	raw, _ := json.Marshal(e.data)
	if len(raw) > auditMaxEvent || !strings.Contains(string(raw), `"truncated":true`) {
		t.Fatalf("oversized event not summarized: %d bytes", len(raw))
	}
	// Many small events: the count cap (auditCapacity) still applies and drops are counted.
	q2 := newAuditQueue()
	for i := 0; i < 10*auditCapacity; i++ {
		q2.submit("request_served", "request_served", map[string]any{"i": i})
	}
	if len(q2.events) > auditCapacity {
		t.Fatalf("queue length %d over capacity", len(q2.events))
	}
	if q2.buckets["request_served"].queueFull.Load() == 0 {
		t.Fatal("drops were not counted")
	}
}
