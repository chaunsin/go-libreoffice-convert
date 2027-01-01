// Copyright (c) 2026-2027 chaunsin
// SPDX-License-Identifier: Apache-2.0

package unotype

import (
	"fmt"
	"strings"
	"testing"
)

// H1: a hostile peer controls type names on the wire, so Lookup must reject
// pathological nesting, padding and registry growth without allocating for
// them.

func TestLookupRejectsDeepNesting(t *testing.T) {
	r := NewRegistry()
	before := len(r.types)

	name := strings.Repeat("[]", 100000) + "long"
	if _, err := r.Lookup(name); err == nil {
		t.Fatal("deeply nested sequence name accepted, want error")
	}

	if len(r.types) != before {
		t.Fatalf("registry grew by %d entries on a rejected name", len(r.types)-before)
	}
}

func TestLookupSequenceDepthLimit(t *testing.T) {
	r := NewRegistry()

	name := strings.Repeat("[]", maxSequenceDepth) + "long"

	tt, err := r.Lookup(name)
	if err != nil {
		t.Fatalf("Lookup at the depth limit: %v", err)
	}

	if tt.Name != name {
		t.Fatalf("name = %q, want %q", tt.Name, name)
	}

	elem := tt
	for range maxSequenceDepth {
		if elem.Class != ClassSequence || elem.Elem == nil {
			t.Fatalf("broken sequence chain at %q", elem.Name)
		}

		elem = elem.Elem
	}

	if elem != TypeLong {
		t.Fatalf("innermost type = %v, want long", elem)
	}

	// A fresh registry: the lookup above cached every intermediate level, and
	// a registered intermediate legitimately short-circuits derivation.
	deep := strings.Repeat("[]", maxSequenceDepth+1) + "long"
	if _, err := NewRegistry().Lookup(deep); err == nil {
		t.Fatal("nesting beyond the depth limit accepted, want error")
	}
}

func TestLookupRejectsOverlongName(t *testing.T) {
	r := NewRegistry()

	name := "[]" + strings.Repeat("x", maxTypeNameLen)
	if _, err := r.Lookup(name); err == nil {
		t.Fatal("overlong type name accepted, want error")
	}
}

func TestLookupRegistryFull(t *testing.T) {
	r := NewRegistry()
	for i := len(r.types); i < maxRegistryEntries; i++ {
		r.Register(&Type{Class: ClassStruct, Name: fmt.Sprintf("filler.%d", i)})
	}

	if _, err := r.Lookup("[]long"); err == nil {
		t.Fatal("sequence derivation on a full registry accepted, want error")
	}

	if _, err := r.Lookup("long"); err != nil {
		t.Fatalf("registered type on a full registry: %v", err)
	}
}

func TestLookupNestedSequenceCachesLevels(t *testing.T) {
	r := NewRegistry()

	outer, err := r.Lookup("[][]long")
	if err != nil {
		t.Fatalf("Lookup: %v", err)
	}

	inner, err := r.Lookup("[]long")
	if err != nil {
		t.Fatalf("Lookup of the derived inner level: %v", err)
	}

	if inner != outer.Elem {
		t.Fatal("inner level was re-derived instead of served from the registry")
	}

	again, err := r.Lookup("[][]long")
	if err != nil || again != outer {
		t.Fatalf("repeated Lookup = (%v, %v), want the cached type", again, err)
	}
}

func TestLookupUnknownName(t *testing.T) {
	r := NewRegistry()

	if _, err := r.Lookup("test.NotRegistered"); err == nil {
		t.Fatal("unregistered name accepted, want error")
	}

	if _, err := r.Lookup("[]test.NotRegistered"); err == nil {
		t.Fatal("sequence of an unregistered name accepted, want error")
	}
}

func TestLookupRejectsSequenceOfVoidAndException(t *testing.T) {
	// unmarshal.cxx:170-191 rejects sequences of void or exception.
	for _, name := range []string{"[]void", "[]com.sun.star.uno.Exception", "[][]com.sun.star.uno.RuntimeException"} {
		t.Run(name, func(t *testing.T) {
			if _, err := NewRegistry().Lookup(name); err == nil {
				t.Fatalf("Lookup(%q) accepted, want error", name)
			}
		})
	}
}

