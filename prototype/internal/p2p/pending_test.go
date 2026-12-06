package p2p

import (
	"bytes"
	"testing"

	"srn/internal/chain"
	"srn/internal/ident"
	"srn/internal/netx"
	"srn/internal/pqc"
	"srn/internal/transport"
)

// A node that cannot be dialed (behind NAT) still learns the seed's pending
// transactions by pulling them, so it can mine them.
func TestPullPendingReachesNATMiner(t *testing.T) {
	s, _ := pqc.NewSigner(pqc.SigHybFast, bytes.Repeat([]byte{5}, 32))
	from := chain.AddressOf(s.Suite(), s.Public())
	p := a7Params()
	p.Genesis = map[string]uint64{from.String(): 100 * chain.Coin}
	seedC, _ := chain.New(p)
	natC, _ := chain.New(p)

	to := chain.Address{4}
	tx := &chain.Tx{Type: chain.TxTransfer, To: &to, Amount: chain.Coin, ChainID: p.ChainID, From: from, Suite: s.Suite(), Pub: s.Public(), MaxFee: 10 * chain.Coin}
	if err := tx.SignWith(s); err != nil {
		t.Fatal(err)
	}
	if err := seedC.SubmitTx(tx); err != nil {
		t.Fatal(err)
	}

	sSeed := a7Session(t, 1)
	seed := New(seedC, sSeed, nil, nil, nil)
	addr, _ := a7Serve(t, sSeed, func(*transport.Conn) netx.Handler { return seed.Handle })
	nat := New(natC, a7Session(t, 2), nil, nil, func() []*ident.AgentCard { return []*ident.AgentCard{a7Card(sSeed, addr)} })
	nat.refresh()
	nat.pullPending(cardID(a7Card(sSeed, addr)))
	if !natC.HasTx(tx.ID()) {
		t.Fatal("NAT node did not pull the seed's pending tx")
	}
	a7Mine(t, natC)
	if natC.HasTx(tx.ID()) {
		t.Fatal("pulled tx was not mined")
	}
}
