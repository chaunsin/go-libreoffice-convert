// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package urp

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"unicode/utf8"
)

// encoder marshals UNO values into a URP message body.
//
// Go representation of UNO values (see also decoder.readValue):
//
//	void            nil
//	boolean         bool
//	byte            int8
//	short           int16      unsigned short  uint16
//	char            uint16     (one UTF-16 code unit)
//	long            int32      unsigned long   uint32
//	hyper           int64      unsigned hyper  uint64
//	float           float32    double          float64
//	enum            int32
//	string          string
//	type            *Type
//	any             Any
//	sequence<T>     []any, or []byte when T is byte
//	struct/except   *Struct
//	interface       Interface
type encoder struct {
	buf   []byte
	types *lruCache[string]
	oids  *lruCache[string]
	tids  *lruCache[string]
}

func newEncoder() *encoder {
	return &encoder{
		types: newLRUCache[string](cacheSize),
		oids:  newLRUCache[string](cacheSize),
		tids:  newLRUCache[string](cacheSize),
	}
}

// encoderSnapshot captures the writer caches at a message boundary so a
// failed encoding can be rolled back (see writer.writeRequest).
type encoderSnapshot struct {
	types *lruCache[string]
	oids  *lruCache[string]
	tids  *lruCache[string]
}

func (e *encoder) snapshot() encoderSnapshot {
	return encoderSnapshot{types: e.types.clone(), oids: e.oids.clone(), tids: e.tids.clone()}
}

func (e *encoder) restore(s encoderSnapshot) {
	e.types, e.oids, e.tids = s.types, s.oids, s.tids
}

func (e *encoder) write8(v uint8) { e.buf = append(e.buf, v) }

func (e *encoder) write16(v uint16) { e.buf = binary.BigEndian.AppendUint16(e.buf, v) }

func (e *encoder) write32(v uint32) { e.buf = binary.BigEndian.AppendUint32(e.buf, v) }

func (e *encoder) write64(v uint64) { e.buf = binary.BigEndian.AppendUint64(e.buf, v) }

// writeCompressed encodes a length: one byte below 0xFF, otherwise 0xFF plus a
// big-endian uint32 (marshal.cxx:61-68).
func (e *encoder) writeCompressed(v uint32) {
	if v < 0xFF {
		e.write8(uint8(v))
		return
	}

	e.write8(0xFF)
	e.write32(v)
}

func (e *encoder) writeString(s string) error {
	if !utf8.ValidString(s) {
		return errors.New("urp: string is not valid UTF-8")
	}

	e.writeCompressed(uint32(len(s)))
	e.buf = append(e.buf, s...)
	return nil
}

// writeType encodes a type description (marshal.cxx:125-146).
func (e *encoder) writeType(t *Type) error {
	if t == nil {
		return errors.New("urp: nil type")
	}

	if t.Class.simple() {
		e.write8(uint8(t.Class))
		return nil
	}

	idx, found := e.types.add(t.Name)
	if found {
		e.write8(uint8(t.Class))
	} else {
		e.write8(uint8(t.Class) | 0x80)
	}

	e.write16(idx)

	if !found {
		return e.writeString(t.Name)
	}
	return nil
}

// writeOid encodes an object ID (marshal.cxx:148-165). An empty OID is null and
// always uses the ignore index.
func (e *encoder) writeOid(oid string) error {
	if oid == "" {
		e.write8(0)
		e.write16(cacheIgnore)
		return nil
	}

	idx, found := e.oids.add(oid)
	if found {
		e.write8(0)
	} else if err := e.writeString(oid); err != nil {
		return err
	}

	e.write16(idx)
	return nil
}

// writeTid encodes a thread ID (marshal.cxx:167-182).
func (e *encoder) writeTid(tid string) error {
	idx, found := e.tids.add(tid)
	if found {
		e.write8(0)
	} else {
		e.writeCompressed(uint32(len(tid)))
		e.buf = append(e.buf, tid...)
	}

	e.write16(idx)
	return nil
}

