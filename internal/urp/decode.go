// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package urp

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"slices"
	"unicode/utf8"

	"github.com/chaunsin/go-libreoffice-convert/internal/unotype"
)

// readerState holds the reader-side caches, which persist across blocks
// (binaryurp/source/readerstate.hxx).
type readerState struct {
	types indexCache[*unotype.Type]
	oids  indexCache[string]
	tids  indexCache[string]
}

// decoder unmarshals UNO values from a URP message body
// (binaryurp/source/unmarshal.cxx).
type decoder struct {
	buf   []byte
	pos   int
	reg   *unotype.Registry
	state *readerState
}

func newDecoder(buf []byte, reg *unotype.Registry, state *readerState) *decoder {
	return &decoder{buf: buf, reg: reg, state: state}
}

func (d *decoder) remaining() int { return len(d.buf) - d.pos }

func (d *decoder) need(n int) error {
	if n < 0 || d.remaining() < n {
		return fmt.Errorf("urp: read past end of block (need %d, have %d)", n, d.remaining())
	}
	return nil
}

func (d *decoder) read8() (uint8, error) {
	if err := d.need(1); err != nil {
		return 0, err
	}

	v := d.buf[d.pos]
	d.pos++
	return v, nil
}

func (d *decoder) read16() (uint16, error) {
	if err := d.need(2); err != nil {
		return 0, err
	}

	v := binary.BigEndian.Uint16(d.buf[d.pos:])
	d.pos += 2
	return v, nil
}

func (d *decoder) read32() (uint32, error) {
	if err := d.need(4); err != nil {
		return 0, err
	}

	v := binary.BigEndian.Uint32(d.buf[d.pos:])
	d.pos += 4
	return v, nil
}

func (d *decoder) read64() (uint64, error) {
	if err := d.need(8); err != nil {
		return 0, err
	}

	v := binary.BigEndian.Uint64(d.buf[d.pos:])
	d.pos += 8
	return v, nil
}

func (d *decoder) readCompressed() (uint32, error) {
	n, err := d.read8()
	if err != nil {
		return 0, err
	}

	if n != 0xFF {
		return uint32(n), nil
	}
	return d.read32()
}

func (d *decoder) readCacheIndex() (uint16, error) {
	idx, err := d.read16()
	if err != nil {
		return 0, err
	}

	if idx >= cacheSize && idx != cacheIgnore {
		return 0, fmt.Errorf("urp: cache index %d out of range", idx)
	}
	return idx, nil
}

// readBytes reads a compressed-length byte payload. The result aliases the
// block buffer and is only valid until the next read.
func (d *decoder) readBytes() ([]byte, error) {
	n, err := d.readCompressed()
	if err != nil {
		return nil, err
	}

	if err := d.need(int(n)); err != nil {
		return nil, err
	}

	b := d.buf[d.pos : d.pos+int(n)]
	d.pos += int(n)

	return b, nil
}

func (d *decoder) readString() (string, error) {
	b, err := d.readBytes()
	if err != nil {
		return "", err
	}

	if !utf8.Valid(b) {
		return "", errors.New("urp: string does not contain UTF-8")
	}

	return string(b), nil
}

// readType decodes a type description (unmarshal.cxx:124-202).
func (d *decoder) readType() (*unotype.Type, error) {
	flags, err := d.read8()
	if err != nil {
		return nil, err
	}

	tc := unotype.TypeClass(flags & 0x7F)
	if simpleClass(tc) {
		if flags&0x80 != 0 {
			return nil, fmt.Errorf("urp: cache flag set on simple type %s", tc)
		}
		return tc.Type(), nil
	}

	switch tc {
	case unotype.ClassSequence, unotype.ClassEnum, unotype.ClassStruct, unotype.ClassException, unotype.ClassInterface:
	default:
		return nil, fmt.Errorf("urp: unknown type class %d", tc)
	}

	idx, err := d.readCacheIndex()
	if err != nil {
		return nil, err
	}

	if flags&0x80 == 0 {
		if idx == cacheIgnore {
			return nil, fmt.Errorf("urp: unknown type cache index %d", idx)
		}

		t := d.state.types.get(idx)
		if t == nil {
			return nil, fmt.Errorf("urp: unknown type cache index %d", idx)
		}
		return t, nil
	}

	name, err := d.readString()
	if err != nil {
		return nil, err
	}

	t, err := d.reg.Lookup(name)
	if err != nil {
		return nil, err
	}

	if t.Class != tc {
		return nil, fmt.Errorf("urp: type %q has class %s, wire says %s", name, t.Class, tc)
	}

	if idx != cacheIgnore {
		d.state.types.set(idx, t)
	}
	return t, nil
}

