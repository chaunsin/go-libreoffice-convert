// Copyright (c) 2024-2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package uno

import (
	"testing"

	"github.com/chaunsin/go-libreoffice-convert/internal/urp"
)

// The IDs below are derived from the IDL member order plus the typelib rule
// (cppu/source/typelib/typelib.cxx:297-359). XProtocolProperties is the one
// interface whose IDs the official bridge also hard-codes
// (binaryurp/source/specialfunctionids.hxx), so it cross-checks the rule.
func TestFunctionIDs(t *testing.T) {
	cases := []struct {
		m    *urp.Method
		want uint16
	}{
		{urp.MethodQueryInterface, 0},
		{urp.MethodRelease, 2},
		{urp.MethodGetProperties, 3},
		{urp.MethodRequestChange, 4},
		{urp.MethodCommitChange, 5},
		{GetValueByName, 3},
		{GetServiceManager, 4},
		{CreateInstanceWithContext, 3},
		{CreateInstanceWithArgumentsAndContext, 4},
		{GetAvailableServiceNames, 5},
		{LoadComponentFromURL, 3},
		{StoreToURL, 8},
		{Close, 5},
		{Dispose, 3},
		{GetByName, 5},
		{GetElementNames, 6},
		{HasByName, 7},
		{GetSupportedServiceNames, 5},
		{CreateInstanceWithArguments, 4},
		{GetComponents, 6},
		{CreateEnumeration, 5},
		{HasMoreElements, 3},
		{NextElement, 4},
	}
	for _, c := range cases {
		if c.m.FunctionID != c.want {
			t.Errorf("%s: function ID = %d, want %d", c.m.Name, c.m.FunctionID, c.want)
		}
	}
}

func TestRegistryResolvesEveryMethodType(t *testing.T) {
	reg := NewRegistry()
	methods := []*urp.Method{
		GetValueByName,
		GetServiceManager,
		CreateInstanceWithContext,
		CreateInstanceWithArgumentsAndContext,
		GetAvailableServiceNames,
		LoadComponentFromURL,
		StoreToURL,
		Close,
		Dispose,
		GetByName,
		GetElementNames,
		HasByName,
		GetSupportedServiceNames,
		CreateInstanceWithArguments,
		GetComponents,
		CreateEnumeration,
		HasMoreElements,
		NextElement,
	}

	var check func(*urp.Type)

	check = func(ty *urp.Type) {
		if ty == nil {
			return
		}

		got, err := reg.Lookup(ty.Name)
		if err != nil {
			t.Errorf("lookup %s: %v", ty.Name, err)
			return
		}

		if got.Class != ty.Class {
			t.Errorf("%s: class = %s, want %s", ty.Name, got.Class, ty.Class)
		}

		check(ty.Base)
		check(ty.Elem)

		for _, f := range ty.Fields {
			check(f.Type)
		}
	}
	for _, m := range methods {
		for _, ty := range m.In {
			check(ty)
		}

		for _, ty := range m.Out {
			check(ty)
		}

		for _, ty := range m.Exceptions {
			check(ty)
		}

		check(m.Return)
	}

	for _, ty := range []*urp.Type{XInterface, XComponentContext, XMultiComponentFactory, XComponentLoader, XComponent, XEventListener} {
		check(ty)
	}
}

func TestPropertyValueWireOrder(t *testing.T) {
	want := []string{"string", "long", "any", "com.sun.star.beans.PropertyState"}

	members := PropertyValue.MemberTypes()
	if len(members) != len(want) {
		t.Fatalf("PropertyValue has %d members, want %d", len(members), len(want))
	}

	for i, m := range members {
		if m.Name != want[i] {
			t.Errorf("member %d = %s, want %s", i, m.Name, want[i])
		}
	}

	p := PropertyValueOf("FilterName", urp.Any{Type: urp.TypeString, Value: "writer_pdf_Export"})
	if p.Type != PropertyValue {
		t.Fatalf("type = %v", p.Type)
	}

	if len(p.Values) != len(want) {
		t.Fatalf("values = %d, want %d", len(p.Values), len(want))
	}

	if p.Values[0] != "FilterName" || p.Values[1] != int32(0) || p.Values[3] != int32(0) {
		t.Fatalf("values = %v", p.Values)
	}

	a, ok := p.Values[2].(urp.Any)
	if !ok || a.Value != "writer_pdf_Export" {
		t.Fatalf("value any = %v", p.Values[2])
	}
}

func TestExceptionInheritance(t *testing.T) {
	// Wire order is base members first: Message, Context, then own members.
	if got := len(IllegalArgumentException.MemberTypes()); got != 3 {
		t.Fatalf("IllegalArgumentException has %d members, want 3", got)
	}

	if IllegalArgumentException.MemberTypes()[2].Class != urp.ClassShort {
		t.Fatal("ArgumentPosition is not a short")
	}

	if got := len(IOException.MemberTypes()); got != 2 {
		t.Fatalf("IOException has %d members, want 2", got)
	}

	if got := len(DisposedException.MemberTypes()); got != 2 {
		t.Fatalf("DisposedException has %d members, want 2", got)
	}

	// Password request chain: wire order is base members first.
	if got := len(ClassifiedInteractionRequest.MemberTypes()); got != 3 {
		t.Fatalf("ClassifiedInteractionRequest has %d members, want 3", got)
	}

	if got := len(DocumentPasswordRequest2.MemberTypes()); got != 6 {
		t.Fatalf("DocumentPasswordRequest2 has %d members, want 6", got)
	}

	if got := len(DocumentMSPasswordRequest2.MemberTypes()); got != 6 {
		t.Fatalf("DocumentMSPasswordRequest2 has %d members, want 6", got)
	}

	if InteractionClassification.Values[0] != 0 || PasswordRequestMode.Values[2] != 2 {
		t.Fatal("password request enum values disagree with the IDL")
	}
}
