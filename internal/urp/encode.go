// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package urp

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"slices"
	"unicode/utf8"

	"github.com/chaunsin/go-libreoffice-convert/internal/unotype"
)

// simpleClass reports whether the type class is encoded as a bare class byte
// with no cache index (marshal.cxx:132, unmarshal.cxx:128-148).
func simpleClass(c unotype.TypeClass) bool { return c <= unotype.ClassAny }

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
//	type            *unotype.Type
//	any             unotype.Any
//	sequence<T>     []any, or []byte when T is byte
//	struct/except   *unotype.Struct
//	interface       unotype.Interface
type encoder struct {
	buf       []byte
	types     *lruCache[string]
	oids      *lruCache[string]
	tids      *lruCache[string]
	undo      []cacheUndo[string]
	recording bool
}

func newEncoder() *encoder {
	return &encoder{
		types: newLRUCache[string](cacheSize),
		oids:  newLRUCache[string](cacheSize),
		tids:  newLRUCache[string](cacheSize),
		undo:  make([]cacheUndo[string], 0, 16),
	}
}

func (e *encoder) beginTx() {
	clear(e.undo)
	e.undo = e.undo[:0]
	e.recording = true
}

func (e *encoder) commit() {
	clear(e.undo)
	e.undo = e.undo[:0]
	e.recording = false
}

func (e *encoder) rollback() {
	for _, v := range slices.Backward(e.undo) {
		v.target.applyUndo(v)
	}

	clear(e.undo)
	e.undo = e.undo[:0]
	e.recording = false
}

func (e *encoder) undoLog() *[]cacheUndo[string] {
	if !e.recording {
		return nil
	}
	return &e.undo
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

	if uint64(len(s)) > math.MaxUint32 {
		return fmt.Errorf("urp: string length %d exceeds uint32", len(s))
	}

	e.writeCompressed(uint32(len(s)))
	e.buf = append(e.buf, s...)
	return nil
}

// writeType encodes a type description (marshal.cxx:125-146).
func (e *encoder) writeType(t *unotype.Type) error {
	if t == nil {
		return errors.New("urp: nil type")
	}

	if simpleClass(t.Class) {
		e.write8(uint8(t.Class))
		return nil
	}

	idx, found := e.types.addUndo(t.Name, e.undoLog())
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

	idx, found := e.oids.addUndo(oid, e.undoLog())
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
	if tid == "" {
		return errors.New("urp: empty TID")
	}

	if uint64(len(tid)) > math.MaxUint32 {
		return fmt.Errorf("urp: TID length %d exceeds uint32", len(tid))
	}

	idx, found := e.tids.addUndo(tid, e.undoLog())
	if found {
		e.write8(0)
	} else {
		e.writeCompressed(uint32(len(tid)))
		e.buf = append(e.buf, tid...)
	}

	e.write16(idx)
	return nil
}

func (e *encoder) writeValue(t *unotype.Type, v any) error {
	if t == nil {
		return errors.New("urp: nil value type")
	}

	switch t.Class {
	case unotype.ClassVoid:
		return nil
	case unotype.ClassBoolean:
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
	case unotype.ClassByte:
		n, ok := v.(int8)
		if !ok {
			return typeMismatch(t, v)
		}

		e.write8(uint8(n))
		return nil
	case unotype.ClassChar:
		n, ok := v.(uint16)
		if !ok {
			return typeMismatch(t, v)
		}

		e.write16(n)
		return nil
	case unotype.ClassShort:
		n, ok := v.(int16)
		if !ok {
			return typeMismatch(t, v)
		}

		e.write16(uint16(n))
		return nil
	case unotype.ClassUnsignedShort:
		n, ok := v.(uint16)
		if !ok {
			return typeMismatch(t, v)
		}

		e.write16(n)
		return nil
	case unotype.ClassLong:
		n, ok := v.(int32)
		if !ok {
			return typeMismatch(t, v)
		}

		e.write32(uint32(n))
		return nil
	case unotype.ClassUnsignedLong:
		n, ok := v.(uint32)
		if !ok {
			return typeMismatch(t, v)
		}

		e.write32(n)
		return nil
	case unotype.ClassFloat:
		n, ok := v.(float32)
		if !ok {
			return typeMismatch(t, v)
		}

		e.write32(math.Float32bits(n))
		return nil
	case unotype.ClassEnum:
		n, ok := v.(int32)
		if !ok {
			return typeMismatch(t, v)
		}

		e.write32(uint32(n))
		return nil
	case unotype.ClassHyper:
		n, ok := v.(int64)
		if !ok {
			return typeMismatch(t, v)
		}

		e.write64(uint64(n))
		return nil
	case unotype.ClassUnsignedHyper:
		n, ok := v.(uint64)
		if !ok {
			return typeMismatch(t, v)
		}

		e.write64(n)
		return nil
	case unotype.ClassDouble:
		n, ok := v.(float64)
		if !ok {
			return typeMismatch(t, v)
		}

		e.write64(math.Float64bits(n))
		return nil
	case unotype.ClassString:
		s, ok := v.(string)
		if !ok {
			return typeMismatch(t, v)
		}
		return e.writeString(s)
	case unotype.ClassType:
		t2, ok := v.(*unotype.Type)
		if !ok {
			return typeMismatch(t, v)
		}
		return e.writeType(t2)
	case unotype.ClassAny:
		a, ok := v.(unotype.Any)
		if !ok {
			return typeMismatch(t, v)
		}

		if a.Type == nil {
			return errors.New("urp: any without a type")
		}

		if a.Type.Class == unotype.ClassAny {
			return errors.New("urp: any of type any")
		}

		if err := e.writeType(a.Type); err != nil {
			return err
		}
		return e.writeValue(a.Type, a.Value)
	case unotype.ClassSequence:
		return e.writeSequence(t, v)
	case unotype.ClassStruct, unotype.ClassException:
		s, ok := v.(*unotype.Struct)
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
	case unotype.ClassInterface:
		iface, ok := v.(unotype.Interface)
		if !ok {
			return typeMismatch(t, v)
		}
		return e.writeOid(iface.OID)
	default:
		return fmt.Errorf("urp: cannot encode type class %d", t.Class)
	}
}

func (e *encoder) writeSequence(t *unotype.Type, v any) error {
	if t.Elem == nil {
		return fmt.Errorf("urp: sequence type %s has no component type", t.Name)
	}

	if t.Elem.Class == unotype.ClassByte {
		b, ok := v.([]byte)
		if !ok {
			return typeMismatch(t, v)
		}

		if uint64(len(b)) > math.MaxUint32 {
			return fmt.Errorf("urp: byte sequence length %d exceeds uint32", len(b))
		}

		e.writeCompressed(uint32(len(b)))
		e.buf = append(e.buf, b...)
		return nil
	}

	items, ok := v.([]any)
	if !ok {
		return typeMismatch(t, v)
	}

	if uint64(len(items)) > math.MaxUint32 {
		return fmt.Errorf("urp: sequence length %d exceeds uint32", len(items))
	}

	e.writeCompressed(uint32(len(items)))

	for _, item := range items {
		if err := e.writeValue(t.Elem, item); err != nil {
			return err
		}
	}
	return nil
}

func typeMismatch(t *unotype.Type, v any) error {
	return fmt.Errorf("urp: cannot encode %T as %s", v, t.Name)
}
