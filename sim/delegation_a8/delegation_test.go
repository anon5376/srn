// Offline arithmetic and wire fixtures for astra/A8-pq-delegation.md.
package delegation_a8

import (
	"bytes"
	"crypto/mldsa"
	"crypto/sha3"
	"encoding/binary"
	"encoding/hex"
	"math"
	"testing"
)

func TestFORSCoverage(t *testing.T) {
	// Enumerate two independent 1-bit coordinates per digest. Include collisions.
	oneTrial, twoTrials := 0, 0
	for first := range 4 {
		for second := range 4 {
			covered := func(candidate int) bool {
				for _, bit := range []int{1, 2} {
					if candidate&bit != first&bit && candidate&bit != second&bit {
						return false
					}
				}
				return true
			}
			for x := range 4 {
				if covered(x) {
					oneTrial++
				}
				for y := range 4 {
					if covered(x) || covered(y) {
						twoTrials++
					}
				}
			}
		}
	}
	if oneTrial != 36 || twoTrials != 188 {
		t.Fatalf("toy occupancy counts: %d/64 and %d/256", oneTrial, twoTrials)
	}
	t.Logf("toy coverage: %d/64 and %d/256", oneTrial, twoTrials)

	const trees, leaves = 14, 4096
	for _, r := range []int{1, 2, 4, 6, 7, 8, 16, 32, 64, 256, 1024, 4096} {
		perTree := -math.Expm1(float64(r) * math.Log1p(-1.0/leaves))
		bits := -trees * math.Log2(perTree)
		t.Logf("r=%4d  -log2(mean coverage)=%8.3f  half=%7.3f", r, bits, bits/2)
		if r == 8 && math.Abs(bits-126.02) > 0.02 {
			t.Errorf("eight-use search exponent = %f", bits)
		}
	}
}

// These two encodings are specified in SRN §0 and SRN-AP §2.2, respectively.
func encode(parts ...[]byte) []byte {
	var out []byte
	for _, p := range parts {
		out = binary.BigEndian.AppendUint32(out, uint32(len(p)))
		out = append(out, p...)
	}
	return out
}

func field(tag byte, data []byte) []byte {
	// All fixture tags fit in one minimal varint byte.
	out := binary.AppendUvarint([]byte{tag}, uint64(len(data)))
	return append(out, data...)
}

func list(items ...[]byte) []byte {
	out := binary.AppendUvarint(nil, uint64(len(items)))
	for _, item := range items {
		out = binary.AppendUvarint(out, uint64(len(item)))
		out = append(out, item...)
	}
	return out
}

func digest(domain string, parts ...[]byte) [32]byte {
	return sha3.Sum256(encode(append([][]byte{[]byte(domain)}, parts...)...))
}

