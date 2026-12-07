// Package relay implements SRN circuits A -> R -> B. A and R share an SRN
// session; R and B share another; A and B run an end-to-end SRN handshake
// inside the tunnel, so R only sees ciphertext. Cells on the A-R session:
//
//	'D' + bytes   tunnel data (both directions)
//	'P' + JSON    payment token for R (A -> R)
//	'N' + JSON    notice from R (R -> A), e.g. credit exhausted
//
// R charges per KiB of tunnel payload in both directions and extends at most
// CreditWindow unpaid bytes (spec §8 fair-exchange bound).
package relay

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"math/big"
	"math/bits"
	"sync"
	"time"

	"srn/internal/pay"
	"srn/internal/transport"
)

type OpenReq struct {
	WantLegExpiry  bool   `json:"want_leg_expiry,omitempty"`
	TargetID       string `json:"target_id"`
	TargetEndpoint string `json:"target_endpoint"`
	Cid            string `json:"cid"` // A->R channel
}

// Meter tracks bytes and payments for one circuit (relay side).
type Meter struct {
	mu           sync.Mutex
	cond         *sync.Cond
	Up, Down     uint64 // bytes A->B, B->A
	PaidUnits    uint64
	PricePerKiB  uint64 // base units per KiB
	Unit         uint64 // channel unit (base units)
	CreditWindow uint64
	Deposit      uint64 // cap: paid value never exceeds what the channel can settle (review C6)
	closed       bool
	starved      bool // upstream forwarder waits for credit (see admit)
	// Reserve, if set, durably records a byte total before the meter forwards
	// past the last recorded one, so a relay restart can never forget forwarded
	// bytes (A7 High 3). Reserved is the last recorded total.
	Reserve  func(total uint64) error
	Reserved uint64
}

// ReserveChunk is how far past the bytes in flight a reservation reaches, so
// Reserve runs about once per ReserveChunk forwarded, not once per cell.
const ReserveChunk = 64 << 10

func NewMeter(pricePerKiB, unit, window uint64) *Meter {
	m := &Meter{PricePerKiB: pricePerKiB, Unit: unit, CreditWindow: window}
	m.cond = sync.NewCond(&m.mu)
	return m
}

// PaidBytes converts paid units into covered bytes.
// 128-bit arithmetic: PaidUnits*Unit*1024 can exceed 2^64 for large deposits
// (defect pass 2026-12-06), which would wrap into unlimited credit.
// PricePerKiB == 0 is a free relay: every byte is covered (re-review R-M8).
func (m *Meter) paidBytes() uint64 {
	if m.PricePerKiB == 0 {
		return ^uint64(0)
	}
	v := new(big.Int).SetUint64(m.PaidUnits)
	v.Mul(v, new(big.Int).SetUint64(m.Unit))
	if m.Deposit > 0 && v.Cmp(new(big.Int).SetUint64(m.Deposit)) > 0 {
		v.SetUint64(m.Deposit) // settlement pays at most the deposit
	}
	return bytesFor(v, m.PricePerKiB)
}

// limit is the most payload bytes the circuit may forward: paid bytes plus the
// credit window, but never more than the whole deposit could ever pay for, so a
// tiny channel cannot buy a full window of unpayable credit (re-review R-H1).
func (m *Meter) limit() uint64 {
	l := satAdd(m.paidBytes(), m.CreditWindow)
	if m.Deposit > 0 && m.PricePerKiB > 0 {
		l = min(l, bytesFor(new(big.Int).SetUint64(m.Deposit), m.PricePerKiB))
	}
	return l
}

func bytesFor(baseUnits *big.Int, pricePerKiB uint64) uint64 {
	v := new(big.Int).Mul(baseUnits, big.NewInt(1024))
	v.Quo(v, new(big.Int).SetUint64(pricePerKiB))
	if !v.IsUint64() {
		return ^uint64(0)
	}
	return v.Uint64()
}

func satAdd(a, b uint64) uint64 {
	if s := a + b; s >= a {
		return s
	}
	return ^uint64(0)
}

