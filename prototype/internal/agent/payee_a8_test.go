package agent

// Regression tests for astra/A8-payment-safety.md: R2 (one relay reservation
// per opening, not per channel id), R3 (durable writes fail closed), and the P1
// collection gaps (archived vouchers at startup, watchers that re-arm when an
// opening returns or a confirmed claim is reorged out, checked height cutoffs).

import (
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"srn/internal/chain"
	"srn/internal/evlog"
	"srn/internal/pay"
)

// a8Branches opens the same cid (payer nonce 0) on two chains with different
// deposits, mines Confirmations+1 blocks on each, and returns both chains,
// openings and payers.
func a8Branches(t *testing.T, payer, payee *a7Wallet, p *chain.Params, expiry uint64) (cA, cB *chain.Chain, chA, chB chain.Channel, ppA, ppB *pay.Payer) {
	t.Helper()
	cA, _ = chain.New(p)
	cB, _ = chain.New(p)
	payerB := *payer
	cid, ppA := a7Open(t, cA, payer, payee.addr, 2*chain.Coin, expiry, "a8-branch-a")
	cidB, ppB := a7Open(t, cB, &payerB, payee.addr, 3*chain.Coin, expiry, "a8-branch-b")
	if cid != cidB {
		t.Fatal("test setup: branches must share the cid")
	}
	for i := 0; i < Confirmations+1; i++ {
		a7Mine(t, cA)
		a7Mine(t, cB)
	}
	_, sA := cA.Tip()
	_, sB := cB.Tip()
	return cA, cB, *sA.Channels[cid], *sB.Channels[cid], ppA, ppB
}

// R2: the reservation for opening a must survive a write for opening b of the
// same cid, so a returning a never gets a second free window.
func TestA8RelayReservationPerOpening(t *testing.T) {
	payer, payee := a7NewWallet(t, 41), a7NewWallet(t, 42)
	p := a7Params(map[string]uint64{payer.addr.String(): 100 * chain.Coin})
	_, _, chA, chB, _, _ := a8Branches(t, payer, payee, p, 400)
	dir := t.TempDir()
	l, _ := evlog.Open(filepath.Join(dir, "relay.log"), "relay", a7Session(t, 43))
	defer l.Close()
	n := &Node{Cfg: Config{DataDir: dir}, Params: p, Log: l}
	pA := pay.NewPayee(p.ChainID, p.MaxCheckDepth, chA, payer.s.Suite(), payer.s.Public())
	pB := pay.NewPayee(p.ChainID, p.MaxCheckDepth, chB, payer.s.Suite(), payer.s.Public())

	const usedA = 256 << 10 // a spent its whole free window
	if err := n.saveRelayUsage(pA, usedA); err != nil {
		t.Fatal(err)
	}
	if err := n.saveRelayUsage(pB, 1024); err != nil { // reorg: b is served
		t.Fatal(err)
	}
	u, err := n.relayPriorUsage(pA, ^uint64(0)) // reorg back: a returns
	if err != nil {
		t.Fatal(err)
	}
	if u.up+u.down < usedA || u.reserved < usedA {
		t.Fatalf("returning opening forgot its spent window: meter starts at %d (reserved %d), it used %d", u.up+u.down, u.reserved, usedA)
	}
	if u, _ := n.relayPriorUsage(pB, ^uint64(0)); u.reserved != 1024 {
		t.Fatalf("opening b's reservation is %d, want 1024", u.reserved)
	}
}