// readOid decodes an object ID (unmarshal.cxx:204-224).
func (d *decoder) readOid() (string, error) {
	oid, err := d.readString()
	if err != nil {
		return "", err
	}

	for i := range len(oid) {
		if oid[i] > 0x7F {
			return "", errors.New("urp: OID contains non-ASCII character")
		}
	}

	idx, err := d.readCacheIndex()
	if err != nil {
		return "", err
	}

	if oid == "" && idx != cacheIgnore {
		cached := d.state.oids.get(idx)
		if cached == "" {
			return "", fmt.Errorf("urp: unknown OID cache index %d", idx)
		}
		return cached, nil
	}

	if idx != cacheIgnore {
		d.state.oids.set(idx, oid)
	}
	return oid, nil
}

// readTid decodes a thread ID (unmarshal.cxx:226-247). A TID is a
// sequence<sal_Int8>, so unlike a string it is not required to be UTF-8.
func (d *decoder) readTid() (string, error) {
	b, err := d.readBytes()
	if err != nil {
		return "", err
	}

	tid := string(b)

	idx, err := d.readCacheIndex()
	if err != nil {
		return "", err
	}

	if tid == "" {
		if idx == cacheIgnore {
			return "", fmt.Errorf("urp: unknown TID cache index %d", idx)
		}

		cached := d.state.tids.get(idx)
		if cached == "" {
			return "", fmt.Errorf("urp: unknown TID cache index %d", idx)
		}
		return cached, nil
	}

	if idx != cacheIgnore {
		d.state.tids.set(idx, tid)
	}
	return tid, nil
}

func (d *decoder) readValue(t *unotype.Type) (any, error) {
	if t == nil {
		return nil, errors.New("urp: nil value type")
	}

	switch t.Class {
	case unotype.ClassVoid:
		return nil, nil //nolint:nilnil // a void value is nil, and that is not an error
	case unotype.ClassBoolean:
		v, err := d.read8()
		if err != nil {
			return nil, err
		}

		if v > 1 {
			return nil, fmt.Errorf("urp: boolean of unknown value %d", v)
		}
		return v == 1, nil
	case unotype.ClassByte:
		v, err := d.read8()
		return int8(v), err
	case unotype.ClassChar:
		v, err := d.read16()
		return v, err
	case unotype.ClassShort:
		v, err := d.read16()
		return int16(v), err
	case unotype.ClassUnsignedShort:
		v, err := d.read16()
		return v, err
	case unotype.ClassLong:
		v, err := d.read32()
		return int32(v), err
	case unotype.ClassUnsignedLong:
		v, err := d.read32()
		return v, err
	case unotype.ClassFloat:
		v, err := d.read32()
		return math.Float32frombits(v), err
	case unotype.ClassEnum:
		v, err := d.read32()
		if err != nil {
			return nil, err
		}

		n := int32(v)
		if len(t.Values) > 0 && !slices.Contains(t.Values, n) {
			return nil, fmt.Errorf("urp: unknown value %d for enum %s", n, t.Name)
		}
		return n, nil
	case unotype.ClassHyper:
		v, err := d.read64()
		return int64(v), err
	case unotype.ClassUnsignedHyper:
		v, err := d.read64()
		return v, err
	case unotype.ClassDouble:
		v, err := d.read64()
		return math.Float64frombits(v), err
	case unotype.ClassString:
		return d.readString()
	case unotype.ClassType:
		return d.readType()
	case unotype.ClassAny:
		t2, err := d.readType()
		if err != nil {
			return nil, err
		}

		if t2.Class == unotype.ClassAny {
			return nil, errors.New("urp: any of type any")
		}

		v, err := d.readValue(t2)
		if err != nil {
			return nil, err
		}
		return unotype.Any{Type: t2, Value: v}, nil
	case unotype.ClassSequence:
		return d.readSequence(t)
	case unotype.ClassStruct, unotype.ClassException:
		types := t.MemberTypes()

		values := make([]any, 0, len(types))
		for _, mt := range types {
			v, err := d.readValue(mt)
			if err != nil {
				return nil, err
			}

			values = append(values, v)
		}
		return &unotype.Struct{Type: t, Values: values}, nil
	case unotype.ClassInterface:
		oid, err := d.readOid()
		if err != nil {
			return nil, err
		}
		return unotype.Interface{OID: oid, Type: t}, nil
	default:
		return nil, fmt.Errorf("urp: cannot decode type class %d", t.Class)
	}
}