// UnitsFor is what a payer owes for b bytes (rounded up), shared by both sides.
// Overflow-safe; a free relay (price 0) is owed nothing.
func UnitsFor(b, pricePerKiB, unit uint64) uint64 {
	if pricePerKiB == 0 {
		return 0
	}
	if unit == 0 {
		unit = 1
	}
	v := new(big.Int).Mul(new(big.Int).SetUint64(b), new(big.Int).SetUint64(pricePerKiB))
	v.Add(v, big.NewInt(1023)).Quo(v, big.NewInt(1024)) // base units, rounded up
	u := new(big.Int).SetUint64(unit)
	v.Add(v, u).Sub(v, big.NewInt(1)).Quo(v, u)
	if !v.IsUint64() {
		return ^uint64(0)
	}
	return v.Uint64()
}

var errClosed = errors.New("relay: circuit closed")

// admit blocks until forwarding n more bytes stays within the credit window.
// For upstream bytes it marks the meter starved (and calls onStarve) while it
// waits, so the payer reader knows a full queue can only drain after a payment.
func (m *Meter) admit(n uint64, up bool, onStarve func()) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	deadline := time.Now().Add(10 * time.Second)
	var need uint64
	for {
		// Checked, not saturated (A7 R2): a saturated total equals a MaxUint64
		// limit and would pass, then wrap Up/Down. A total past 2^64-1 exceeds
		// every limit, so refuse it at once. Recomputed after every wait (the
		// other direction may have forwarded); once Up+Down+n fits, the
		// counter additions below cannot overflow.
		used, c1 := bits.Add64(m.Up, m.Down, 0)
		var c2 uint64
		need, c2 = bits.Add64(used, n, 0)
		if c1|c2 != 0 {
			return errors.New("relay: byte total exceeds 2^64-1")
		}
		if need <= m.limit() {
			break
		}
		if m.closed {
			return errClosed
		}
		if time.Now().After(deadline) {
			return errors.New("relay: payer exceeded credit window")
		}
		if up {
			m.starved = true
			if onStarve != nil {
				onStarve()
			}
		}
		go func() { time.Sleep(200 * time.Millisecond); m.cond.Broadcast() }()
		m.cond.Wait()
	}
	if m.Reserve != nil && need > m.Reserved {
		r := max(min(satAdd(need, ReserveChunk), m.limit()), need)
		if err := m.Reserve(r); err != nil {
			return errors.New("relay: usage reservation not persisted: " + err.Error())
		}
		m.Reserved = r
	}
	if up {
		m.starved = false
		m.Up += n
	} else {
		m.Down += n
	}
	return nil
}

// isStarved: the upstream forwarder is waiting for credit and no payment has
// arrived since it last checked.
func (m *Meter) isStarved() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.starved
}

func (m *Meter) credit(units uint64) {
	m.mu.Lock()
	m.PaidUnits += units
	m.starved = false
	m.mu.Unlock()
	m.cond.Broadcast()
}

func (m *Meter) Snapshot() (up, down, paid uint64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.Up, m.Down, m.PaidUnits
}

// ReservedBytes is the last byte total passed to Reserve.
func (m *Meter) ReservedBytes() uint64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.Reserved
}

func (m *Meter) close() {
	m.mu.Lock()
	m.closed = true
	m.mu.Unlock()
	m.cond.Broadcast()
}

// MaxQueued bounds the payer data a circuit buffers while it waits for B or
// for credit (memory per circuit). Each cell is charged its payload plus
// CellOverhead, and at most MaxQueuedCells cells are held, so a stream of
// tiny or empty cells cannot grow the queue's bookkeeping past the advertised
// allowance (A7 Medium 11).
const (
	MaxQueued      = 1 << 20
	MaxQueuedCells = 4096
	CellOverhead   = 64 // slice header plus allocator rounding, per queued cell
)

// cellQueue holds upstream 'D' payloads between the payer reader and the
// forwarder. The reader never blocks on it while a payment could unblock the
// forwarder (re-review R-H10): it blocks only for B backpressure, and aborts
// the circuit if the queue is full while the forwarder waits for credit.
type cellQueue struct {
	mu    sync.Mutex
	cond  *sync.Cond
	cells [][]byte
	bytes int    // queued payload plus CellOverhead per cell
	gen   uint64 // bumped on every state change the reader may wait for
	eof   bool   // reader finished
	dead  bool   // forwarder finished
}

