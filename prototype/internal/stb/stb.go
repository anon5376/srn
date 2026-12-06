// Package stb encodes and validates SRN typed binary records against a trusted,
// immutable schema. Strings carry arbitrary wire octets, including invalid UTF-8.
package stb

import (
	"bytes"
	"encoding/binary"
	"errors"
	"iter"
	"strings"
	"unicode/utf8"
)

const MaxBytes = 65536 // Storage ceiling. A transport must enforce its smaller body limit.
const MaxDepth = 16

type Kind uint8

const (
	Struct Kind = iota + 1
	Bytes
	String
	Bool
	U8
	U16
	U32
	U64
	I64
	F16
	BF16
	F32
	F64
	List
	Packed
	Enum
	Union
)

// Type describes an already-resolved, trusted schema. Fields must be strictly
// tag-sorted (at most 256). Max bounds bytes for Bytes/String and items for
// List/Packed. Alternatives are in declaration order. EnumSize is the count
// of distinct labels. A keyed List has Struct elements with a required key
// field. Its keys compare by unsigned lexicographic order of their value bytes.
type Type struct {
	Kind         Kind
	Max          uint64
	Fields       []Member
	Elem         *Type
	Key          *uint32
	EnumSize     uint64
	Alternatives []*Type
}

type Member struct {
	Tag      uint32
	Required bool
	Type     *Type
}

// Field retains the exact value payload, including for unknown odd tags.
type Field struct {
	Tag   uint32
	Value string
}

var (
	errVarint   = errors.New("stb: invalid or nonminimal varint")
	errSize     = errors.New("stb: size or count out of bounds")
	errType     = errors.New("stb: invalid typed value")
	errDepth    = errors.New("stb: nesting too deep")
	errOrder    = errors.New("stb: duplicate or unordered field or key")
	errRequired = errors.New("stb: missing required field")
	errUnknown  = errors.New("stb: unknown even tag")
)

func number(in string) (uint64, string, error) {
	p := []byte(in[:min(len(in), binary.MaxVarintLen64)])
	v, n := binary.Uvarint(p)
	var buf [binary.MaxVarintLen64]byte
	if n <= 0 || !bytes.Equal(p[:n], binary.AppendUvarint(buf[:0], v)) {
		return 0, "", errVarint
	}
	return v, in[n:], nil
}

func sized(in string) (string, string, error) {
	n, rest, err := number(in)
	if err != nil {
		return "", "", err
	}
	if n > uint64(len(rest)) {
		return "", "", errSize
	}
	return rest[:n], rest[n:], nil
}

func field(in string) (Field, string, error) {
	tag, rest, err := number(in)
	if err != nil {
		return Field{}, "", err
	}
	if tag > 1<<32-1 {
		return Field{}, "", errSize
	}
	v, rest, err := sized(rest)
	return Field{uint32(tag), v}, rest, err
}

func width(k Kind) int {
	switch k {
	case Bool, U8:
		return 1
	case U16, F16, BF16:
		return 2
	case U32, F32:
		return 4
	case U64, I64, F64:
		return 8
	}
	return 0
}

func scalar(k Kind, in string) error {
	if len(in) != width(k) {
		return errSize
	}
	var bits, sign, infinity uint64
	switch k {
	case Bool:
		if in[0] > 1 {
			return errType
		}
	case F16, BF16:
		bits, sign = uint64(binary.BigEndian.Uint16([]byte(in))), 0x8000
		infinity = 0x7c00
		if k == BF16 {
			infinity = 0x7f80
		}
	case F32:
		bits, sign, infinity = uint64(binary.BigEndian.Uint32([]byte(in))), 1<<31, 0x7f800000
	case F64:
		bits, sign, infinity = binary.BigEndian.Uint64([]byte(in)), 1<<63, 0x7ff0000000000000
	default:
		return nil
	}
	if sign != 0 && (bits == sign || bits&^sign > infinity) {
		return errType
	}
	return nil
}

