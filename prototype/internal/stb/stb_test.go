package stb

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"os"
	"slices"
	"strings"
	"testing"
)

var keyTag = uint32(0)
var textType = &Type{Kind: String, Max: 4}
var flag = &Type{Kind: Bool}
var fixture = &Type{Kind: Struct, Fields: []Member{
	{0, false, flag},
	{2, false, &Type{Kind: List, Max: 3, Elem: textType}},
	{4, false, &Type{Kind: Packed, Max: 3, Elem: &Type{Kind: F16}}},
	{6, false, &Type{Kind: Struct, Fields: []Member{{0, true, &Type{Kind: U16}}}}},
	{8, false, &Type{Kind: List, Max: 3, Key: &keyTag, Elem: &Type{Kind: Struct, Fields: []Member{{0, true, textType}}}}},
	{10, false, &Type{Kind: Enum, EnumSize: 2}},
	{12, false, &Type{Kind: Union, Alternatives: []*Type{textType, flag}}},
	{14, false, &Type{Kind: Bytes, Max: 8}},
}}

func vectors(t testing.TB, visit func(string, bool, []byte)) {
	t.Helper()
	src, err := os.ReadFile("testdata/vectors.tsv")
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(src), "\n") {
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		cols := strings.Fields(line)
		if len(cols) != 3 || (cols[0] != "ok" && cols[0] != "bad") {
			t.Fatal(line)
		}
		b, err := hex.DecodeString(strings.TrimSuffix(cols[2], "-"))
		if err != nil {
			t.Fatal(err)
		}
		visit(cols[1], cols[0] == "ok", b)
	}
}

func TestVectors(t *testing.T) {
	vectors(t, func(name string, ok bool, b []byte) {
		t.Run(name, func(t *testing.T) {
			fields, err := Decode(fixture, string(b))
			if (err == nil) != ok {
				t.Fatalf("valid=%v, error=%v", ok, err)
			}
			if ok {
				out, err := Encode(fixture, fields)
				if err != nil || out != string(b) {
					t.Fatalf("encoded %x, error=%v", out, err)
				}
			} else if fields != nil {
				t.Fatal("exposed partial result")
			}
		})
	})
}

func TestEncodeFields(t *testing.T) {
	fields := []Field{{0, "\x01"}, {3, "\x80\x00"}}
	wire, err := Encode(fixture, slices.Values(fields))
	if err != nil || wire != "\x00\x01\x01\x03\x02\x80\x00" {
		t.Fatal(err, []byte(wire))
	}
	view, err := Decode(fixture, wire)
	if err != nil || !slices.Equal(fields, slices.Collect(view)) {
		t.Fatal("field mismatch", err)
	}
	for _, bad := range [][]Field{{{2, ""}}, {{0, "\x01"}, {0, "\x00"}}, {{16, ""}}} {
		if _, err := Encode(fixture, slices.Values(bad)); err == nil {
			t.Fatal("encoded", bad)
		}
	}
}

func single(t *Type) *Type { return &Type{Kind: Struct, Fields: []Member{{0, true, t}}} }

func TestDepthAndFrameBounds(t *testing.T) {
	schema := single(&Type{Kind: Bytes})
	wire := "\x00\x00"
	for level := 1; level <= MaxDepth+1; level++ {
		_, err := Decode(schema, wire)
		if (err == nil) != (level <= MaxDepth) {
			t.Fatalf("depth %d: %v", level, err)
		}
		schema = single(schema)
		wire = string(binary.AppendUvarint([]byte{0}, uint64(len(wire)))) + wire
	}
	for _, n := range []int{MaxBytes - 4, MaxBytes - 3} {
		f := Field{1, strings.Repeat("x", n)}
		wire, err := Encode(fixture, slices.Values([]Field{f}))
		if (err == nil) != (n == MaxBytes-4) {
			t.Fatal(n, err)
		}
		if err == nil && len(wire) != MaxBytes {
			t.Fatal(len(wire))
		}
	}
	if _, err := Decode(fixture, strings.Repeat("x", MaxBytes+1)); err == nil {
		t.Fatal("oversize input")
	}
}

func TestScalars(t *testing.T) {
	for _, tc := range []struct {
		k         Kind
		good, bad string
	}{
		{F16, "fc00", "fc01"}, {BF16, "7f80", "7f81"}, {F32, "ff800000", "ff800001"},
		{F64, "7ff0000000000000", "7ff0000000000001"},
	} {
		b, _ := hex.DecodeString(tc.good)
		bad, _ := hex.DecodeString(tc.bad)
		negzero := make([]byte, len(b))
		negzero[0] = 0x80
		for i, v := range [][]byte{b, bad, negzero, b[1:]} {
			_, err := Encode(single(&Type{Kind: tc.k}), slices.Values([]Field{{0, string(v)}}))
			if (i == 0) != (err == nil) {
				t.Fatal(tc.k, i, err)
			}
		}
	}
	for _, k := range []Kind{U8, U16, U32, U64, I64} {
		v := strings.Repeat("\xff", width(k))
		for i, p := range []string{v, v[1:], v + "\x00"} {
			_, err := Encode(single(&Type{Kind: k}), slices.Values([]Field{{0, p}}))
			if (i == 0) != (err == nil) {
				t.Fatal(k, i, err)
			}
		}
	}
}

func projection(t *testing.T, in []byte) ([]Field, bool) {
	t.Helper()
	view, err := Decode(fixture, string(in))
	if err != nil {
		return nil, false
	}
	fields := slices.Collect(view)
	for _, f := range fields {
		var typ *Type
		switch f.Tag {
		case 2, 4, 8: // String list, packed floats and keyed entries in the fixture.
			typ = fixture.Fields[f.Tag/2].Type
		default:
			continue
		}
		items, err := DecodeList(typ, f.Value)
		if err != nil {
			t.Fatal("list in accepted record", err)
		}
		regenerated, err := EncodeList(typ, slices.Collect(items))
		if err != nil || regenerated != f.Value {
			t.Fatal("list element round trip", f.Tag, err)
		}
	}
	wire, err := Encode(fixture, slices.Values(fields))
	if err != nil || wire != string(in) {
		t.Fatalf("round trip %x -> %x (%v)", in, wire, err)
	}
	return fields, true
}

func FuzzCodec(f *testing.F) {
	vectors(f, func(_ string, _ bool, b []byte) { f.Add(b, []byte{}); f.Add(b, b) })
	f.Fuzz(func(t *testing.T, a, b []byte) {
		x, okX := projection(t, a)
		y, okY := projection(t, b)
		if okX && okY && (slices.Equal(x, y) != bytes.Equal(a, b)) {
			t.Fatal("injectivity", x, y)
		}
		// Give the encoder arbitrary new opaque values and cover multibyte lengths
		// even when the bare byte mutations would both be invalid as records.
		if len(a) > MaxBytes || len(b) > MaxBytes {
			return
		}
		fields := []Field{{1, string(a)}, {3, string(b)}}
		wire, err := Encode(fixture, slices.Values(fields))
		headerLen := 2 + len(binary.AppendUvarint(nil, uint64(len(a)))) + len(binary.AppendUvarint(nil, uint64(len(b))))
		if (err == nil) != (len(a)+len(b)+headerLen <= MaxBytes) {
			t.Fatal("encoder bounds", err)
		}
		if err == nil {
			back, ok := projection(t, []byte(wire))
			if !ok || !slices.Equal(fields, back) {
				t.Fatal("field round trip")
			}
		}
	})
}