func (q *cellQueue) wake() {
	q.mu.Lock()
	q.gen++
	q.mu.Unlock()
	q.cond.Broadcast()
}

// push queues rec; false means stop reading (forwarder gone or payer overran).
func (q *cellQueue) push(rec []byte, m *Meter) (ok, overrun bool) {
	for {
		q.mu.Lock()
		if q.dead {
			q.mu.Unlock()
			return false, false
		}
		if len(q.cells) == 0 || (q.bytes+len(rec)+CellOverhead <= MaxQueued && len(q.cells) < MaxQueuedCells) {
			q.cells = append(q.cells, rec)
			q.bytes += len(rec) + CellOverhead
			q.gen++
			q.mu.Unlock()
			q.cond.Broadcast()
			return true, false
		}
		g := q.gen
		q.mu.Unlock()
		// Only this reader adds credit: waiting now while the forwarder is
		// starved would deadlock the circuit.
		if m.isStarved() {
			return false, true
		}
		q.mu.Lock()
		if q.gen == g && !q.dead {
			q.cond.Wait()
		}
		q.mu.Unlock()
	}
}

func (q *cellQueue) pop() ([]byte, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	for len(q.cells) == 0 && !q.eof {
		q.cond.Wait()
	}
	if len(q.cells) == 0 {
		return nil, false
	}
	rec := q.cells[0]
	q.cells[0] = nil
	q.cells = q.cells[1:]
	q.bytes -= len(rec) + CellOverhead
	q.gen++
	q.cond.Broadcast()
	return rec, true
}

func (q *cellQueue) finish(reader bool) {
	q.mu.Lock()
	if reader {
		q.eof = true
	} else {
		q.dead = true
	}
	q.gen++
	q.mu.Unlock()
	q.cond.Broadcast()
}

// Splice forwards between the payer session a and the target session b,
// enforcing the meter. onPay verifies a payment token and returns new units.
func Splice(a, b *transport.Conn, m *Meter, onPay func(pay.Token) (uint64, error), onEvent func(string, any)) bool {
	return splice(a, b, m, onPay, onEvent, 20*time.Second)
}
func splice(a, b *transport.Conn, m *Meter, onPay func(pay.Token) (uint64, error), onEvent func(string, any), timeout time.Duration) bool {
	var suspended bool
	var wg sync.WaitGroup
	wg.Add(3)
	var toA sync.Mutex // serialize the notice and data writers with their deadlines
	write := func(dst *transport.Conn, data []byte) error {
		if dst == a {
			toA.Lock()
			defer toA.Unlock()
		}
		if err := dst.SetWriteDeadline(time.Now().Add(timeout)); err != nil {
			return err
		}
		return dst.WriteRecord(data)
	}
	closeLegs := func() { a.Close(); b.Close(); m.close() }

	q := &cellQueue{}
	q.cond = sync.NewCond(&q.mu)
	go func() { // A -> B forwarder: admits against the credit window, then writes
		defer wg.Done()
		defer b.Close()
		defer q.finish(false)
		for {
			rec, ok := q.pop()
			if !ok {
				return
			}
			if err := m.admit(uint64(len(rec)), true, q.wake); err != nil {
				if err != errClosed {
					onEvent("circuit_abort", map[string]any{"reason": err.Error()})
				}
				a.Close()
				return
			}
			if err := write(b, rec); err != nil {
				closeLegs()
				return
			}
		}
	}()
	go func() { // A reader: payments are credited immediately, never stuck behind data (review H8, R-H10)
		defer wg.Done()
		defer m.close() // payer gone: drop data still waiting for credit, now
		defer q.finish(true)
		for {
			rec, err := a.ReadRecord()
			if err != nil || len(rec) == 0 {
				return
			}
			switch rec[0] {
			case 'R':
				suspended = len(rec) == 1
				return
			case 'D':
				ok, overrun := q.push(append([]byte{}, rec[1:]...), m)
				if overrun {
					onEvent("circuit_abort", map[string]any{"reason": "relay: payer exceeded credit window (queue full, no payment)"})
					a.Close()
				}
				if !ok {
					return
				}
			case 'P':
				var t pay.Token
				if json.Unmarshal(rec[1:], &t) != nil {
					return
				}
				units, err := onPay(t)
				if err != nil {
					writeErr := write(a, append([]byte{'N'}, []byte(`{"error":"payment rejected"}`)...))
					onEvent("relay_payment_rejected", map[string]any{"error": err.Error()})
					if writeErr != nil {
						closeLegs()
						return
					}
					continue
				}
				m.credit(units)
				u, d, paid := m.Snapshot()
				onEvent("relay_payment_accepted", map[string]any{"token_units": t.Units(), "new_units": units, "bytes_up": u, "bytes_down": d, "paid_units": paid})
			}
		}
	}()
	go func() { // B -> A
		defer wg.Done()
		defer a.Close()
		for {
			rec, err := b.ReadRecord()
			if err != nil {
				return
			}
			if err := m.admit(uint64(len(rec)), false, nil); err != nil {
				if err != errClosed {
					onEvent("circuit_abort", map[string]any{"reason": err.Error()})
				}
				return
			}
			// A full B-R record needs two A-R cells to leave room for the data tag.
			for {
				n := min(len(rec), transport.MaxRecord-1)
				if err := write(a, append([]byte{'D'}, rec[:n]...)); err != nil {
					closeLegs()
					return
				}
				rec = rec[n:]
				if len(rec) == 0 {
					break
				}
			}
		}
	}()
	wg.Wait()
	m.close()
	return suspended
}