func (d *decoder) readSequence(t *unotype.Type) (any, error) {
	if t.Elem == nil {
		return nil, fmt.Errorf("urp: sequence type %s has no component type", t.Name)
	}

	n, err := d.readCompressed()
	if err != nil {
		return nil, err
	}
	// Every element needs at least one byte on the wire; reject lengths that
	// cannot possibly fit before allocating.
	if uint64(n) > uint64(d.remaining()) {
		return nil, fmt.Errorf("urp: sequence length %d exceeds remaining block", n)
	}

	if elemMin := minWireSize(t.Elem); elemMin > 0 && uint64(n) > uint64(d.remaining())/uint64(elemMin) {
		return nil, fmt.Errorf("urp: sequence length %d of %s exceeds remaining block", n, t.Elem.Name)
	}

	if t.Elem.Class == unotype.ClassByte {
		b := bytes.Clone(d.buf[d.pos : d.pos+int(n)])
		d.pos += int(n)
		return b, nil
	}

	// Grow with decoded elements instead of reserving cap=n: a claimed length
	// must not force a large allocation before the elements are validated.
	items := make([]any, 0, min(n, 1024))
	for range n {
		v, err := d.readValue(t.Elem)
		if err != nil {
			return nil, err
		}

		items = append(items, v)
	}
	return items, nil
}

// minWireSize is the fewest bytes one value of t can occupy on the wire, so a
// claimed sequence length can be rejected before any element is decoded.
func minWireSize(t *unotype.Type) int {
	switch t.Class {
	case unotype.ClassVoid:
		return 0
	case unotype.ClassBoolean, unotype.ClassByte, unotype.ClassString, unotype.ClassType, unotype.ClassAny, unotype.ClassSequence:
		// any<void> is a bare type byte; an empty sequence is a zero length.
		return 1
	case unotype.ClassChar, unotype.ClassShort, unotype.ClassUnsignedShort:
		return 2
	case unotype.ClassLong, unotype.ClassUnsignedLong, unotype.ClassFloat, unotype.ClassEnum:
		return 4
	case unotype.ClassHyper, unotype.ClassUnsignedHyper, unotype.ClassDouble:
		return 8
	case unotype.ClassInterface:
		return 3 // null OID: zero length plus the ignore index
	case unotype.ClassStruct, unotype.ClassException:
		n := 0
		for _, mt := range t.MemberTypes() {
			n += minWireSize(mt)
		}
		return n
	default:
		return 1
	}
}

// done reports whether the whole block was consumed (unmarshal.cxx:353-359).
func (d *decoder) done() error {
	if d.pos != len(d.buf) {
		return fmt.Errorf("urp: block contains %d excess bytes", d.remaining())
	}
	return nil
}
