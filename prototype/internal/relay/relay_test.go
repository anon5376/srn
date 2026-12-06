package relay

import (
	"errors"
	"sync"
	"testing"
)

func TestMeterPaidBytesNoWrap(t *testing.T) {
	m := NewMeter(20, 1<<40, 1024)
	m.PaidUnits = 1 << 20 // units*unit*1024 = 2^70: wraps to 0 in uint64
	if got := m.paidBytes(); got < 1<<50 {
		t.Fatalf("paidBytes wrapped: %d", got)
	}
}

// A7 Medium 11: empty cells add nothing to the payload counter, so a byte-only
// cap let a payer queue unbounded cell descriptors under backpressure. The
// queue must refuse (overrun while starved) once it holds MaxQueuedCells cells
// or their charged cost reaches MaxQueued.
func TestCellQueueBoundsCellCount(t *testing.T) {
	m := NewMeter(20, 1, 1024)
	m.starved = true // forwarder waits for credit: a full queue is an overrun, not a wait
	q := &cellQueue{}
	q.cond = sync.NewCond(&q.mu)
	n := 0
	for ; n < 10*MaxQueuedCells; n++ {
		if ok, overrun := q.push([]byte{}, m); !ok {
			if !overrun {
				t.Fatal("refused without overrun")
			}
			break
		}
	}
	if n > MaxQueuedCells {
		t.Fatalf("queued %d empty cells, cap %d", n, MaxQueuedCells)
	}
	if q.bytes > MaxQueued {
		t.Fatalf("queue charge %d exceeds MaxQueued %d", q.bytes, MaxQueued)
	}
	for i := 0; i < n; i++ {
		if _, ok := q.pop(); !ok {
			t.Fatal("pop failed")
		}
	}
	if q.bytes != 0 {
		t.Fatalf("charge not returned on pop: %d", q.bytes)
	}
}

// A7 High 3 (relay side): the meter records a reservation covering every byte
// before it forwards it, and forwards nothing it could not record.
func TestMeterReservesBeforeForwarding(t *testing.T) {
	m := NewMeter(20, 1000, 256<<10)
	m.PaidUnits = 1 << 20
	var reserved uint64
	calls := 0
	m.Reserve = func(total uint64) error { reserved = total; calls++; return nil }
	for i := 0; i < 100; i++ {
		if err := m.admit(16<<10, i%2 == 0, nil); err != nil {
			t.Fatal(err)
		}
		if up, down, _ := m.Snapshot(); up+down > reserved {
			t.Fatalf("forwarded %d bytes with only %d reserved", up+down, reserved)
		}
	}
	if calls > 100*(16<<10)/ReserveChunk+1 {
		t.Fatalf("%d reservations for %d bytes: not chunked", calls, 100*(16<<10))
	}
	m.Reserve = func(uint64) error { return errors.New("disk full") }
	up, down, _ := m.Snapshot()
	if err := m.admit(ReserveChunk+1, true, nil); err == nil {
		t.Fatal("forwarded past the reservation without recording it")
	}
	if u2, d2, _ := m.Snapshot(); u2+d2 != up+down {
		t.Fatal("bytes counted although the reservation failed")
	}
}

// A7 R2: at a MaxUint64 limit (free relay) a saturated total compared equal and
// let Up/Down wrap. The checked total must refuse a byte past 2^64-1 at once
// and leave the counters unchanged.
func TestMeterAdmitByteTotalNoWrap(t *testing.T) {
	m := NewMeter(0, 1, 1024) // price 0: limit is MaxUint64
	m.Up, m.Down = ^uint64(0)-5, 4
	if err := m.admit(1, true, nil); err != nil {
		t.Fatalf("the last representable byte must fit: %v", err)
	}
	if err := m.admit(1, false, nil); err == nil || m.Up != ^uint64(0)-4 || m.Down != 4 {
		t.Fatalf("admitted past 2^64-1: err %v, up %d, down %d", err, m.Up, m.Down)
	}
	m.Up, m.Down = ^uint64(0), 1
	if err := m.admit(0, true, nil); err == nil {
		t.Fatal("a counter pair already past 2^64-1 was admitted")
	}
}