// record returns the selected field's bytes when validating a keyed list.
func record(t *Type, in string, depth int, key *uint32) (string, error) {
	index := 0
	var prev uint32
	first := true
	var keyValue string
	found := false
	for len(in) != 0 {
		f, rest, err := field(in)
		if err != nil {
			return "", err
		}
		if !first && f.Tag <= prev {
			return "", errOrder
		}
		first, prev, in = false, f.Tag, rest
		for index < len(t.Fields) && t.Fields[index].Tag < f.Tag {
			if t.Fields[index].Required {
				return "", errRequired
			}
			index++
		}
		if index == len(t.Fields) || t.Fields[index].Tag != f.Tag {
			if f.Tag%2 == 0 {
				return "", errUnknown
			}
			continue
		}
		if err := validate(t.Fields[index].Type, f.Value, depth); err != nil {
			return "", err
		}
		if key != nil && *key == f.Tag {
			keyValue, found = f.Value, true
		}
		index++
	}
	for _, m := range t.Fields[index:] {
		if m.Required {
			return "", errRequired
		}
	}
	if key != nil && !found {
		return "", errRequired
	}
	return keyValue, nil
}

func sequence(t *Type, in string, depth int) error {
	n, body, err := number(in)
	if err != nil {
		return err
	}
	// Each ordinary element costs at least a length byte, each packed element
	// at least one data byte. No count-derived allocation or unchecked product.
	if n > t.Max || n > uint64(len(body)) {
		return errSize
	}
	if t.Elem == nil {
		return errType
	}
	if t.Kind == Packed {
		w := width(t.Elem.Kind)
		if w == 0 || t.Elem.Kind == Bool {
			return errType
		}
		if len(body)%w != 0 || n != uint64(len(body)/w) {
			return errSize
		}
		for len(body) != 0 {
			if err := scalar(t.Elem.Kind, body[:w]); err != nil {
				return err
			}
			body = body[w:]
		}
		return nil
	}
	var last string
	for i := uint64(0); i < n; i++ {
		v, rest, err := sized(body)
		if err != nil {
			return err
		}
		body = rest
		if t.Key == nil {
			if err := validate(t.Elem, v, depth); err != nil {
				return err
			}
			continue
		}
		if t.Elem.Kind != Struct {
			return errType
		}
		if depth >= MaxDepth {
			return errDepth
		}
		k, err := record(t.Elem, v, depth+1, t.Key)
		if err != nil {
			return err
		}
		if i > 0 && k <= last {
			return errOrder
		}
		last = k
	}
	if len(body) != 0 {
		return errSize
	}
	return nil
}

func validate(t *Type, in string, parents int) error {
	if t == nil {
		return errType
	}
	switch t.Kind {
	case Struct, List, Packed, Union:
		if parents >= MaxDepth {
			return errDepth
		}
	}
	switch t.Kind {
	case Struct:
		_, err := record(t, in, parents+1, nil)
		return err
	case Bytes, String:
		if uint64(len(in)) > t.Max {
			return errSize
		}
		if t.Kind == String && !utf8.ValidString(in) {
			return errType
		}
		return nil
	case List, Packed:
		return sequence(t, in, parents+1)
	case Enum, Union:
		id, tail, err := number(in)
		if err != nil {
			return err
		}
		if t.Kind == Enum {
			if id >= t.EnumSize || len(tail) != 0 {
				return errType
			}
			return nil
		}
		if id >= uint64(len(t.Alternatives)) {
			return errType
		}
		return validate(t.Alternatives[id], tail, parents+1)
	default:
		if width(t.Kind) == 0 {
			return errType
		}
		return scalar(t.Kind, in)
	}
}

// Decode validates the entire bounded record before exposing any fields.
// The replayable sequence shares immutable storage with wire.
func Decode(schema *Type, wire string) (iter.Seq[Field], error) {
	if len(wire) > MaxBytes {
		return nil, errSize
	}
	if schema == nil || schema.Kind != Struct {
		return nil, errType
	}
	if err := validate(schema, wire, 0); err != nil {
		return nil, err
	}
	return func(yield func(Field) bool) {
		for rest := wire; len(rest) != 0; {
			f, next, _ := field(rest) // same immutable, already validated bytes
			if !yield(f) {
				return
			}
			rest = next
		}
	}, nil
}

// Encode frames ordered fields with their typed payloads and checks the result
// against schema. Absence is represented by omitting the field.
func Encode(schema *Type, fields iter.Seq[Field]) (string, error) {
	if fields == nil {
		return "", errType
	}
	var out strings.Builder
	var buf [2 * binary.MaxVarintLen64]byte
	for f := range fields {
		header := binary.AppendUvarint(buf[:0], uint64(f.Tag))
		header = binary.AppendUvarint(header, uint64(len(f.Value)))
		if len(f.Value) > MaxBytes-out.Len()-len(header) {
			return "", errSize
		}
		out.Write(header)
		out.WriteString(f.Value)
	}
	wire := out.String()
	_, err := Decode(schema, wire)
	if err != nil {
		return "", err
	}
	return wire, nil
}