// R3: a failed fsync of the file or of its directory is a failed save. The
// relay then refuses to admit bytes, and the payee refuses the token (so it
// serves nothing on it).
func TestA8DurableWritesFailClosed(t *testing.T) {
	payer, payee := a7NewWallet(t, 44), a7NewWallet(t, 45)
	p := a7Params(map[string]uint64{payer.addr.String(): 100 * chain.Coin})
	c, _ := chain.New(p)
	cid, pp := a7Open(t, c, payer, payee.addr, 2*chain.Coin, 400, "a8-durable")
	a7Mine(t, c)
	_, st := c.Tip()
	ch := *st.Channels[cid]
	dir := t.TempDir()
	l, _ := evlog.Open(filepath.Join(dir, "relay.log"), "relay", a7Session(t, 46))
	defer l.Close()
	n := &Node{Cfg: Config{DataDir: dir}, Params: p, Log: l}
	pe, err := n.sharedPayee(ch, payer.s.Suite(), payer.s.Public())
	if err != nil {
		t.Fatal(err)
	}
	oldFile, oldDir := syncFile, syncDir
	defer func() { syncFile, syncDir = oldFile, oldDir }()
	injected := errors.New("injected sync failure")
	var fileSyncs, dirSyncs atomic.Int32
	syncFile = func(f *os.File) error { fileSyncs.Add(1); return oldFile(f) }
	syncDir = func(d string) error { dirSyncs.Add(1); return oldDir(d) }
	if err := n.saveRelayUsage(pe, 4096); err != nil {
		t.Fatal(err)
	}
	if fileSyncs.Load() == 0 || dirSyncs.Load() == 0 {
		t.Fatalf("reservation save synced the file %d times and the directory %d times", fileSyncs.Load(), dirSyncs.Load())
	}

	for _, fail := range []string{"file", "dir"} {
		syncFile, syncDir = oldFile, oldDir
		if fail == "file" {
			syncFile = func(*os.File) error { return injected }
		} else {
			syncDir = func(string) error { return injected }
		}
		if err := n.saveRelayUsage(pe, 8192); !errors.Is(err, injected) {
			t.Fatalf("%s sync failed but the reservation save returned %v", fail, err)
		}
		tok, _ := pp.Pay(PricePerCall)
		before, _ := pe.Best()
		if _, err := pe.Accept(tok); err == nil {
			t.Fatalf("%s sync failed but the payee accepted (and could serve) an unsaved token", fail)
		}
		if after, _ := pe.Best(); after.Units() != before.Units() {
			t.Fatalf("%s sync failed but the best token moved from %d to %d units", fail, before.Units(), after.Units())
		}
	}
}