// Tunnel is the payer-side stream over an A-R session: Write sends 'D' cells,
// Read returns 'D' payloads; Pay sends 'P' cells. It counts payload bytes.
type Tunnel struct {
	C        *transport.Conn
	mu       sync.Mutex
	rbuf     bytes.Buffer
	Sent     uint64
	Received uint64
	Notices  chan []byte
}

func NewTunnel(c *transport.Conn) *Tunnel { return &Tunnel{C: c, Notices: make(chan []byte, 16)} }

func (t *Tunnel) Expires() time.Time { return t.C.Expires() }

func (t *Tunnel) Write(p []byte) (int, error) {
	n := 0
	for len(p) > 0 {
		k := min(len(p), transport.MaxRecord-1)
		if err := t.C.WriteRecord(append([]byte{'D'}, p[:k]...)); err != nil {
			return n, err
		}
		t.mu.Lock()
		t.Sent += uint64(k)
		t.mu.Unlock()
		n += k
		p = p[k:]
	}
	return n, nil
}

func (t *Tunnel) Read(p []byte) (int, error) {
	for t.rbuf.Len() == 0 {
		rec, err := t.C.ReadRecord()
		if err != nil {
			return 0, err
		}
		if len(rec) == 0 {
			continue
		}
		switch rec[0] {
		case 'D':
			t.rbuf.Write(rec[1:])
			t.mu.Lock()
			t.Received += uint64(len(rec) - 1)
			t.mu.Unlock()
		case 'N':
			select {
			case t.Notices <- rec[1:]:
			default:
			}
		}
	}
	return t.rbuf.Read(p)
}

func (t *Tunnel) Pay(tok pay.Token) error {
	b, _ := json.Marshal(tok)
	return t.C.WriteRecord(append([]byte{'P'}, b...))
}

func (t *Tunnel) Counts() (sent, recv uint64) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.Sent, t.Received
}

// Suspend leaves the channel open for a new authenticated circuit.
func (t *Tunnel) Suspend() error { return t.C.WriteRecord([]byte{'R'}) }

func (t *Tunnel) Close() error { return t.C.Close() }

var _ io.ReadWriteCloser = (*Tunnel)(nil)

func (t *Tunnel) SetDeadline(d time.Time) error      { return t.C.SetDeadline(d) }
func (t *Tunnel) SetReadDeadline(d time.Time) error  { return t.C.SetReadDeadline(d) }
func (t *Tunnel) SetWriteDeadline(d time.Time) error { return t.C.SetWriteDeadline(d) }
