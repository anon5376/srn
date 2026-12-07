package agent

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"srn/internal/evlog"
)

// One FIFO preserves admission order. Diagnostics can occupy at most 256
// slots, leaving capacity for evidence even when the writer is stalled.
const auditCapacity = 288
const auditReserved = 32

// The byte charge includes the backing array until Append finishes.
const auditMaxBytes = 16 << 20

type auditEvent struct {
	kind      string
	data      json.RawMessage
	bucket    *auditBucket
	truncated bool
}

type auditBucket struct {
	priority   bool
	queueFull  atomic.Uint64
	lowDisk    atomic.Uint64
	writeError atomic.Uint64
}
type auditQueue struct {
	admission   sync.RWMutex // stop excludes sends before the final drain
	stopped     bool
	events      chan auditEvent
	diagnostics chan struct{}
	bytes       atomic.Int64
	buckets     map[string]*auditBucket // immutable after construction
}

func newAuditQueue() *auditQueue {
	q := &auditQueue{events: make(chan auditEvent, auditCapacity), diagnostics: make(chan struct{}, auditCapacity-auditReserved), buckets: make(map[string]*auditBucket)}
	for _, kind := range strings.Fields(`node_start chain_connected tx_received peer_dropped reorg store_error peer_evicted peer_added branch_pushed sync_reject synced
 nat_endpoint card_published discovered relay_handshake e2e_handshake circuit_open circuit_closed channel_open_submitted channel_open_confirmed channel_accepted
 request_sent request_served response_received relay_payment relay_payment_accepted relay_payment_rejected claim_confirmed circuit_abort inbound_circuit brain_error session_close_requested
 block_mined initial_sync web_ready`) {
		q.buckets[kind] = &auditBucket{priority: true}
	}
	for _, kind := range strings.Fields(`other wire_srn wire_empty wire_other node_stop brain_questions bridge bridge_error card_publish_failed chain_loaded chain_reconnected chain_unreachable
 circuit_refused claim_abandoned claim_deadline_reached claim_failed claim_reconciled claim_reverted claim_skipped claim_submitted claim_watch_restore_failed claim_watch_resumed
 claim_watch_waiting dht_rejected_name_record dht_rejected_record dht_replica_files_skipped dht_version_cleanup_failed dht_version_unavailable
 e2e_handshake_failed identity_refresh_failed mining_stopped note payee_retired recover_claim recover_rejected request_failed response_rejected seed_refresh_failed
 session_closed session_parked settled sync_waiting token_quarantined token_restored web_manifest_error web_request web_sign_error web_upstream_error`) {
		q.buckets[kind] = &auditBucket{}
	}
	return q
}

func (q *auditQueue) submit(kind, key string, data any) {
	b := q.buckets[key]
	if b == nil {
		b = q.buckets["other"]
	}
	q.admission.RLock()
	defer q.admission.RUnlock()
	if q.stopped {
		b.queueFull.Add(1)
		return
	}
	raw, truncated, err := evlog.QueueData(kind, data)
	if err != nil {
		if errors.Is(err, evlog.ErrAuditSize) {
			b.queueFull.Add(1)
		} else {
			b.writeError.Add(1)
		}
		return
	}
	size := int64(cap(raw))
	if q.bytes.Add(size) > auditMaxBytes {
		q.bytes.Add(-size)
		b.queueFull.Add(1)
		return
	}
	if !b.priority {
		select {
		case q.diagnostics <- struct{}{}:
		default:
			q.bytes.Add(-size)
			b.queueFull.Add(1)
			return
		}
	}
	select {
	case q.events <- auditEvent{kind, raw, b, truncated}:
	default:
		if !b.priority {
			<-q.diagnostics
		}
		q.bytes.Add(-size)
		b.queueFull.Add(1)
	}
}

func (n *Node) observe(kind string, data any) {
	if n.queue != nil {
		n.queue.submit(kind, kind, data)
	}
}

type auditDrops struct {
	Truncated  uint64            `json:"truncated,omitempty"`
	Count      uint64            `json:"count"`
	Required   uint64            `json:"required"`
	LowDisk    uint64            `json:"low_disk"`
	WriteError uint64            `json:"write_error"`
	SRN        uint64            `json:"wire_srn"`
	Other      uint64            `json:"wire_other"`
	Empty      uint64            `json:"wire_empty"`
	ByType     map[string]uint64 `json:"by_type"`
}

func (q *auditQueue) collect(d *auditDrops) {
	for kind, b := range q.buckets {
		low, failed := b.lowDisk.Swap(0), b.writeError.Swap(0)
		count := b.queueFull.Swap(0) + low + failed
		if count == 0 {
			continue
		}
		if d.ByType == nil {
			d.ByType = make(map[string]uint64)
		}
		d.LowDisk += low
		d.WriteError += failed
		d.Count += count
		if b.priority {
			d.Required += count
		}
		switch kind {
		case "wire_srn":
			d.SRN += count
			kind = "wire"
		case "wire_other":
			d.Other += count
			kind = "wire"
		case "wire_empty":
			d.Empty += count
			kind = "wire"
		}
		d.ByType[kind] += count
	}
}

func (n *Node) maintainAudit() { n.runAudit(n.Log) }

type auditWriter interface {
	Append(string, any) error
	Close() error
	Recover() error
}

func (n *Node) runAudit(log auditWriter) {
	defer close(n.auditDone)
	defer log.Close()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	var drops auditDrops
	report := func() {
		n.queue.collect(&drops)
		if (drops.Count > 0 || drops.Truncated > 0) && log.Append("audit_observations_dropped", drops) == nil {
			drops = auditDrops{}
		}
	}
	write := func(e auditEvent) {
		if !e.bucket.priority {
			<-n.queue.diagnostics
		}
		defer n.queue.bytes.Add(-int64(cap(e.data)))
		if err := log.Append(e.kind, e.data); err != nil {
			if errors.Is(err, evlog.ErrLowDisk) {
				e.bucket.lowDisk.Add(1)
			} else {
				e.bucket.writeError.Add(1)
			}
		} else if e.truncated {
			drops.Truncated++
		}
	}
	for {
		select {
		case e := <-n.queue.events:
			write(e)
		case <-n.audit:
			_ = log.Recover()
		case <-ticker.C:
			_ = log.Recover()
			report()
		case result := <-n.auditStop:
			n.queue.admission.Lock()
			n.queue.stopped = true
			n.queue.admission.Unlock()
			for len(n.queue.events) > 0 {
				write(<-n.queue.events)
			}
			// A node_stop marker confirms that the final counts reached the log.
			report()
			if drops.Count != 0 || drops.Truncated != 0 {
				fmt.Fprintf(os.Stderr, "audit close: unrecorded drops: %+v\n", drops)
			} else if err := log.Append("node_stop", map[string]any{"error": result}); err != nil {
				fmt.Fprintln(os.Stderr, "audit close:", err)
			}
			return
		}
	}
}
