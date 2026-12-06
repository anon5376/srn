package chain

// The names Merkle tree (Names v0.2, research/names-council.md §3).
//
// A 256-level binary sparse Merkle tree over SHA3-256. A name sits at the
// leaf whose path is the 256 bits (most significant first) of
// NameTreeKey(name) = H("SRN-NameKey", name). Hashes:
//   - empty subtree:      32 zero bytes, at every level;
//   - leaf:               H("SRN-SMT-Leaf", key, leaf bytes);
//   - inner node (l, r):  zero if both are zero, else H("SRN-SMT-Node", l, r).
// So a proof of inclusion or absence is the 256 siblings along the path,
// sent as a 256-bit bitmap of non-empty siblings plus those siblings only.
// The state root is H("SRN-State-v2", flat root, names root).
//
// Cost: the root is recomputed from all leaves (256 hashes per leaf) only in
// blocks that change a name (cached otherwise). That is fine for the
// prototype; a production node keeps the inner nodes and updates the 256
// hashes on one path per changed name (council estimate: < 1 ms a block).

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"

	"srn/internal/pqc"
)

// NameTreeKey is a name's path in the tree.
func NameTreeKey(name string) Hash { return Hash(pqc.H("SRN-NameKey", []byte(name))) }

func (pl *NamePending) encode() []byte {
	if pl == nil {
		return nil
	}
	return pqc.Encode([]byte(pl.Action), pl.Policy.encode(), u64(pl.ActivateAt), u64(pl.Since))
}

// LeafBytes is the canonical leaf: owner, policy (K_cur and both recovery
// key ids), expiry, registration height, epoch, epoch height, min_seq, the
// action nonce and any pending action.
func (n *NameState) LeafBytes() []byte {
	return pqc.Encode([]byte("SRN-NameLeaf-v2"), []byte(n.Name), n.Owner[:], n.Policy.encode(), u64(n.Expiry), u64(n.Registered),
		u64(n.Epoch), u64(n.EpochHeight), u64(n.MinSeq), u64(n.Nonce), n.Pending.encode())
}

func leafHash(key Hash, leaf []byte) Hash { return Hash(pqc.H("SRN-SMT-Leaf", key[:], leaf)) }

func smtNode(l, r Hash) Hash {
	if l == (Hash{}) && r == (Hash{}) {
		return Hash{}
	}
	return Hash(pqc.H("SRN-SMT-Node", l[:], r[:]))
}

func bitAt(k Hash, d int) byte { return (k[d/8] >> (7 - uint(d%8))) & 1 }

type smtLeaf struct{ key, hash Hash }

// smtRoot hashes the subtree at depth d holding leaves (sorted by key, all
// sharing the first d bits).
func smtRoot(leaves []smtLeaf, d int) Hash {
	if len(leaves) == 0 {
		return Hash{}
	}
	if d == 256 {
		return leaves[0].hash
	}
	i := sort.Search(len(leaves), func(i int) bool { return bitAt(leaves[i].key, d) == 1 })
	return smtNode(smtRoot(leaves[:i], d+1), smtRoot(leaves[i:], d+1))
}

func (s *State) smtLeaves() []smtLeaf {
	out := make([]smtLeaf, 0, len(s.Names))
	for name, n := range s.Names {
		k := NameTreeKey(name)
		out = append(out, smtLeaf{k, leafHash(k, n.LeafBytes())})
	}
	sort.Slice(out, func(i, j int) bool { return string(out[i].key[:]) < string(out[j].key[:]) })
	return out
}

// NamesRoot is the root of the names Merkle tree (cached until a name changes).
func (s *State) NamesRoot() Hash {
	if s.nroot != nil {
		return *s.nroot
	}
	r := smtRoot(s.smtLeaves(), 0)
	s.nroot = &r
	return r
}

// NameProof proves a name's leaf (or its absence) against a state root.
type NameProof struct {
	Name     string     `json:"name"`
	Leaf     *NameState `json:"leaf,omitempty"` // nil: the name is absent
	FlatRoot Hash       `json:"flat_root"`
	Bitmap   Hash       `json:"bitmap"`   // bit d (MSB first) set: the sibling at depth d is non-empty
	Siblings []Hash     `json:"siblings"` // the non-empty siblings, depth 0 (top) first
}

// MaxNameProofBytes bounds a serialized proof (8.2 KB of siblings plus a
// leaf with a hybrid K_cur and a pending policy).
const MaxNameProofBytes = 32 << 10

// NameProof builds the proof for name in this (v0.2) state.
func (s *State) NameProof(name string) (*NameProof, error) {
	if !s.NamesV2 {
		return nil, errors.New("names: v0.2 not active at this state (no names Merkle tree)")
	}
	leaves := s.smtLeaves()
	key := NameTreeKey(name)
	var sibs [256]Hash
	lo, hi := 0, len(leaves)
	for d := 0; d < 256; d++ {
		sub := leaves[lo:hi]
		i := lo + sort.Search(len(sub), func(i int) bool { return bitAt(sub[i].key, d) == 1 })
		if bitAt(key, d) == 0 {
			sibs[d] = smtRoot(leaves[i:hi], d+1)
			hi = i
		} else {
			sibs[d] = smtRoot(leaves[lo:i], d+1)
			lo = i
		}
	}
	pr := &NameProof{Name: name, FlatRoot: s.flatRoot()}
	if n := s.Names[name]; n != nil {
		c := *n
		c.KeySuite, c.KeyPub, c.KeyEpoch = 0, nil, 0
		pr.Leaf = &c
	}
	for d, h := range sibs {
		if h != (Hash{}) {
			pr.Bitmap[d/8] |= 1 << (7 - uint(d%8))
			pr.Siblings = append(pr.Siblings, h)
		}
	}
	return pr, nil
}

// Verify checks the proof against a block's state root: the leaf (or the
// empty slot) hashes up the given siblings to a names root that, with the
// flat root, gives stateRoot. It returns the leaf (nil = absent).
func (pr *NameProof) Verify(stateRoot Hash) (*NameState, error) {
	if b, err := json.Marshal(pr); err != nil || len(b) > MaxNameProofBytes {
		return nil, errors.New("names: proof too large")
	}
	if len(pr.Siblings) > 256 {
		return nil, errors.New("names: too many siblings")
	}
	key := NameTreeKey(pr.Name)
	cur := Hash{}
	if l := pr.Leaf; l != nil {
		if l.Name != pr.Name || l.Policy == nil || l.KeySuite != 0 || l.KeyPub != nil || l.KeyEpoch != 0 {
			return nil, errors.New("names: proof leaf is malformed or for another name")
		}
		cur = leafHash(key, l.LeafBytes())
	}
	next := len(pr.Siblings)
	for d := 255; d >= 0; d-- {
		var sib Hash
		if pr.Bitmap[d/8]&(1<<(7-uint(d%8))) != 0 {
			if next == 0 {
				return nil, errors.New("names: bitmap names more siblings than sent")
			}
			next--
			sib = pr.Siblings[next]
			if sib == (Hash{}) {
				return nil, errors.New("names: zero sibling marked non-empty")
			}
		}
		if bitAt(key, d) == 0 {
			cur = smtNode(cur, sib)
		} else {
			cur = smtNode(sib, cur)
		}
	}
	if next != 0 {
		return nil, errors.New("names: unused siblings")
	}
	if StateRootV2(pr.FlatRoot, cur) != stateRoot {
		return nil, fmt.Errorf("names: proof does not match the state root")
	}
	return pr.Leaf, nil
}
