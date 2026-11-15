// Copyright (c) 2024-2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package urp

import (
	"bytes"
	"reflect"
	"testing"
)

var (
	testPoint = &Type{
		Class: ClassStruct,
		Name:  "test.Point",
		Fields: []Field{
			{Name: "X", Type: TypeLong},
			{Name: "Label", Type: TypeString},
		},
	}
	testColor = &Type{Class: ClassEnum, Name: "test.Color", Values: []int32{0, 1, 2}}
)

// TestOfficialTypeVectors ports the two golden vectors from
// binaryurp/qa/test-unmarshal.cxx (core commit
// 34554daa75201720d66f503661ab6a6ea558eb73).
func TestOfficialTypeVectors(t *testing.T) {
	booleanSeq := []byte{
		20 | 0x80,
		byte(cacheIgnore >> 8), byte(cacheIgnore & 0xFF),
		byte(len("[]boolean")),
		'[', ']', 'b', 'o', 'o', 'l', 'e', 'a', 'n',
	}
	d := newDecoder(booleanSeq, NewRegistry(), &readerState{})

	got, err := d.readType()
	if err != nil {
		t.Fatalf("readType: %v", err)
	}

	if got.Name != "[]boolean" || got.Class != ClassSequence || got.Elem != TypeBoolean {
		t.Fatalf("type = %+v, want []boolean", got)
	}

	if err := d.done(); err != nil {
		t.Fatalf("done: %v", err)
	}

	voidSeq := []byte{
		20 | 0x80,
		byte(cacheIgnore >> 8), byte(cacheIgnore & 0xFF),
		byte(len("[]void")),
		'[', ']', 'v', 'o', 'i', 'd',
	}

	d = newDecoder(voidSeq, NewRegistry(), &readerState{})
	if _, err := d.readType(); err == nil {
		t.Fatal("sequence of void accepted, want error")
	}
}

func TestValueRoundTrip(t *testing.T) {
	cases := []struct {
		name string
		ty   *Type
		v    any
	}{
		{"void", TypeVoid, nil},
		{"boolean true", TypeBoolean, true},
		{"boolean false", TypeBoolean, false},
		{"byte", TypeByte, int8(-128)},
		{"short", TypeShort, int16(-32768)},
		{"unsigned short", TypeUnsignedShort, uint16(65535)},
		{"char", TypeChar, uint16(0x4E2D)},
		{"long", TypeLong, int32(-2147483648)},
		{"unsigned long", TypeUnsignedLong, uint32(4294967295)},
		{"hyper", TypeHyper, int64(-9223372036854775808)},
		{"unsigned hyper", TypeUnsignedHyper, uint64(18446744073709551615)},
		{"float", TypeFloat, float32(1.5)},
		{"double", TypeDouble, float64(-2.25)},
		{"string", TypeString, "文档转换 PDF"},
		{"empty string", TypeString, ""},
		{"type", TypeType, TypeString},
		{"enum", testColor, int32(2)},
		{"any long", TypeAny, Any{Type: TypeLong, Value: int32(7)}},
		{"any void", TypeAny, Any{Type: TypeVoid}},
		{"sequence long", SequenceOf(TypeLong), []any{int32(1), int32(-2)}},
		{"sequence empty", SequenceOf(TypeLong), []any{}},
		{"sequence byte", SequenceOf(TypeByte), []byte{0, 1, 255}},
		{"sequence string", SequenceOf(TypeString), []any{"a", "b"}},
		{"nested sequence", SequenceOf(SequenceOf(TypeLong)), []any{[]any{int32(1)}}},
		{"struct", testPoint, &Struct{Type: testPoint, Values: []any{int32(3), "x"}}},
		{"interface", TypeXInterface, Interface{OID: "abc123", Type: TypeXInterface}},
		{"null interface", TypeXInterface, Interface{Type: TypeXInterface}},
		{"exception", TypeRuntimeException, &Struct{
			Type:   TypeRuntimeException,
			Values: []any{"boom", Interface{Type: TypeXInterface}},
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := roundTrip(t, tc.ty, tc.v)
			if !reflect.DeepEqual(got, tc.v) {
				t.Fatalf("round trip = %#v, want %#v", got, tc.v)
			}
		})
	}
}

func TestStructInheritanceRoundTrip(t *testing.T) {
	v := &Struct{
		Type:   TypeInvalidProtocolChange,
		Values: []any{"bad", Interface{Type: TypeXInterface}, &Struct{Type: TypeProtocolProperty, Values: []any{"X", Any{Type: TypeVoid}}}, int32(1)},
	}

	got := roundTrip(t, TypeInvalidProtocolChange, v)
	if !reflect.DeepEqual(got, v) {
		t.Fatalf("round trip = %#v, want %#v", got, v)
	}
}

