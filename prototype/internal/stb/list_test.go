package stb

import (
	"slices"
	"testing"
)

func TestBuildNestedRecord(t *testing.T) {
	keyed := fixture.Fields[4].Type
	entry, err := Encode(keyed.Elem, slices.Values([]Field{{0, "a"}, {1, "opaque"}}))
	if err != nil {
		t.Fatal(err)
	}
	payload, err := EncodeList(keyed, []string{entry})
	if err != nil {
		t.Fatal(err)
	}
	wire, err := Encode(fixture, slices.Values([]Field{{8, payload}}))
	if err != nil {
		t.Fatal(err)
	}
	if wire != "\x08\x0d\x01\x0b\x00\x01a\x01\x06opaque" {
		t.Fatalf("%x", wire)
	}
	fields, err := Decode(fixture, wire)
	if err != nil {
		t.Fatal(err)
	}
	for field := range fields {
		elements, err := DecodeList(keyed, field.Value)
		if err != nil {
			t.Fatal(err)
		}
		for element := range elements {
			members, err := Decode(keyed.Elem, element)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(slices.Collect(members), []Field{{0, "a"}, {1, "opaque"}}) {
				t.Fatal("fields lost")
			}
		}
	}
	if _, err := EncodeList(keyed, []string{entry, entry}); err == nil {
		t.Fatal("duplicate keys")
	}
}

func TestListAccess(t *testing.T) {
	for _, test := range []struct {
		typ    *Type
		values []string
	}{
		{fixture.Fields[1].Type, []string{"", "", "a"}},
		{fixture.Fields[2].Type, []string{"\x00\x01", "\xfc\x00"}},
	} {
		wire, err := EncodeList(test.typ, test.values)
		if err != nil {
			t.Fatal(err)
		}
		view, err := DecodeList(test.typ, wire)
		if err != nil || !slices.Equal(test.values, slices.Collect(view)) {
			t.Fatal(test, err)
		}
		if _, err := DecodeList(test.typ, wire+"\x00"); err == nil {
			t.Fatal("trailing byte")
		}
	}
}