func (e *encoder) writeValue(t *Type, v any) error {
	if t == nil {
		return errors.New("urp: nil value type")
	}

	switch t.Class {
	case ClassVoid:
		return nil
	case ClassBoolean:
		b, ok := v.(bool)
		if !ok {
			return typeMismatch(t, v)
		}

		if b {
			e.write8(1)
		} else {
			e.write8(0)
		}
		return nil
	case ClassByte:
		n, ok := v.(int8)
		if !ok {
			return typeMismatch(t, v)
		}

		e.write8(uint8(n))
		return nil
	case ClassChar:
		n, ok := v.(uint16)
		if !ok {
			return typeMismatch(t, v)
		}

		e.write16(n)
		return nil
	case ClassShort:
		n, ok := v.(int16)
		if !ok {
			return typeMismatch(t, v)
		}

		e.write16(uint16(n))
		return nil
	case ClassUnsignedShort:
		n, ok := v.(uint16)
		if !ok {
			return typeMismatch(t, v)
		}

		e.write16(n)
		return nil
	case ClassLong:
		n, ok := v.(int32)
		if !ok {
			return typeMismatch(t, v)
		}

		e.write32(uint32(n))
		return nil
	case ClassUnsignedLong:
		n, ok := v.(uint32)
		if !ok {
			return typeMismatch(t, v)
		}

		e.write32(n)
		return nil
	case ClassFloat:
		n, ok := v.(float32)
		if !ok {
			return typeMismatch(t, v)
		}

		e.write32(math.Float32bits(n))
		return nil
	case ClassEnum:
		n, ok := v.(int32)
		if !ok {
			return typeMismatch(t, v)
		}

		e.write32(uint32(n))
		return nil
	case ClassHyper:
		n, ok := v.(int64)
		if !ok {
			return typeMismatch(t, v)
		}

		e.write64(uint64(n))
		return nil
	case ClassUnsignedHyper:
		n, ok := v.(uint64)
		if !ok {
			return typeMismatch(t, v)
		}

		e.write64(n)
		return nil
	case ClassDouble:
		n, ok := v.(float64)
		if !ok {
			return typeMismatch(t, v)
		}

		e.write64(math.Float64bits(n))
		return nil
	case ClassString:
		s, ok := v.(string)
		if !ok {
			return typeMismatch(t, v)
		}
		return e.writeString(s)
	case ClassType:
		t2, ok := v.(*Type)
		if !ok {
			return typeMismatch(t, v)
		}
		return e.writeType(t2)
	case ClassAny:
		a, ok := v.(Any)
		if !ok {
			return typeMismatch(t, v)
		}

		if a.Type == nil {
			return errors.New("urp: any without a type")
		}

		if err := e.writeType(a.Type); err != nil {
			return err
		}
		return e.writeValue(a.Type, a.Value)
	case ClassSequence:
		return e.writeSequence(t, v)
	case ClassStruct, ClassException:
		s, ok := v.(*Struct)
		if !ok {
			return typeMismatch(t, v)
		}

		types := t.MemberTypes()
		if len(s.Values) != len(types) {
			return fmt.Errorf("urp: %s has %d members, got %d values", t.Name, len(types), len(s.Values))
		}

		for i, mt := range types {
			if err := e.writeValue(mt, s.Values[i]); err != nil {
				return err
			}
		}
		return nil
	case ClassInterface:
		iface, ok := v.(Interface)
		if !ok {
			return typeMismatch(t, v)
		}
		return e.writeOid(iface.OID)
	default:
		return fmt.Errorf("urp: cannot encode type class %d", t.Class)
	}
}

func (e *encoder) writeSequence(t *Type, v any) error {
	if t.Elem == nil {
		return fmt.Errorf("urp: sequence type %s has no component type", t.Name)
	}

	if t.Elem.Class == ClassByte {
		b, ok := v.([]byte)
		if !ok {
			return typeMismatch(t, v)
		}

		e.writeCompressed(uint32(len(b)))
		e.buf = append(e.buf, b...)
		return nil
	}

	items, ok := v.([]any)
	if !ok {
		return typeMismatch(t, v)
	}

	e.writeCompressed(uint32(len(items)))

	for _, item := range items {
		if err := e.writeValue(t.Elem, item); err != nil {
			return err
		}
	}
	return nil
}

func typeMismatch(t *Type, v any) error {
	return fmt.Errorf("urp: cannot encode %T as %s", v, t.Name)
}