func TestNewRegistryPreloadsCoreTypes(t *testing.T) {
	r := NewRegistry()

	for _, want := range []*Type{TypeVoid, TypeString, TypeAny, TypeXInterface, TypeException, TypeRuntimeException} {
		got, err := r.Lookup(want.Name)
		if err != nil || got != want {
			t.Fatalf("Lookup(%q) = (%v, %v), want the preloaded type", want.Name, got, err)
		}
	}
}

func TestRegisterRecursive(t *testing.T) {
	r := NewRegistry()

	point := &Type{Class: ClassStruct, Name: "test.Point", Fields: []Field{{Name: "X", Type: TypeLong}}}
	seq := SequenceOf(point)
	r.Register(seq)

	for _, name := range []string{seq.Name, point.Name, "long"} {
		if _, err := r.Lookup(name); err != nil {
			t.Fatalf("Lookup(%q) after Register: %v", name, err)
		}
	}

	// The registered sequence is served as-is, not re-derived.
	got, err := r.Lookup(seq.Name)
	if err != nil || got != seq {
		t.Fatalf("Lookup(%q) = (%v, %v), want the registered sequence", seq.Name, got, err)
	}
}

func TestMemberTypesWireOrder(t *testing.T) {
	// Base members first, then own members (marshal.cxx:272-296).
	got := TypeRuntimeException.MemberTypes()
	if len(got) != 2 || got[0] != TypeString || got[1] != TypeXInterface {
		t.Fatalf("RuntimeException members = %v, want [string XInterface]", got)
	}

	derived := &Type{
		Class: ClassException,
		Name:  "test.Derived",
		Base:  TypeException,
		Fields: []Field{
			{Name: "Code", Type: TypeLong},
		},
	}

	got = derived.MemberTypes()

	want := []*Type{TypeString, TypeXInterface, TypeLong}
	if len(got) != len(want) {
		t.Fatalf("members = %v, want %v", got, want)
	}

	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("member %d = %v, want %v", i, got[i], want[i])
		}
	}
}

func TestRegisterMethodAndLookupMethod(t *testing.T) {
	r := NewRegistry()
	m := &Method{Name: "handle", FunctionID: 3, In: []*Type{TypeXInterface}, Return: TypeVoid}

	r.RegisterMethod(TypeXInterface, m)

	got, ok := r.LookupMethod(TypeXInterface.Name, 3)
	if !ok || got != m {
		t.Fatalf("LookupMethod = (%v, %v), want the registered method", got, ok)
	}

	// FunctionIDs are only unique within one interface.
	if _, ok := r.LookupMethod("com.sun.star.uno.XComponentContext", 3); ok {
		t.Fatal("LookupMethod resolved a method on the wrong interface")
	}

	if _, ok := r.LookupMethod(TypeXInterface.Name, 99); ok {
		t.Fatal("LookupMethod resolved an unknown FunctionID")
	}

	// Nil and unnamed inputs are ignored, and a nil registry resolves nothing.
	r.RegisterMethod(nil, m)
	r.RegisterMethod(TypeXInterface, nil)
	r.RegisterMethod(&Type{Class: ClassInterface}, m)

	var nilReg *Registry
	nilReg.RegisterMethod(TypeXInterface, m)

	if _, ok := nilReg.LookupMethod(TypeXInterface.Name, 3); ok {
		t.Fatal("nil registry resolved a method")
	}

	nilReg.Register(TypeLong)

	if _, err := nilReg.Lookup("long"); err == nil {
		t.Fatal("nil registry resolved a type")
	}
}

func TestTypeNilGuards(t *testing.T) {
	var nilType *Type
	if got := nilType.MemberTypes(); got != nil {
		t.Fatalf("(*Type)(nil).MemberTypes() = %v, want nil", got)
	}

	if got := SequenceOf(nil); got != nil {
		t.Fatalf("SequenceOf(nil) = %v, want nil", got)
	}
}
