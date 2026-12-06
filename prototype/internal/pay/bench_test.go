package pay

import (
	"testing"

	"srn/internal/chain"
)

// Cost of verifying one payment unit (one tweaked SHA3 step) on the payee side.
func BenchmarkHashChainStep(b *testing.B) {
	var cid, w chain.Hash
	for i := 0; i < b.N; i++ {
		w = chain.HCStep(cid, 0, uint64(i), w)
	}
}
