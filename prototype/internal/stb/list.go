package stb

import (
	"encoding/binary"
	"iter"
	"strings"
)

// EncodeList constructs an ordinary, keyed or packed list from element
// payloads. Use Encode for struct elements and EncodeList for nested lists.
func EncodeList(t *Type, elements []string) (string, error) {
	if t == nil || (t.Kind != List && t.Kind != Packed) {
		return "", errType
	}
	n := uint64(len(elements))
	if n > t.Max || n >= MaxBytes {
		return "", errSize
	}
	var buf [binary.MaxVarintLen64]byte
	var out strings.Builder
	out.Write(binary.AppendUvarint(buf[:0], n))
	for _, element := range elements {
		header := buf[:0]
		if t.Kind == List {
			header = binary.AppendUvarint(header, uint64(len(element)))
		}
		if len(element) > MaxBytes-out.Len()-len(header) {
			return "", errSize
		}
		out.Write(header)
		out.WriteString(element)
	}
	wire := out.String()
	if err := validate(t, wire, 0); err != nil {
		return "", err
	}
	return wire, nil
}

// DecodeList validates a complete list and exposes its elements in wire order.
// Numeric elements retain their exact fixed-width big-endian representation.
func DecodeList(t *Type, wire string) (iter.Seq[string], error) {
	if t == nil || (t.Kind != List && t.Kind != Packed) {
		return nil, errType
	}
	if len(wire) > MaxBytes {
		return nil, errSize
	}
	if err := validate(t, wire, 0); err != nil {
		return nil, err
	}
	_, body, _ := number(wire)
	packedWidth := 0
	if t.Kind == Packed {
		packedWidth = width(t.Elem.Kind)
	}
	return func(yield func(string) bool) {
		for rest := body; len(rest) != 0; {
			var v string
			if packedWidth != 0 {
				v, rest = rest[:packedWidth], rest[packedWidth:]
			} else {
				v, rest, _ = sized(rest)
			}
			if !yield(v) {
				return
			}
		}
	}, nil
}
