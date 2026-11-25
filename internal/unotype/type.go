// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package unotype

// Type describes a UNO type. Only the fields relevant to Class are populated.
type Type struct {
	Class TypeClass
	Name  string // canonical UNO name, e.g. "[]com.sun.star.beans.PropertyValue"

	Elem   *Type   // ClassSequence: component type
	Base   *Type   // ClassStruct / ClassException: base type, nil if none
	Fields []Field // ClassStruct / ClassException: own members in declaration order
	Values []int32 // ClassEnum: legal values; empty disables value validation
}

// Field is one struct or exception member.
type Field struct {
	Name string
	Type *Type
}

// MemberTypes returns the member types in wire order: base members first, then
// own members (marshal.cxx:272-296, unmarshal.cxx:463-484).
func (t *Type) MemberTypes() []*Type {
	if t == nil {
		return nil
	}

	var out []*Type
	if t.Base != nil {
		out = append(out, t.Base.MemberTypes()...)
	}

	for _, f := range t.Fields {
		out = append(out, f.Type)
	}
	return out
}

// Method describes one interface method for request/reply encoding.
//
// FunctionID follows cppu/source/typelib/typelib.cxx:297-359: members are
// numbered in ppAllMembers order (base interface first, then own members in IDL
// declaration order), with read/write attributes consuming an extra slot.
// XInterface contributes queryInterface=0, acquire=1 (reserved), release=2.
type Method struct {
	Name       string
	FunctionID uint16
	In         []*Type
	Out        []*Type
	Return     *Type
	OneWay     bool
	Exceptions []*Type
}

// Any is a UNO any: a type tag plus a value of that type.
type Any struct {
	Type  *Type
	Value any
}

// Struct is a UNO struct or exception value. Values are in wire order, matching
// Type.MemberTypes().
type Struct struct {
	Type   *Type
	Values []any
}

// Interface is a remote object reference: an object ID plus the interface type
// it was queried for. An empty OID denotes a null reference.
type Interface struct {
	OID  string
	Type *Type
}

// SequenceOf builds a sequence type. Names follow the UNO convention "[]elem".
// Returns nil when elem is nil.
func SequenceOf(elem *Type) *Type {
	if elem == nil {
		return nil
	}
	return &Type{Class: ClassSequence, Name: "[]" + elem.Name, Elem: elem}
}

// UNO core types (udkapi/com/sun/star/uno/XInterface.idl, Exception.idl,
// RuntimeException.idl). NewRegistry preloads them so a bridge can handshake
// before any application type is registered.
var (
	TypeXInterface = &Type{Class: ClassInterface, Name: "com.sun.star.uno.XInterface"}

	TypeException = &Type{
		Class: ClassException,
		Name:  "com.sun.star.uno.Exception",
		Fields: []Field{
			{Name: "Message", Type: TypeString},
			{Name: "Context", Type: TypeXInterface},
		},
	}
	TypeRuntimeException = &Type{
		Class: ClassException,
		Name:  "com.sun.star.uno.RuntimeException",
		Base:  TypeException,
	}
)

// XInterface member slots: FunctionIDs fixed by the typelib member ordering
// rule (see Method), queryInterface=0 and release=2 (acquire=1 is reserved).
// URP special-cases these IDs on the wire
// (binaryurp/source/specialfunctionids.hxx:29-37); the protocol's own special
// IDs (reserved/requestChange/commitChange) stay in internal/urp.
const (
	FuncQueryInterface uint16 = 0
	FuncRelease        uint16 = 2
)

// XInterface method tables (XInterface.idl). Function IDs follow the typelib
// member ordering rule (see Method).
var (
	MethodQueryInterface = &Method{
		Name:       "queryInterface",
		FunctionID: FuncQueryInterface,
		In:         []*Type{TypeType},
		Return:     TypeAny,
	}
	MethodRelease = &Method{
		Name:       "release",
		FunctionID: FuncRelease,
		Return:     TypeVoid,
		OneWay:     true,
	}
)
