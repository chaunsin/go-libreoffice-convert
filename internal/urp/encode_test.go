// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package urp

import (
	"bytes"
	"encoding/binary"
	"reflect"
	"runtime"
	"testing"

	"github.com/chaunsin/go-libreoffice-convert/internal/unotype"
)

var (
	testPoint = &unotype.Type{
		Class: unotype.ClassStruct,
		Name:  "test.Point",
		Fields: []unotype.Field{
			{Name: "X", Type: unotype.TypeLong},
			{Name: "Label", Type: unotype.TypeString},
		},
	}
	testColor = &unotype.Type{Class: unotype.ClassEnum, Name: "test.Color", Values: []int32{0, 1, 2}}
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

	if got.Name != "[]boolean" || got.Class != unotype.ClassSequence || got.Elem != unotype.TypeBoolean {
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
		ty   *unotype.Type
		v    any
	}{
		{"void", unotype.TypeVoid, nil},
		{"boolean true", unotype.TypeBoolean, true},
		{"boolean false", unotype.TypeBoolean, false},
		{"byte", unotype.TypeByte, int8(-128)},
		{"short", unotype.TypeShort, int16(-32768)},
		{"unsigned short", unotype.TypeUnsignedShort, uint16(65535)},
		{"char", unotype.TypeChar, uint16(0x4E2D)},
		{"long", unotype.TypeLong, int32(-2147483648)},
		{"unsigned long", unotype.TypeUnsignedLong, uint32(4294967295)},
		{"hyper", unotype.TypeHyper, int64(-9223372036854775808)},
		{"unsigned hyper", unotype.TypeUnsignedHyper, uint64(18446744073709551615)},
		{"float", unotype.TypeFloat, float32(1.5)},
		{"double", unotype.TypeDouble, float64(-2.25)},
		{"string", unotype.TypeString, "文档转换 PDF"},
		{"empty string", unotype.TypeString, ""},
		{"type", unotype.TypeType, unotype.TypeString},
		{"enum", testColor, int32(2)},
		{"any long", unotype.TypeAny, unotype.Any{Type: unotype.TypeLong, Value: int32(7)}},
		{"any void", unotype.TypeAny, unotype.Any{Type: unotype.TypeVoid}},
		{"sequence long", unotype.SequenceOf(unotype.TypeLong), []any{int32(1), int32(-2)}},
		{"sequence empty", unotype.SequenceOf(unotype.TypeLong), []any{}},
		{"sequence byte", unotype.SequenceOf(unotype.TypeByte), []byte{0, 1, 255}},
		{"sequence string", unotype.SequenceOf(unotype.TypeString), []any{"a", "b"}},
		{"nested sequence", unotype.SequenceOf(unotype.SequenceOf(unotype.TypeLong)), []any{[]any{int32(1)}}},
		{"struct", testPoint, &unotype.Struct{Type: testPoint, Values: []any{int32(3), "x"}}},
		{"interface", unotype.TypeXInterface, unotype.Interface{OID: "abc123", Type: unotype.TypeXInterface}},
		{"null interface", unotype.TypeXInterface, unotype.Interface{Type: unotype.TypeXInterface}},
		{"exception", unotype.TypeRuntimeException, &unotype.Struct{
			Type:   unotype.TypeRuntimeException,
			Values: []any{"boom", unotype.Interface{Type: unotype.TypeXInterface}},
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
	v := &unotype.Struct{
		Type:   TypeInvalidProtocolChange,
		Values: []any{"bad", unotype.Interface{Type: unotype.TypeXInterface}, &unotype.Struct{Type: TypeProtocolProperty, Values: []any{"X", unotype.Any{Type: unotype.TypeVoid}}}, int32(1)},
	}

	got := roundTrip(t, TypeInvalidProtocolChange, v)
	if !reflect.DeepEqual(got, v) {
		t.Fatalf("round trip = %#v, want %#v", got, v)
	}
}

func TestCompressedLengthBoundary(t *testing.T) {
	for _, n := range []int{0, 1, 254, 255, 256, 70000} {
		s := string(bytes.Repeat([]byte("a"), n))
		buf := encodeValue(t, unotype.TypeString, s)

		want := 1 + n
		if n >= 0xFF {
			want = 5 + n
		}

		if len(buf) != want {
			t.Fatalf("length %d encoded in %d bytes, want %d", n, len(buf), want)
		}

		if got := roundTrip(t, unotype.TypeString, s); got != s {
			t.Fatalf("length %d did not round trip", n)
		}
	}
}

func TestWriteTypeCache(t *testing.T) {
	e := newEncoder()

	seq := unotype.SequenceOf(unotype.TypeBoolean)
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
	if err := e.writeType(unotype.TypeLong); err != nil {
		t.Fatal(err)
	}

	if !bytes.Equal(e.buf, []byte{byte(unotype.ClassLong)}) {
		t.Fatalf("writeType(long) = %v, want [%d]", e.buf, unotype.ClassLong)
	}

	d := newDecoder([]byte{byte(unotype.ClassLong) | 0x80, 0, 0}, NewRegistry(), &readerState{})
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

	if want := []byte{byte(unotype.ClassStruct), byte(idx >> 8), byte(idx)}; !bytes.Equal(e.buf, want) {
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

	if got := roundTrip(t, unotype.TypeXInterface, unotype.Interface{Type: unotype.TypeXInterface}); got != (unotype.Interface{Type: unotype.TypeXInterface}) {
		t.Fatalf("null interface = %#v", got)
	}
}

func TestMalformedInput(t *testing.T) {
	cases := []struct {
		name string
		ty   *unotype.Type
		buf  []byte
	}{
		{"boolean out of range", unotype.TypeBoolean, []byte{2}},
		{"any of any", unotype.TypeAny, []byte{byte(unotype.ClassAny)}},
		{"truncated long", unotype.TypeLong, []byte{0, 0}},
		{"truncated string", unotype.TypeString, []byte{5, 'a'}},
		{"invalid utf8", unotype.TypeString, []byte{1, 0xFF}},
		{"sequence longer than block", unotype.SequenceOf(unotype.TypeLong), []byte{10, 0, 0, 0, 1}},
		{"unknown enum value", testColor, []byte{0, 0, 0, 9}},
		{"excess data", unotype.TypeLong, []byte{0, 0, 0, 1, 0}},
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
	buf := []byte{byte(unotype.ClassStruct) | 0x80, 0x01, 0x00, 0}

	d := newDecoder(buf, NewRegistry(), &readerState{})
	if _, err := d.readType(); err == nil {
		t.Fatal("cache index 256 accepted, want error")
	}
}

func TestUnknownTypeName(t *testing.T) {
	name := "test.NotRegistered"
	buf := make([]byte, 0, 4+len(name))
	buf = append(buf, byte(unotype.ClassStruct)|0x80, byte(cacheIgnore>>8), byte(cacheIgnore&0xFF), byte(len(name)))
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

func TestSimpleClass(t *testing.T) {
	for class := unotype.ClassVoid; class <= unotype.ClassAny; class++ {
		if !simpleClass(class) {
			t.Fatalf("TypeClass(%d) should be simple", class)
		}
	}

	for _, class := range []unotype.TypeClass{unotype.ClassEnum, unotype.ClassStruct, unotype.ClassException, unotype.ClassSequence, unotype.ClassInterface, unotype.TypeClass(99)} {
		if simpleClass(class) {
			t.Fatalf("TypeClass(%d) should not be simple", class)
		}
	}
}

func TestDecodeCacheIgnoreAndOutOfBounds(t *testing.T) {
	// 1. readType with cache-reference flag (0x80 bit clear) and cacheIgnore index (0xFFFF)
	typePayload := []byte{
		byte(unotype.ClassStruct), // flags & 0x80 == 0, class = ClassStruct
		0xFF, 0xFF,                // cacheIgnore (0xFFFF)
	}

	d := newDecoder(typePayload, NewRegistry(), &readerState{})
	if _, err := d.readType(); err == nil {
		t.Fatal("readType with cacheIgnore succeeded, want error")
	}

	// readType with out-of-bounds cache index (> 256)
	typeOutOfBounds := []byte{
		byte(unotype.ClassStruct),
		0x01, 0x00, // index 256 >= cacheSize (256)
	}

	d = newDecoder(typeOutOfBounds, NewRegistry(), &readerState{})
	if _, err := d.readType(); err == nil {
		t.Fatal("readType with out-of-bounds index succeeded, want error")
	}

	// 2. readTid with empty tid and cacheIgnore (0xFFFF)
	tidPayload := []byte{
		0x00,       // empty bytes (len = 0)
		0xFF, 0xFF, // cacheIgnore (0xFFFF)
	}

	d = newDecoder(tidPayload, NewRegistry(), &readerState{})
	if _, err := d.readTid(); err == nil {
		t.Fatal("readTid with cacheIgnore succeeded, want error")
	}

	// readTid with out-of-bounds cache index (> 256)
	tidOutOfBounds := []byte{
		0x00,
		0x01, 0x00, // index 256
	}

	d = newDecoder(tidOutOfBounds, NewRegistry(), &readerState{})
	if _, err := d.readTid(); err == nil {
		t.Fatal("readTid with out-of-bounds index succeeded, want error")
	}

	// 3. readOid with empty oid and out-of-bounds cache index (> 256)
	oidOutOfBounds := []byte{
		0x00,       // empty string (len = 0)
		0x01, 0x00, // index 256
	}

	d = newDecoder(oidOutOfBounds, NewRegistry(), &readerState{})
	if _, err := d.readOid(); err == nil {
		t.Fatal("readOid with out-of-bounds index succeeded, want error")
	}
}

// M1: a claimed sequence length must not reserve memory for elements that
// cannot fit on the wire, and growth must follow decoded elements.

func TestSequenceLengthTightenedByElementSize(t *testing.T) {
	const n = 1 << 20

	buf := make([]byte, 5+n)
	buf[0] = 0xFF
	binary.BigEndian.PutUint32(buf[1:5], n)

	var before, after runtime.MemStats

	runtime.ReadMemStats(&before)

	d := newDecoder(buf, testRegistry(), &readerState{})
	_, err := d.readValue(unotype.SequenceOf(unotype.TypeLong))

	runtime.ReadMemStats(&after)

	if err == nil {
		t.Fatal("sequence length beyond the element budget accepted, want error")
	}
	// The old cap=n pre-allocation reserved 16 MiB before decoding element one.
	if grew := after.TotalAlloc - before.TotalAlloc; grew > 8<<20 {
		t.Fatalf("rejected sequence allocated %d bytes, want no large pre-allocation", grew)
	}
}

func TestSequenceManyEmptyStrings(t *testing.T) {
	const n = 100000

	buf := make([]byte, 5+n)
	buf[0] = 0xFF
	binary.BigEndian.PutUint32(buf[1:5], n)

	d := newDecoder(buf, testRegistry(), &readerState{})

	v, err := d.readValue(unotype.SequenceOf(unotype.TypeString))
	if err != nil {
		t.Fatalf("readValue: %v", err)
	}

	items, ok := v.([]any)
	if !ok || len(items) != n {
		t.Fatalf("decoded %T of length %d, want []any of length %d", v, len(items), n)
	}

	if err := d.done(); err != nil {
		t.Fatalf("done: %v", err)
	}
}

func TestEncodeRejectsAnyOfAnyAndEmptyIDs(t *testing.T) {
	e := newEncoder()
	if err := e.writeValue(unotype.TypeAny, unotype.Any{Type: unotype.TypeAny, Value: int32(1)}); err == nil {
		t.Fatal("encode any<any> accepted, want error")
	}

	if err := e.writeTid(""); err == nil {
		t.Fatal("writeTid(\"\") accepted, want error")
	}

	w := newWriter()
	if err := w.writeRequest(&Request{
		TID: "", OID: "oid-1", Iface: unotype.TypeXInterface, Method: unotype.MethodRelease,
	}); err == nil {
		t.Fatal("writeRequest with empty TID accepted, want error")
	}

	if err := w.writeRequest(&Request{
		TID: "tid-1", OID: "", Iface: unotype.TypeXInterface, Method: unotype.MethodRelease,
	}); err == nil {
		t.Fatal("writeRequest with empty OID accepted, want error")
	}

	if err := w.writeReply(&Reply{
		TID: "", Method: MethodRequestChange, Return: int32(1),
	}); err == nil {
		t.Fatal("writeReply with empty TID accepted, want error")
	}
}

func testRegistry() *unotype.Registry {
	r := NewRegistry()
	r.Register(testPoint)
	r.Register(testColor)

	return r
}

func encodeValue(t *testing.T, ty *unotype.Type, v any) []byte {
	t.Helper()

	e := newEncoder()
	if err := e.writeValue(ty, v); err != nil {
		t.Fatalf("encode %s: %v", ty.Name, err)
	}

	return e.buf
}

func decodeValue(t *testing.T, buf []byte, ty *unotype.Type) any {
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

func roundTrip(t *testing.T, ty *unotype.Type, v any) any {
	t.Helper()

	return decodeValue(t, encodeValue(t, ty, v), ty)
}
