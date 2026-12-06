package chain

import (
	"crypto/aes"
	"crypto/cipher"
	"encoding/binary"
	"errors"
	"math/big"
	"sort"

	"srn/internal/pqc"
)

// Cuckoo-cycle proof of work (Tromp) with an AES-256 edge generator:
// edge i of the bipartite graph for (header, nonce) is AES-256_k(i) where
// k = SHAKE256(header, nonce); u = high 64 bits mod N, v = low 64 bits mod N.
// A solution is L distinct edge indices forming one L-cycle, and its hash
// must be below the target. The work is graph search over 2^EdgeBits edges
// that must be held in memory, not hash inversion.

type PoWParams struct {
	EdgeBits uint `json:"edge_bits"`
	CycleLen int  `json:"cycle_len"`
}

func edgeKey(hdr [32]byte, nonce uint64) []byte {
	var nb [8]byte
	binary.BigEndian.PutUint64(nb[:], nonce)
	return pqc.KDF("pow-key", hdr[:], 32, nb[:])
}

func (p PoWParams) n() uint64 { return 1 << p.EdgeBits }

// edge computes endpoints of edge i directly (used by the verifier).
func (p PoWParams) edge(b cipher.Block, i uint64) (uint64, uint64) {
	var in, out [16]byte
	binary.BigEndian.PutUint64(in[8:], i)
	b.Encrypt(out[:], in[:])
	m := p.n() - 1
	return binary.BigEndian.Uint64(out[:8]) & m, binary.BigEndian.Uint64(out[8:]) & m
}

// allEdges generates every edge with AES-CTR (same values as edge()).
func (p PoWParams) allEdges(key []byte) (us, vs []uint32) {
	b, _ := aes.NewCipher(key)
	n := p.n()
	ks := make([]byte, n*16)
	cipher.NewCTR(b, make([]byte, 16)).XORKeyStream(ks, ks)
	us, vs = make([]uint32, n), make([]uint32, n)
	m := n - 1
	for i := uint64(0); i < n; i++ {
		us[i] = uint32(binary.BigEndian.Uint64(ks[i*16:]) & m)
		vs[i] = uint32(binary.BigEndian.Uint64(ks[i*16+8:]) & m)
	}
	return
}

const nilNode = ^uint32(0)

// FindCycles returns L-cycles (as sorted edge index lists) in the graph for (hdr, nonce).
func (p PoWParams) FindCycles(hdr [32]byte, nonce uint64) [][]uint32 {
	us, vs := p.allEdges(edgeKey(hdr, nonce))
	n := uint32(p.n())
	alive := make([]bool, n)
	for i := range alive {
		alive[i] = true
	}
	// Edge trimming: repeatedly drop edges with a degree-1 endpoint.
	degU, degV := make([]uint32, n), make([]uint32, n)
	for round := 0; round < 32; round++ {
		clear(degU)
		clear(degV)
		for i := uint32(0); i < n; i++ {
			if alive[i] {
				degU[us[i]]++
				degV[vs[i]]++
			}
		}
		changed := false
		for i := uint32(0); i < n; i++ {
			if alive[i] && (degU[us[i]] < 2 || degV[vs[i]] < 2) {
				alive[i] = false
				changed = true
			}
		}
		if !changed {
			break
		}
	}
	// Cuckoo forest cycle detection on the 2N-node graph (U nodes even, V odd).
	cuck := make([]uint32, 2*n)
	for i := range cuck {
		cuck[i] = nilNode
	}
	const maxPath = 4096
	path := func(u uint32, buf []uint32) []uint32 {
		buf = append(buf[:0], u)
		for cuck[u] != nilNode {
			u = cuck[u]
			buf = append(buf, u)
			if len(buf) > maxPath {
				return nil
			}
		}
		return buf
	}
	var out [][]uint32
	var pu, pv []uint32
	for i := uint32(0); i < n; i++ {
		if !alive[i] {
			continue
		}
		u0, v0 := 2*us[i], 2*vs[i]+1
		pu = path(u0, pu)
		pv = path(v0, pv)
		if pu == nil || pv == nil {
			continue
		}
		nu, nv := len(pu)-1, len(pv)-1
		if pu[nu] == pv[nv] { // cycle
			mn := min(nu, nv)
			nu -= mn
			nv -= mn
			for pu[nu] != pv[nv] {
				nu++
				nv++
			}
			if nu+nv+1 == p.CycleLen {
				if sol := recoverCycle(us, vs, alive, pu[:nu+1], pv[:nv+1], i); sol != nil {
					out = append(out, sol)
				}
			}
			continue
		}
		if nu < nv {
			for k := nu; k > 0; k-- {
				cuck[pu[k]] = pu[k-1]
			}
			cuck[u0] = v0
		} else {
			for k := nv; k > 0; k-- {
				cuck[pv[k]] = pv[k-1]
			}
			cuck[v0] = u0
		}
	}
	return out
}

