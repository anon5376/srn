package p2p

import (
	"testing"
	"time"

	"srn/internal/chain"
	"srn/internal/ident"
)

// A9-H6: a peer card past its expiry (or its certificate's) is neither added
// nor kept.
func TestA9ExpiredPeerCardsDropped(t *testing.T) {
	c, _ := chain.New(a7Params())
	live, dead := a7Session(t, 21), a7Session(t, 22)
	deadCard := a7Card(dead, "127.0.0.1:1")
	deadCard.Expiry = uint64(time.Now().Add(-time.Second).Unix())
	cards := []*ident.AgentCard{a7Card(live, "127.0.0.1:2"), deadCard}
	n := New(c, a7Session(t, 23), nil, nil, func() []*ident.AgentCard { return cards })
	n.refresh()
	if _, ok := n.cards[dead.ID()]; ok {
		t.Fatal("refresh added a peer whose card had expired")
	}
	if _, ok := n.cards[live.ID()]; !ok {
		t.Fatal("refresh did not add the live peer")
	}
	n.cards[live.ID()].Expiry = uint64(time.Now().Add(-time.Second).Unix()) // the kept card expires
	cards = nil
	n.refresh()
	if _, ok := n.cards[live.ID()]; ok {
		t.Fatal("refresh kept a peer whose card had expired")
	}
}