func TestCompressedLengthBoundary(t *testing.T) {
	for _, n := range []int{0, 1, 254, 255, 256, 70000} {
		s := string(bytes.Repeat([]byte("a"), n))
		buf := encodeValue(t, TypeString, s)

		want := 1 + n
		if n >= 0xFF {
			want = 5 + n
		}

		if len(buf) != want {
			t.Fatalf("length %d encoded in %d bytes, want %d", n, len(buf), want)
		}

		if got := roundTrip(t, TypeString, s); got != s {
			t.Fatalf("length %d did not round trip", n)
		}
	}
}

func TestWriteTypeCache(t *testing.T) {
	e := newEncoder()

	seq := SequenceOf(TypeBoolean)
	if err := e.writeType(seq); err != nil {
		t.Fatal(err)
	}

	first := append([]byte(nil), e.buf...)
	// marshal.cxx:125-146 assigns the LRU index (0 here), unlike the hand-written
	// decoder vector in test-unmarshal.cxx which uses the ignore index.
	want := make([]byte, 0, 4+len("[]boolean"))
	want = append(want, 20|0x80, 0, 0, byte(len("[]boolean")))
	want = append(want, "[]boolean"...)

	if !bytes.Equal(first, want) {
		t.Fatalf("first writeType = %v, want %v", first, want)
	}

	e.buf = e.buf[:0]
	if err := e.writeType(seq); err != nil {
		t.Fatal(err)
	}

	if !bytes.Equal(e.buf, []byte{20, 0, 0}) {
		t.Fatalf("cached writeType = %v, want [20 0 0]", e.buf)
	}
}

func TestSimpleTypeHasNoCacheFlag(t *testing.T) {
	e := newEncoder()
	if err := e.writeType(TypeLong); err != nil {
		t.Fatal(err)
	}

	if !bytes.Equal(e.buf, []byte{byte(ClassLong)}) {
		t.Fatalf("writeType(long) = %v, want [%d]", e.buf, ClassLong)
	}

	d := newDecoder([]byte{byte(ClassLong) | 0x80, 0, 0}, NewRegistry(), &readerState{})
	if _, err := d.readType(); err == nil {
		t.Fatal("cache flag on simple type accepted, want error")
	}
}

// The reader caches live across blocks, so a later block may reference a type
// introduced earlier without repeating its name.
func TestReaderCachesSpanBlocks(t *testing.T) {
	state := &readerState{}
	reg := testRegistry()

	e := newEncoder()
	if err := e.writeType(testPoint); err != nil {
		t.Fatal(err)
	}

	first := newDecoder(e.buf, reg, state)
	if _, err := first.readType(); err != nil {
		t.Fatalf("first block: %v", err)
	}

	idx, _ := e.types.add(testPoint.Name)

	e.buf = e.buf[:0]
	if err := e.writeType(testPoint); err != nil {
		t.Fatal(err)
	}

	second := newDecoder(e.buf, reg, state)

	got, err := second.readType()
	if err != nil {
		t.Fatalf("second block: %v", err)
	}

	if got != testPoint {
		t.Fatalf("cached type = %v, want %v", got, testPoint)
	}

	if want := []byte{byte(ClassStruct), byte(idx >> 8), byte(idx)}; !bytes.Equal(e.buf, want) {
		t.Fatalf("cached encoding = %v, want %v", e.buf, want)
	}
}

func TestOIDAndTIDCacheReuse(t *testing.T) {
	e := newEncoder()
	if err := e.writeOid("oid-1"); err != nil {
		t.Fatal(err)
	}

	withName := append([]byte(nil), e.buf...)

	e.buf = e.buf[:0]
	if err := e.writeOid("oid-1"); err != nil {
		t.Fatal(err)
	}

	if !bytes.Equal(e.buf, []byte{0, 0, 0}) {
		t.Fatalf("cached OID = %v, want [0 0 0]", e.buf)
	}

	if len(withName) <= len(e.buf) {
		t.Fatal("first OID write did not include the name")
	}

	state := &readerState{}

	d := newDecoder(withName, NewRegistry(), state)
	if oid, err := d.readOid(); err != nil || oid != "oid-1" {
		t.Fatalf("readOid = (%q, %v)", oid, err)
	}

	d = newDecoder(e.buf, NewRegistry(), state)
	if oid, err := d.readOid(); err != nil || oid != "oid-1" {
		t.Fatalf("cached readOid = (%q, %v)", oid, err)
	}

	e.buf = e.buf[:0]
	if err := e.writeTid("tid-1"); err != nil {
		t.Fatal(err)
	}

	tidBytes := append([]byte(nil), e.buf...)

	d = newDecoder(tidBytes, NewRegistry(), state)
	if tid, err := d.readTid(); err != nil || tid != "tid-1" {
		t.Fatalf("readTid = (%q, %v)", tid, err)
	}

	e.buf = e.buf[:0]
	if err := e.writeTid("tid-1"); err != nil {
		t.Fatal(err)
	}

	d = newDecoder(e.buf, NewRegistry(), state)
	if tid, err := d.readTid(); err != nil || tid != "tid-1" {
		t.Fatalf("cached readTid = (%q, %v)", tid, err)
	}
}

