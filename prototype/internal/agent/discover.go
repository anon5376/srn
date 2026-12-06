package agent

import (
	"errors"
	"sort"
	"time"

	"srn/internal/chain"
	"srn/internal/ident"
	"srn/internal/netx"
)

// ChainNames lists every name that appears in a name transaction on the best
// chain of the full node at addr (pinned to id), by walking its blocks with
// p2p.blocks_after (served by every chain build, old ones included). It is a
// discovery list, not a proof: a listed name may have expired or never had a
// record. Callers resolve each name through the verifying resolver. Names
// that appear only in DHT records (subnames such as blog.post) are not on
// chain and are not listed. maxBlocks bounds the walk (0 = no bound).
func ChainNames(sess *ident.Session, addr string, id ident.ID, maxBlocks int) ([]string, error) {
	tc, err := netx.DialTimeout(addr, sess, &id, nil, 10*time.Second)
	if err != nil {
		return nil, err
	}
	defer tc.Close()
	c := &netx.Client{C: tc}
	seen := map[string]bool{}
	var loc []chain.Hash
	walked := 0
	for maxBlocks <= 0 || walked < maxBlocks {
		var bs []chain.Block
		if err := c.CallTimeout("p2p.blocks_after", map[string]any{"locator": loc, "max": 64}, &bs, 30*time.Second); err != nil {
			return nil, err
		}
		if len(bs) == 0 {
			break
		}
		if len(loc) > 0 && bs[0].Header.Prev != loc[0] {
			return nil, errors.New("discover: node sent blocks that do not extend the last one")
		}
		for i := range bs {
			if i > 0 && bs[i].Header.Prev != bs[i-1].Header.Hash() {
				return nil, errors.New("discover: node sent unlinked blocks")
			}
			for _, t := range bs[i].Txs {
				if t.NameOp != nil && t.NameOp.Name != "" {
					seen[t.NameOp.Name] = true
				}
			}
		}
		walked += len(bs)
		loc = []chain.Hash{bs[len(bs)-1].Header.Hash()}
	}
	out := make([]string, 0, len(seen))
	for n := range seen {
		out = append(out, n)
	}
	sort.Strings(out)
	return out, nil
}
