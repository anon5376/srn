package verify

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"srn/internal/evlog"
)

func TestTruncatedBodiesRequireMatchingPeerEvidence(t *testing.T) {
	full, err := json.Marshal(map[string]string{"text": strings.Repeat("<x>", 1<<17)})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		kind string
		keys []string
	}{
		{"request_sent", []string{"params"}},
		{"response_received", []string{"result"}},
		{"request_served", []string{"params", "result"}},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			d := map[string]any{"req_id": "q1"}
			for _, k := range tc.keys {
				d[k] = json.RawMessage(full)
			}
			raw, changed, err := evlog.QueueData(tc.kind, d)
			if err != nil || !changed || len(raw) > evlog.MaxAuditData {
				t.Fatal(len(raw), changed, err)
			}
			var fields map[string]json.RawMessage
			if err := json.Unmarshal(raw, &fields); err != nil {
				t.Fatal(err)
			}
			for _, k := range tc.keys {
				marker := fields[k]
				if !bytes.Equal(resolveBody(marker, full), full) {
					t.Fatalf("%s: original body not recovered", k)
				}
				different := bytes.Clone(full)
				different[2] = 'n'
				for _, peer := range []json.RawMessage{nil, marker, different} {
					if resolveBody(marker, peer) != nil {
						t.Fatalf("%s: accepted missing or inconsistent peer evidence", k)
					}
				}
			}
		})
	}
}

// Production startup and discovery records (160-220 KiB) and a response with an
// oversized judge verdict keep the evidence verify-log needs.
func TestQueueDataKeepsIdentityAndReceiptEvidence(t *testing.T) {
	card := strings.Repeat("A", 220<<10)
	for _, kind := range []string{"node_start", "discovered"} {
		raw, changed, err := evlog.QueueData(kind, map[string]any{"card": card})
		if err != nil || changed || !bytes.Contains(raw, []byte(card)) {
			t.Fatalf("%s: production-size record not kept whole (changed=%v err=%v)", kind, changed, err)
		}
	}
	d := map[string]any{"req_id": "q1", "result": map[string]string{"answer": "ok"}, "receipt_sig_valid": true, "schema_valid": true,
		"judge": map[string]string{"reason": strings.Repeat("v", 2<<20)}}
	raw, changed, err := evlog.QueueData("response_received", d)
	if err != nil || !changed {
		t.Fatal(changed, err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	if string(fields["result"]) != `{"answer":"ok"}` || string(fields["receipt_sig_valid"]) != "true" || !bytes.Contains(fields["judge"], []byte(`"truncated":true`)) {
		t.Fatalf("judge was not trimmed first: %s", raw)
	}
}