// P1: a voucher held only in tokens/superseded/ (its opening was reorged out,
// then came back while the node was down) is found and claimed at startup.
func TestA8RecoverClaimsIncludesArchivedOpening(t *testing.T) {
	payer, payee := a7NewWallet(t, 47), a7NewWallet(t, 48)
	p := a7Params(map[string]uint64{payer.addr.String(): 100 * chain.Coin, payee.addr.String(): chain.Coin})
	cA, cB, _, _, ppA, _ := a8Branches(t, payer, payee, p, 400)
	cid := ppA.Cid
	srv := &a7ChainServer{}
	srv.cur.Store(cA)
	dir := t.TempDir()
	run1 := a7PayeeNode(t, srv, p, payee, dir)
	pA, err := run1.PayeeFor(cid.String())
	if err != nil {
		t.Fatal(err)
	}
	tokA, _ := ppA.Pay(PricePerCall)
	if _, err := pA.Accept(tokA); err != nil {
		t.Fatal(err)
	}
	srv.cur.Store(cB) // reorg: a's token is archived
	if _, err := run1.PayeeFor(cid.String()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(run1.tokenPath(cid)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("test setup: the only copy of a's token must be the archived one (%v)", err)
	}

	srv.cur.Store(cA) // a returns while the node is down
	var stop atomic.Bool
	defer stop.Store(true)
	go func() {
		for !stop.Load() {
			time.Sleep(100 * time.Millisecond)
			a7Mine(t, cA)
		}
	}()
	run2 := a7PayeeNode(t, srv, p, payee, dir)
	run2.RecoverClaims("test")
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		if _, st := cA.Tip(); st.Channels[cid].Closed {
			if got := st.Channels[cid].ClaimedUnits; got != tokA.Units() {
				t.Fatalf("claimed %d units, archived token %d", got, tokA.Units())
			}
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("startup recovery never claimed the voucher held only in the archive")
}

// P1: a watcher that saw its opening superseded must still claim when that
// opening returns (it used to exit and leave its registration behind, so the
// restored opening never got a watcher).
func TestA8WatcherRearmsWhenOpeningReturns(t *testing.T) {
	oldPoll := WatchPoll
	WatchPoll = 50 * time.Millisecond
	defer func() { WatchPoll = oldPoll }()
	payer, payee := a7NewWallet(t, 51), a7NewWallet(t, 52)
	p := a7Params(map[string]uint64{payer.addr.String(): 100 * chain.Coin, payee.addr.String(): chain.Coin})
	// Expiry just past the claim margin: on branch a the watcher claims at once.
	cA, cB, chA, _, ppA, _ := a8Branches(t, payer, payee, p, ClaimMargin+Confirmations+6)
	cid := chA.Cid
	srv := &a7ChainServer{}
	srv.cur.Store(cB)
	n := a7PayeeNode(t, srv, p, payee, t.TempDir())
	pA, err := n.sharedPayee(chA, payer.s.Suite(), payer.s.Public())
	if err != nil {
		t.Fatal(err)
	}
	tokA, _ := ppA.Pay(PricePerCall)
	if _, err := pA.Accept(tokA); err != nil {
		t.Fatal(err)
	}
	n.Watch(pA, "test") // the best chain is b: the watcher sees a superseded
	for deadline := time.Now().Add(10 * time.Second); !pA.Closed(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("test setup: the watcher never saw the opening superseded")
		}
	}
	time.Sleep(3 * WatchPoll)

	srv.cur.Store(cA) // a returns
	var stop atomic.Bool
	defer stop.Store(true)
	go func() {
		for !stop.Load() {
			time.Sleep(100 * time.Millisecond)
			a7Mine(t, cA)
		}
	}()
	pA2, err := n.PayeeFor(cid.String())
	if err == nil {
		n.Watch(pA2, "test") // what a new session does
	}
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		if _, st := cA.Tip(); st.Channels[cid].Closed {
			if got := st.Channels[cid].ClaimedUnits; got != tokA.Units() {
				t.Fatalf("claimed %d units, best token %d", got, tokA.Units())
			}
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("no claim after the opening returned (height %d, expiry %d)", cA.Height(), chA.Expiry)
}

// P1: a confirmed claim whose branch is replaced by one that has the opening
// but not the claim must be claimed again before expiry.
func TestA8ReclaimAfterClaimBranchLost(t *testing.T) {
	oldPoll := WatchPoll
	WatchPoll = 50 * time.Millisecond
	defer func() { WatchPoll = oldPoll }()
	payer, payee := a7NewWallet(t, 53), a7NewWallet(t, 54)
	p := a7Params(map[string]uint64{payer.addr.String(): 100 * chain.Coin, payee.addr.String(): chain.Coin})
	cX, _ := chain.New(p)
	cY, _ := chain.New(p)
	payerY := *payer // identical opening on both branches
	cid, pp := a7Open(t, cX, payer, payee.addr, 2*chain.Coin, 400, "a8-reclaim")
	if cidY, _ := a7Open(t, cY, &payerY, payee.addr, 2*chain.Coin, 400, "a8-reclaim"); cidY != cid {
		t.Fatal("test setup: branches must share the cid")
	}
	a7Mine(t, cX)
	a7Mine(t, cY)
	_, sX := cX.Tip()
	_, sY := cY.Tip()
	if sX.Channels[cid].Commit(p.ChainID) != sY.Channels[cid].Commit(p.ChainID) {
		t.Fatal("test setup: the two branches must carry the same opening")
	}
	srv := &a7ChainServer{}
	srv.cur.Store(cX)
	n := a7PayeeNode(t, srv, p, payee, t.TempDir())
	pe, err := n.sharedPayee(*sX.Channels[cid], payer.s.Suite(), payer.s.Public())
	if err != nil {
		t.Fatal(err)
	}
	tok, _ := pp.Pay(PricePerCall)
	if _, err := pe.Accept(tok); err != nil {
		t.Fatal(err)
	}
	var stop atomic.Bool
	defer stop.Store(true)
	go func() {
		for !stop.Load() {
			time.Sleep(100 * time.Millisecond)
			a7Mine(t, srv.cur.Load())
		}
	}()
	n.Watch(pe, "test")
	if err := n.Claim(pe, "test"); err != nil { // e.g. at circuit close
		t.Fatal(err)
	}
	if _, st := cX.Tip(); !st.Channels[cid].Closed {
		t.Fatal("test setup: the first claim did not confirm on branch x")
	}

	srv.cur.Store(cY) // branch y wins: the opening survives, the claim does not
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		if _, st := cY.Tip(); st.Channels[cid].Closed {
			if got := st.Channels[cid].ClaimedUnits; got != tok.Units() {
				t.Fatalf("re-claimed %d units, best token %d", got, tok.Units())
			}
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("the payee never re-claimed after its claim's branch was lost (height %d)", cY.Height())
}

// The policy cutoffs compare heights without a wrapping addition.
func TestA8PolicyCutoffChecked(t *testing.T) {
	top := ^uint64(0)
	for _, c := range []struct {
		height, margin, expiry uint64
		want                   bool
	}{
		{0, ClaimMargin, ClaimMargin + 1, false},
		{1, ClaimMargin, ClaimMargin + 1, true},
		{top - 10, ClaimMargin, 100, true}, // wrapped sum is 49 < 100
		{top, ClaimMargin, top, true},
		{top, 0, top, true},
		{top - 1, 0, top, false},
	} {
		if got := pastCutoff(c.height, c.margin, c.expiry); got != c.want {
			t.Errorf("pastCutoff(%d, %d, %d) = %v, want %v", c.height, c.margin, c.expiry, got, c.want)
		}
	}
	// The open-confirmation check must not wrap either.
	if confirmed(top-1, top) || !confirmed(top, top-uint64(Confirmations)+1) {
		t.Error("open confirmation check wraps")
	}
}
