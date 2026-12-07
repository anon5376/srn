package verify

import (
	"encoding/json"
	"testing"

	"srn/internal/evlog"
)

func wire(first string, magic bool) evlog.Event {
	b, _ := json.Marshal(map[string]any{"dir": "in", "first_bytes": first, "srn_magic": magic})
	return evlog.Event{Type: "wire", Data: b}
}

// An opening that sent nothing spoke no protocol and is reported apart; any
// non-SRN byte still counts against the check.
func TestWireCountsEmptyVersusNonSRN(t *testing.T) {
	a := map[string]*actor{"x": {log: &evlog.Verified{Events: []evlog.Event{
		wire("0000066253524e2f302e3100", true), wire("", false),
	}}}}
	if total, srn, empty := WireCounts(a); total != 1 || srn != 1 || empty != 1 {
		t.Fatalf("got total=%d srn=%d empty=%d", total, srn, empty)
	}
	a["y"] = &actor{log: &evlog.Verified{Events: []evlog.Event{wire("16030100", false)}}} // a TLS ClientHello start
	a["x"].log.Events = append(a["x"].log.Events, evlog.Event{Type: "audit_observations_dropped", Data: json.RawMessage(`{"count":9,"wire_srn":3,"wire_other":2,"wire_empty":4}`)})
	if total, srn, empty := WireCounts(a); total != 7 || srn != 4 || empty != 5 {
		t.Fatalf("non-SRN bytes must fail the check: total=%d srn=%d", total, srn)
	}
}