func TestNullOIDUsesIgnoreIndex(t *testing.T) {
	e := newEncoder()
	if err := e.writeOid(""); err != nil {
		t.Fatal(err)
	}

	want := []byte{0, byte(cacheIgnore >> 8), byte(cacheIgnore & 0xFF)}
	if !bytes.Equal(e.buf, want) {
		t.Fatalf("null OID = %v, want %v", e.buf, want)
	}

	if got := roundTrip(t, TypeXInterface, Interface{Type: TypeXInterface}); got != (Interface{Type: TypeXInterface}) {
		t.Fatalf("null interface = %#v", got)
	}
}

func TestMalformedInput(t *testing.T) {
	cases := []struct {
		name string
		ty   *Type
		buf  []byte
	}{
		{"boolean out of range", TypeBoolean, []byte{2}},
		{"any of any", TypeAny, []byte{byte(ClassAny)}},
		{"truncated long", TypeLong, []byte{0, 0}},
		{"truncated string", TypeString, []byte{5, 'a'}},
		{"invalid utf8", TypeString, []byte{1, 0xFF}},
		{"sequence longer than block", SequenceOf(TypeLong), []byte{10, 0, 0, 0, 1}},
		{"unknown enum value", testColor, []byte{0, 0, 0, 9}},
		{"excess data", TypeLong, []byte{0, 0, 0, 1, 0}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := newDecoder(tc.buf, testRegistry(), &readerState{})
			if _, err := d.readValue(tc.ty); err != nil {
				return
			}

			if err := d.done(); err == nil {
				t.Fatal("malformed input accepted, want error")
			}
		})
	}
}

func TestCacheIndexOutOfRange(t *testing.T) {
	buf := []byte{byte(ClassStruct) | 0x80, 0x01, 0x00, 0}

	d := newDecoder(buf, NewRegistry(), &readerState{})
	if _, err := d.readType(); err == nil {
		t.Fatal("cache index 256 accepted, want error")
	}
}

func TestUnknownTypeName(t *testing.T) {
	name := "test.NotRegistered"
	buf := make([]byte, 0, 4+len(name))
	buf = append(buf, byte(ClassStruct)|0x80, byte(cacheIgnore>>8), byte(cacheIgnore&0xFF), byte(len(name)))
	buf = append(buf, name...)

	d := newDecoder(buf, NewRegistry(), &readerState{})
	if _, err := d.readType(); err == nil {
		t.Fatal("unregistered type accepted, want error")
	}
}

func TestSequenceOfExceptionRejected(t *testing.T) {
	if _, err := NewRegistry().Lookup("[]com.sun.star.uno.Exception"); err == nil {
		t.Fatal("sequence of exception accepted, want error")
	}
}

func TestOIDRejectsNonASCII(t *testing.T) {
	e := newEncoder()
	if err := e.writeString("中"); err != nil {
		t.Fatal(err)
	}

	e.write16(cacheIgnore)

	d := newDecoder(e.buf, NewRegistry(), &readerState{})
	if _, err := d.readOid(); err == nil {
		t.Fatal("non-ASCII OID accepted, want error")
	}
}

func testRegistry() *Registry {
	r := NewRegistry()
	r.Register(testPoint)
	r.Register(testColor)

	return r
}

func encodeValue(t *testing.T, ty *Type, v any) []byte {
	t.Helper()

	e := newEncoder()
	if err := e.writeValue(ty, v); err != nil {
		t.Fatalf("encode %s: %v", ty.Name, err)
	}

	return e.buf
}

func decodeValue(t *testing.T, buf []byte, ty *Type) any {
	t.Helper()

	d := newDecoder(buf, testRegistry(), &readerState{})

	v, err := d.readValue(ty)
	if err != nil {
		t.Fatalf("decode %s: %v", ty.Name, err)
	}

	if err := d.done(); err != nil {
		t.Fatalf("decode %s: %v", ty.Name, err)
	}

	return v
}

func roundTrip(t *testing.T, ty *Type, v any) any {
	t.Helper()

	return decodeValue(t, encodeValue(t, ty, v), ty)
}