func vectorKey(t *testing.T, seedByte byte) *mldsa.PrivateKey {
	t.Helper()
	key, err := mldsa.NewPrivateKey(mldsa.MLDSA65(), bytes.Repeat([]byte{seedByte}, 32))
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func signatureInput(purpose string, parent [32]byte, body []byte) []byte {
	return encode([]byte("SRN-SessSig"), []byte(purpose), encode(parent[:], body))
}

func TestPublicWireVector(t *testing.T) {
	testCases := []struct {
		links, wantBytes     int
		wantPrefix, wantWire string
	}{
		{1, 8877, "4364ddf7da45bc63627b3cdd623daaa09954348bfce59041e2606591559fa43a",
			"4fc5403341b914b69e42c921a2df75d1468e9ce604dac7e2194f75cc31cfef22"},
		{4, 24841, "8d044f83491a51bedf41bdcfc903d8749d0103569bff99433e2b9355743a53ec",
			"f44327774d7b2e3a665f1e47d160fb85941d0385263b872f2c0516a36c60ff59"},
	}
	for _, tc := range testCases {
		// The issuer and certificate references are entries in a fixture trust table.
		header := bytes.Join([][]byte{
			field(0, []byte{1}), field(2, []byte{1}),
			field(4, bytes.Repeat([]byte{0x11}, 32)),
			field(6, bytes.Repeat([]byte{0x22}, 32)),
			field(8, bytes.Repeat([]byte{0x33}, 32)),
			field(10, bytes.Repeat([]byte{0x44}, 16)),
			field(12, []byte{0x01, 0x01}),
		}, nil)
		parent := digest("SRN-AP-Grant-v1", header)
		issuer := vectorKey(t, 1)
		verifyKey := issuer.PublicKey()
		opts := &mldsa.Options{Context: "SRN/0101"}
		var blocks [][]byte
		for i := 0; i <= tc.links; i++ {
			caveats := field(2, binary.BigEndian.AppendUint64(nil, 60))
			purpose := "ap-deleg-link-v1"
			if i == 0 {
				purpose = "ap-deleg-root-v1"
				caveats = bytes.Join([][]byte{
					field(0, binary.BigEndian.AppendUint64(nil, 2000000000)),
					field(2, binary.BigEndian.AppendUint64(nil, 100)),
					field(4, list(bytes.Repeat([]byte{0x55}, 32))),
					field(6, list([]byte("read"))),
				}, nil)
			}
			body := bytes.Join([][]byte{
				field(0, bytes.Repeat([]byte{byte(0xa0 + i)}, 32)),
				field(2, []byte{byte(tc.links - i)}),
				field(4, caveats),
			}, nil)
			var nextKey []byte
			if i < tc.links {
				nextKey = vectorKey(t, byte(i+2)).PublicKey().Bytes()
				body = append(body, field(6, nextKey)...)
			}
			signer := vectorKey(t, byte(i+1))
			input := signatureInput(purpose, parent, body)
			sig, err := signer.SignDeterministic(input, opts)
			if err != nil {
				t.Fatal(err)
			}
			if err := mldsa.Verify(verifyKey, input, sig, opts); err != nil {
				t.Fatalf("block %d: %v", i, err)
			}
			otherParent := parent
			otherParent[0] ^= 1
			if mldsa.Verify(verifyKey, signatureInput(purpose, otherParent, body), sig, opts) == nil {
				t.Fatalf("block %d verified with another prefix", i)
			}
			parent = digest("SRN-AP-Prefix-v1", parent[:], body)
			blocks = append(blocks, append(field(0, body), field(2, sig)...))
			if nextKey != nil {
				verifyKey, err = mldsa.NewPublicKey(mldsa.MLDSA65(), nextKey)
				if err != nil {
					t.Fatal(err)
				}
			}
		}
		token := append(field(0, header), field(2, list(blocks...))...)
		if len(token) != tc.wantBytes {
			t.Fatalf("%d links: got %d B, want %d B", tc.links, len(token), tc.wantBytes)
		}
		wireHash := sha3.Sum256(token)
		if hex.EncodeToString(parent[:]) != tc.wantPrefix || hex.EncodeToString(wireHash[:]) != tc.wantWire {
			t.Fatalf("links=%d: prefix=%x, wire SHA3-256=%x", tc.links, parent, wireHash)
		}
		t.Logf("links=%d: %d B, final prefix=%x, wire SHA3-256=%x", tc.links, len(token), parent, wireHash)
	}
}

func TestPrecommittedBatch(t *testing.T) {
	const count = 256
	prev := digest("SRN-AP-Grant-v1", []byte("batch fixture"))
	parentFields := bytes.Join([][]byte{
		field(0, bytes.Repeat([]byte{0xa0}, 32)), field(2, []byte{2}),
		field(4, field(2, binary.BigEndian.AppendUint64(nil, 100))),
		field(8, binary.BigEndian.AppendUint32(nil, count)),
		field(10, bytes.Repeat([]byte{0x44}, 16)),
	}, nil)
	base := digest("SRN-AP-BatchBase-v1", prev[:], parentFields)
	leaf := func(ctx [32]byte, i int, body []byte) [32]byte {
		return digest("SRN-AP-BatchLeaf-v1", ctx[:], binary.BigEndian.AppendUint32(nil, uint32(i)), body)
	}
	var bodies [count][]byte
	var tree [2 * count][32]byte
	for i := range count {
		depth := byte(i % 2)
		body := bytes.Join([][]byte{
			field(0, bytes.Repeat([]byte{byte(i)}, 32)),
			field(2, []byte{depth}),
			field(4, field(2, binary.BigEndian.AppendUint64(nil, 60))),
		}, nil)
		if depth != 0 {
			body = append(body, field(6, vectorKey(t, byte(i)).PublicKey().Bytes())...)
		}
		bodies[i] = body
		tree[count+i] = leaf(base, i, body)
	}
	for i := count - 1; i > 0; i-- {
		tree[i] = digest("SRN-AP-BatchNode-v1", tree[2*i][:], tree[2*i+1][:])
	}
	parentBody := append(bytes.Clone(parentFields), field(12, tree[1][:])...)
	signer := vectorKey(t, 1)
	opts := &mldsa.Options{Context: "SRN/0101"}
	input := signatureInput("ap-deleg-batch-parent-v1", prev, parentBody)
	sig, err := signer.SignDeterministic(input, opts)
	if err != nil {
		t.Fatal(err)
	}
	if err := mldsa.Verify(signer.PublicKey(), input, sig, opts); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ index, want int }{{36, 318}, {37, 2274}} {
		var path []byte
		for pos := count + tc.index; pos > 1; pos /= 2 {
			path = append(path, tree[pos^1][:]...)
		}
		child := bytes.Join([][]byte{field(0, bodies[tc.index]),
			field(2, binary.BigEndian.AppendUint32(nil, uint32(tc.index))), field(4, path)}, nil)
		size := len(binary.AppendUvarint(nil, uint64(len(child)))) + len(child)
		if size != tc.want {
			t.Fatalf("index %d: got %d B, want %d B", tc.index, size, tc.want)
		}
		rootFor := func(ctx [32]byte, index int) [32]byte {
			node := leaf(ctx, index, bodies[tc.index])
			for offset := 0; offset < len(path); offset += 32 {
				sibling := path[offset : offset+32]
				if index%2 == 0 {
					node = digest("SRN-AP-BatchNode-v1", node[:], sibling)
				} else {
					node = digest("SRN-AP-BatchNode-v1", sibling, node[:])
				}
				index /= 2
			}
			return node
		}
		otherPrev := prev
		otherPrev[0] ^= 1
		otherBase := digest("SRN-AP-BatchBase-v1", otherPrev[:], parentFields)
		if rootFor(base, tc.index) != tree[1] || rootFor(base, tc.index^1) == tree[1] ||
			rootFor(otherBase, tc.index) == tree[1] {
			t.Fatalf("batch membership, index or parent binding failed at %d", tc.index)
		}
		t.Logf("batch index=%d path=%d B body=%d B list element=%d B", tc.index, len(path), len(bodies[tc.index]), size)
	}
}