func recoverCycle(us, vs []uint32, alive []bool, pu, pv []uint32, closing uint32) []uint32 {
	type pair struct{ u, v uint32 }
	want := map[pair]bool{}
	add := func(a, b uint32) {
		if a%2 == 1 {
			a, b = b, a
		}
		want[pair{a / 2, b / 2}] = true
	}
	add(pu[0], pv[0])
	for k := 0; k+1 < len(pu); k++ {
		add(pu[k], pu[k+1])
	}
	for k := 0; k+1 < len(pv); k++ {
		add(pv[k], pv[k+1])
	}
	var sol []uint32
	for i := range us {
		pr := pair{us[i], vs[i]}
		if alive[i] && want[pr] {
			sol = append(sol, uint32(i))
			delete(want, pr)
		}
	}
	if len(want) != 0 {
		return nil
	}
	sort.Slice(sol, func(a, b int) bool { return sol[a] < sol[b] })
	return sol
}

// VerifyCycle checks that edges form exactly one L-cycle in the graph for (hdr, nonce).
func (p PoWParams) VerifyCycle(hdr [32]byte, nonce uint64, edges []uint32) error {
	L := p.CycleLen
	if len(edges) != L {
		return errors.New("pow: wrong cycle length")
	}
	b, _ := aes.NewCipher(edgeKey(hdr, nonce))
	uu, vv := make([]uint64, L), make([]uint64, L)
	for i, e := range edges {
		if uint64(e) >= p.n() {
			return errors.New("pow: edge index out of range")
		}
		if i > 0 && e <= edges[i-1] {
			return errors.New("pow: edges not strictly increasing")
		}
		uu[i], vv[i] = p.edge(b, uint64(e))
	}
	// Each endpoint must appear exactly twice; walk the cycle.
	i, steps := 0, 0
	for {
		j := i
		for k := 0; k < L; k++ { // find the other edge sharing the U endpoint
			if k != i && uu[k] == uu[i] {
				if j != i {
					return errors.New("pow: branch in cycle (U)")
				}
				j = k
			}
		}
		if j == i {
			return errors.New("pow: dead end (U)")
		}
		i = j
		j = i
		for k := 0; k < L; k++ {
			if k != i && vv[k] == vv[i] {
				if j != i {
					return errors.New("pow: branch in cycle (V)")
				}
				j = k
			}
		}
		if j == i {
			return errors.New("pow: dead end (V)")
		}
		i = j
		steps += 2
		if i == 0 {
			break
		}
		if steps > L {
			return errors.New("pow: not a single cycle")
		}
	}
	if steps != L {
		return errors.New("pow: cycle shorter than L")
	}
	return nil
}

// PoWHash is the hash compared against the target.
func PoWHash(hdr [32]byte, nonce uint64, edges []uint32) *big.Int {
	var nb [8]byte
	binary.BigEndian.PutUint64(nb[:], nonce)
	eb := make([]byte, 4*len(edges))
	for i, e := range edges {
		binary.BigEndian.PutUint32(eb[4*i:], e)
	}
	h := pqc.H("SRN-POW", hdr[:], nb[:], eb)
	return new(big.Int).SetBytes(h[:])
}

var two256 = new(big.Int).Lsh(big.NewInt(1), 256)

// Work is integer chainwork W(A) = floor(2^320 / A), A = target + 1 (Astra A2 §3).
func Work(target *big.Int, _ int) *big.Int {
	return new(big.Int).Div(new(big.Int).Lsh(big.NewInt(1), 320), new(big.Int).Add(target, big.NewInt(1)))
}
