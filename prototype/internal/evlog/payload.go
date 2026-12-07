package evlog

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
)

// MaxAuditData bounds one queued event. Startup and discovery records carry
// post-quantum certificates and cards (about 160-220 KiB in production logs)
// and verify-log needs them whole, so the cap sits well above that.
const MaxAuditData = 1 << 20

var ErrAuditSize = errors.New("audit data exceeds event limit")

// BodyMarker commits to the exact JSON bytes that would appear in Event.Data.
type BodyMarker struct {
	Truncated bool   `json:"truncated"`
	Bytes     int    `json:"bytes"`
	SHA256    string `json:"sha256"`
}

func MarkBody(body json.RawMessage) BodyMarker {
	sum := sha256.Sum256(body)
	return BodyMarker{true, len(body), hex.EncodeToString(sum[:])}
}

// QueueData takes an owned snapshot using the same json.Marshal encoding as
// Log.append. Remove the largest body first and retain the other if it fits.
func QueueData(kind string, data any) (json.RawMessage, bool, error) {
	raw, err := json.Marshal(data)
	if err != nil || len(raw) <= MaxAuditData {
		return raw, false, err
	}
	var bodies []string
	switch kind {
	case "request_served":
		bodies = []string{"params", "result"}
	case "request_sent":
		bodies = []string{"params"}
	case "response_received":
		// The optional judge verdict goes before the signed result.
		bodies = []string{"judge", "result"}
	default:
		return nil, false, ErrAuditSize
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return nil, false, err
	}
	if kind == "request_served" && len(fields[bodies[1]]) > len(fields[bodies[0]]) {
		bodies[0], bodies[1] = bodies[1], bodies[0]
	}
	size := len(raw)
	for _, key := range bodies {
		body := fields[key]
		if len(body) == 0 {
			continue
		}
		marker, err := json.Marshal(MarkBody(body))
		if err != nil {
			return nil, false, err
		}
		if len(marker) >= len(body) {
			continue
		}
		fields[key] = marker
		size -= len(body) - len(marker)
		if size <= MaxAuditData {
			raw, err = json.Marshal(fields)
			if err == nil && len(raw) > MaxAuditData {
				return nil, false, ErrAuditSize
			}
			return raw, true, err
		}
	}
	return nil, false, ErrAuditSize
}
