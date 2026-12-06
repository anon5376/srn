package agent

// Regression tests for astra/A9-neon-review.md M4: moving a saved token
// between tokens/ and tokens/superseded/ is durable (both directories are
// synced, a failed sync fails the move) and serialized (concurrent payee
// lookups for two openings of one cid never lose a voucher or fail on a file
// another call moved).

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"srn/internal/chain"
	"srn/internal/evlog"
)

func TestA9TokenMovesSyncBothDirectories(t *testing.T) {
	payer, payee := a7NewWallet(t, 61), a7NewWallet(t, 62)
	p := a7Params(map[string]uint64{payer.addr.String(): 100 * chain.Coin})
	_, _, chA, chB, ppA, _ := a8Branches(t, payer, payee, p, 400)
	dir := t.TempDir()
	l, _ := evlog.Open(filepath.Join(dir, "relay.log"), "relay", a7Session(t, 63))
	defer l.Close()
	n := &Node{Cfg: Config{DataDir: dir}, Params: p, Log: l}
	pA, err := n.sharedPayee(chA, payer.s.Suite(), payer.s.Public())
	if err != nil {
		t.Fatal(err)
	}
	tok, _ := ppA.Pay(PricePerCall)
	if _, err := pA.Accept(tok); err != nil {
		t.Fatal(err)
	}

	oldDir := syncDir
	defer func() { syncDir = oldDir }()
	var synced []string
	syncDir = func(d string) error { synced = append(synced, d); return oldDir(d) }
	tokens := filepath.Join(dir, "tokens")
	superseded := filepath.Join(tokens, "superseded")
	want := func(step string) {
		t.Helper()
		var gotTok, gotSup bool
		for _, d := range synced {
			gotTok = gotTok || d == tokens
			gotSup = gotSup || d == superseded
		}
		if !gotTok || !gotSup {
			t.Fatalf("%s synced %v; want both %s and %s", step, synced, tokens, superseded)
		}
		synced = nil
	}
	if _, err := n.sharedPayee(chB, payer.s.Suite(), payer.s.Public()); err != nil { // quarantines A
		t.Fatal(err)
	}
	want("quarantine")
	pA2, err := n.sharedPayee(chA, payer.s.Suite(), payer.s.Public()) // restores A
	if err != nil {
		t.Fatal(err)
	}
	want("restore")
	if b, ok := pA2.Best(); !ok || b.Units() != tok.Units() {
		t.Fatalf("restored payee holds %d units, want %d", b.Units(), tok.Units())
	}

	// A failed directory sync fails the move: the payee is refused, not served.
	injected := errors.New("injected dir sync failure")
	syncDir = func(string) error { return injected }
	if _, err := n.sharedPayee(chB, payer.s.Suite(), payer.s.Public()); !errors.Is(err, injected) {
		t.Fatalf("quarantine with a failing directory sync returned %v", err)
	}
}

func TestA9ConcurrentPayeeLookupsKeepVoucher(t *testing.T) {
	payer, payee := a7NewWallet(t, 64), a7NewWallet(t, 65)
	p := a7Params(map[string]uint64{payer.addr.String(): 100 * chain.Coin})
	_, _, chA, chB, ppA, _ := a8Branches(t, payer, payee, p, 400)
	dir := t.TempDir()
	l, _ := evlog.Open(filepath.Join(dir, "relay.log"), "relay", a7Session(t, 66))
	defer l.Close()
	n := &Node{Cfg: Config{DataDir: dir}, Params: p, Log: l}
	pA, err := n.sharedPayee(chA, payer.s.Suite(), payer.s.Public())
	if err != nil {
		t.Fatal(err)
	}
	tok, _ := ppA.Pay(PricePerCall)
	if _, err := pA.Accept(tok); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	errs := make(chan error, 400)
	for i := 0; i < 400; i++ {
		ch := chA
		if i%2 == 1 {
			ch = chB
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := n.sharedPayee(ch, payer.s.Suite(), payer.s.Public()); err != nil && !strings.Contains(err.Error(), "changed concurrently") {
				errs <- err
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent payee lookup failed: %v", err)
	}
	// A's voucher is in tokens/ or tokens/superseded/, whichever opening won.
	for _, f := range []string{n.tokenPath(chA.Cid), n.supersededPath(chA.Cid, n.openKey(&chA))} {
		if st, err := n.readSavedToken(f); err == nil && st != nil && n.openKey(&st.Channel) == n.openKey(&chA) && st.Token.Units() == tok.Units() {
			return
		}
	}
	ents, _ := os.ReadDir(filepath.Join(dir, "tokens", "superseded"))
	t.Fatalf("opening A's %d-unit voucher was lost (superseded/ has %d files)", tok.Units(), len(ents))
}

// A9-L4: the circuit gate both paths use refuses past MaxCircuits and frees
// nothing it did not take.
func TestA9CircuitGate(t *testing.T) {
	var circuits atomic.Int64
	for i := 0; i < MaxCircuits; i++ {
		if !admitCircuit(&circuits) {
			t.Fatalf("circuit %d refused below the cap", i)
		}
	}
	if admitCircuit(&circuits) || circuits.Load() != MaxCircuits {
		t.Fatalf("circuit past the cap admitted (count %d)", circuits.Load())
	}
}
