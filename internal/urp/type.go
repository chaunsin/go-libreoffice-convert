// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package urp

import (
	"fmt"
	"maps"
	"strings"
)

// Type describes a UNO type as needed for wire encoding. Only the fields
// relevant to Class are populated.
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
func SequenceOf(elem *Type) *Type {
	return &Type{Class: ClassSequence, Name: "[]" + elem.Name, Elem: elem}
}

// Bounds for wire-driven type resolution. The peer controls the names passed
// to Lookup, so derivation must stay bounded in depth, input size and registry
// growth; Register is only called with trusted local types and stays uncapped.
const (
	// maxSequenceDepth bounds derivation because conversion-path UNO types nest
	// at most two or three levels (e.g. sequence<sequence<PropertyValue>>);
	// 8 leaves ample headroom while one hostile name derives only a handful of
	// entries.
	maxSequenceDepth = 8
	// maxTypeNameLen rejects hostile padding: canonical UNO names are
	// dot-separated identifiers a few hundred bytes long at most.
	maxTypeNameLen = 4096
	// maxRegistryEntries caps wire-driven growth; the SDK itself registers well
	// under 100 types.
	maxRegistryEntries = 4096
)

// Registry resolves UNO type names to descriptions. Decoding a compound type
// requires its description; unknown names are an error rather than a guess
// (PRD H8: never invent fields the runtime has not confirmed).
type Registry struct {
	types map[string]*Type
}

// NewRegistry returns a registry preloaded with the built-in types and the
// types the URP handshake itself needs.
func NewRegistry() *Registry {
	r := &Registry{types: make(map[string]*Type)}
	maps.Copy(r.types, simpleTypesByName)

	for _, t := range protocolTypes() {
		r.Register(t)
	}
	return r
}

// Register adds t and, recursively, its base, component and member types.
func (r *Registry) Register(t *Type) {
	if t == nil || t.Name == "" {
		return
	}

	if _, ok := r.types[t.Name]; ok {
		return
	}

	r.types[t.Name] = t
	r.Register(t.Base)
	r.Register(t.Elem)

	for _, f := range t.Fields {
		r.Register(f.Type)
	}
}

// Lookup resolves a canonical UNO type name. Sequence names are derived from
// their component type; every other name must have been registered.
func (r *Registry) Lookup(name string) (*Type, error) {
	if len(name) > maxTypeNameLen {
		return nil, fmt.Errorf("urp: type name of %d bytes exceeds limit %d", len(name), maxTypeNameLen)
	}

	if t, ok := r.types[name]; ok {
		return t, nil
	}

	if !strings.HasPrefix(name, "[]") {
		return nil, fmt.Errorf("urp: unknown type %q", name)
	}

	// Strip "[]" prefixes iteratively: recursion would let a hostile name
	// overflow the stack, and deriving each level on the way back up copies
	// the growing name quadratically.
	elemName := name
	depth := 0

	var elem *Type

	for {
		elemName = elemName[2:]
		depth++

		if depth > maxSequenceDepth {
			return nil, fmt.Errorf("urp: sequence nesting in %q exceeds %d levels", name, maxSequenceDepth)
		}

		if t, ok := r.types[elemName]; ok {
			elem = t
			break
		}

		if !strings.HasPrefix(elemName, "[]") {
			return nil, fmt.Errorf("urp: unknown type %q", elemName)
		}
	}

	if len(r.types)+depth > maxRegistryEntries {
		return nil, fmt.Errorf("urp: type registry is full (%d entries)", maxRegistryEntries)
	}

	t := elem
	for range depth {
		// unmarshal.cxx:170-191 rejects sequences of void or exception.
		if t.Class == ClassVoid || t.Class == ClassException {
			return nil, fmt.Errorf("urp: sequence of %s is not allowed", t.Name)
		}

		t = SequenceOf(t)
		r.types[t.Name] = t
	}
	return t, nil
}

// Types used by the URP protocol property negotiation itself, so a bridge can
// handshake before any application type is registered.
var (
	TypeXInterface      = &Type{Class: ClassInterface, Name: "com.sun.star.uno.XInterface"}
	TypeXCurrentContext = &Type{Class: ClassInterface, Name: "com.sun.star.uno.XCurrentContext"}
	TypeXProtocolProps  = &Type{Class: ClassInterface, Name: "com.sun.star.bridge.XProtocolProperties"}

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
	TypeProtocolProperty = &Type{
		Class: ClassStruct,
		Name:  "com.sun.star.bridge.ProtocolProperty",
		Fields: []Field{
			{Name: "Name", Type: TypeString},
			{Name: "Value", Type: TypeAny},
		},
	}
	TypeProtocolPropertySeq   = SequenceOf(TypeProtocolProperty)
	TypeInvalidProtocolChange = &Type{
		Class: ClassException,
		Name:  "com.sun.star.bridge.InvalidProtocolChangeException",
		Base:  TypeException,
		Fields: []Field{
			{Name: "invalidProperty", Type: TypeProtocolProperty},
			{Name: "reason", Type: TypeLong},
		},
	}
)

func protocolTypes() []*Type {
	return []*Type{
		TypeXInterface,
		TypeException,
		TypeRuntimeException,
		TypeProtocolProperty,
		TypeProtocolPropertySeq,
		TypeInvalidProtocolChange,
		TypeXProtocolProps,
		TypeXCurrentContext,
	}
}
