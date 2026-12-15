// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package uno

import (
	"testing"

	"github.com/chaunsin/go-libreoffice-convert/internal/unotype"
	"github.com/chaunsin/go-libreoffice-convert/internal/urp"
)

// The IDs below are derived from the IDL member order plus the typelib rule
// (cppu/source/typelib/typelib.cxx:297-359). XProtocolProperties is the one
// interface whose IDs the official bridge also hard-codes
// (binaryurp/source/specialfunctionids.hxx), so it cross-checks the rule.
func TestFunctionIDs(t *testing.T) {
	cases := []struct {
		m    *unotype.Method
		want uint16
	}{
		{unotype.MethodQueryInterface, 0},
		{unotype.MethodRelease, 2},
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
		{Handle, 3},
		{HandleInteractionRequest, 4},
		{GetRequest, 3},
		{GetContinuations, 4},
		{Select, 3},
		{SetPassword, 4},
		{CanSetUser, 6},
		{SetAuthUser, 7},
		{CanSetAuthPassword, 8},
		{SetAuthPassword, 9},
		{readBytesXInputStream, 3},
		{readSomeBytesXInputStream, 4},
		{skipBytesXInputStream, 5},
		{availableXInputStream, 6},
		{closeInputXInputStream, 7},
		{writeBytesXOutputStream, 3},
		{flushXOutputStream, 4},
		{closeOutputXOutputStream, 5},
		{seekXSeekable, 3},
		{getPositionXSeekable, 4},
		{getLengthXSeekable, 5},
		{getText, 17},
		{getString, 6},
		{getTextTables, 3},
		{hasElements, 4},
		{getCellByName, 11},
		{getCellNames, 12},
		{createSearchDescriptor, 3},
		{setSearchString, 11},
		{findFirst, 5},
		{getSheets, 3},
		{createCursor, 7},
		{gotoStartOfUsedArea, 3},
		{gotoEndOfUsedArea, 4},
		{getRangeAddress, 3},
		{getDataArray, 3},
		{getDrawPages, 3},
		{getCount, 5},
		{getByIndex, 6},
		{getName, 3},
	}
	for _, c := range cases {
		if c.m.FunctionID != c.want {
			t.Errorf("%s: function ID = %d, want %d", c.m.Name, c.m.FunctionID, c.want)
		}
	}
}

// TestInteractionRequestTypesRegistered guards the first-crop degrade path:
// a getRequest() any carrying one of these types must decode, otherwise the
// unregistered type fails readMessage and tears down the bridge (SPEC §3.2).
func TestInteractionRequestTypesRegistered(t *testing.T) {
	reg := NewRegistry()

	wantMembers := map[string]int{
		AuthenticationRequest.Name:              13, // Message, Context, Classification + 10 auth fields
		URLAuthenticationRequest.Name:           14, // + URL
		CertificateValidationRequest.Name:       6,  // Message, Context, Classification + 3
		NameClashResolveRequest.Name:            6,  // Message, Context, Classification + 3
		InteractiveNetworkException.Name:        3,  // Message, Context, Classification
		InteractiveNetworkGeneralException.Name: 3,  // inherits base only
		ErrorCodeRequest.Name:                   3,  // Message, Context, ErrCode
		ErrorCodeRequest2.Name:                  6,  // + Arg1, Arg2, DialogMask
		DocumentMacroConfirmationRequest.Name:   7,  // + URL, Storage, Version, Signature seq
		InteractiveIOException.Name:             4,  // + Code
		InteractiveAugmentedIOException.Name:    5,  // + Arguments
		BrokenPackageRequest.Name:               3,  // Message, Context, aName
		ExoticFileLoadException.Name:            4,  // Message, Context, URL, FilterUIName
		MasterPasswordRequest.Name:              4,  // Message, Context, Classification, Mode
	}
	for _, typ := range requestExceptionTypes {
		got, err := reg.Lookup(typ.Name)
		if err != nil || got != typ {
			t.Errorf("Lookup(%s) = %v, %v", typ.Name, got, err)
			continue
		}

		if n := len(typ.MemberTypes()); n != wantMembers[typ.Name] {
			t.Errorf("%s: %d members, want %d", typ.Name, n, wantMembers[typ.Name])
		}
	}

	for _, tc := range []struct {
		typ    *unotype.Type
		base   *unotype.Type
		fields []string
	}{
		{BrokenPackageRequest, Exception, []string{"aName"}},
		{ExoticFileLoadException, Exception, []string{"URL", "FilterUIName"}},
		{MasterPasswordRequest, PasswordRequest, nil},
	} {
		if tc.typ.Base != tc.base || len(tc.typ.Fields) != len(tc.fields) {
			t.Errorf("%s: base=%v own fields=%d, want base %s and %d fields",
				tc.typ.Name, tc.typ.Base, len(tc.typ.Fields), tc.base.Name, len(tc.fields))
			continue
		}

		for i, name := range tc.fields {
			if tc.typ.Fields[i].Name != name || tc.typ.Fields[i].Type != unotype.TypeString {
				t.Errorf("%s: field %d = %+v, want string %q", tc.typ.Name, i, tc.typ.Fields[i], name)
			}
		}
	}

	for _, typ := range []*unotype.Type{XStorage, XCertificate, XGraphic, DocumentSignatureInformation, IOErrorCode} {
		if _, err := reg.Lookup(typ.Name); err != nil {
			t.Errorf("dependency %s not registered: %v", typ.Name, err)
		}
	}

	// LO 26.8.3.1 may send a network error after an HTTP authentication abort.
	base := ClassifiedInteractionRequest

	for _, name := range []string{"com.sun.star.ucb.InteractiveNetworkException", "com.sun.star.ucb.InteractiveNetworkGeneralException"} {
		typ, err := reg.Lookup(name)
		if err != nil {
			t.Fatal(err)
		}

		if typ.Class != unotype.ClassException || typ.Base != base || len(typ.Fields) != 0 {
			t.Fatalf("%s: want exception inheriting only %s members, got %+v", name, base.Name, typ)
		}

		base = typ
	}
}

func TestInteractionHandlerTypesRegistered(t *testing.T) {
	reg := NewRegistry()

	for _, iface := range []*unotype.Type{XInteractionHandler, XInteractionHandler2} {
		got, err := reg.Lookup(iface.Name)
		if err != nil || got != iface {
			t.Errorf("Lookup(%s) = %v, %v", iface.Name, got, err)
		}
	}

	m, ok := reg.LookupMethod(XInteractionHandler2.Name, 4)
	if !ok || m != HandleInteractionRequest {
		t.Fatalf("LookupMethod(XInteractionHandler2, 4) = %v, %v, want HandleInteractionRequest", m, ok)
	}

	m3, ok := reg.LookupMethod(XInteractionHandler2.Name, 3)
	if !ok || m3 != Handle {
		t.Fatalf("LookupMethod(XInteractionHandler2, 3) = %v, %v, want Handle", m3, ok)
	}
}

func TestRegisteredMethods(t *testing.T) {
	reg := NewRegistry()

	cases := []struct {
		iface *unotype.Type
		fid   uint16
		want  *unotype.Method
	}{
		{XInteractionHandler, 3, Handle},
		{XInteractionHandler2, 3, Handle},
		{XInteractionHandler2, 4, HandleInteractionRequest},
		{XInteractionRequest, 3, GetRequest},
		{XInteractionRequest, 4, GetContinuations},
		{XInteractionContinuation, 3, Select},
		{XInteractionApprove, 3, Select},
		{XInteractionDisapprove, 3, Select},
		{XInteractionAbort, 3, Select},
		{XInteractionRetry, 3, Select},
		{XInteractionPassword, 3, Select},
		{XInteractionPassword, 4, SetPassword},
		{XInputStream, 3, readBytesXInputStream},
		{XInputStream, 4, readSomeBytesXInputStream},
		{XInputStream, 5, skipBytesXInputStream},
		{XInputStream, 6, availableXInputStream},
		{XInputStream, 7, closeInputXInputStream},
		{XOutputStream, 3, writeBytesXOutputStream},
		{XOutputStream, 4, flushXOutputStream},
		{XOutputStream, 5, closeOutputXOutputStream},
		{XSeekable, 3, seekXSeekable},
		{XSeekable, 4, getPositionXSeekable},
		{XSeekable, 5, getLengthXSeekable},
	}
	for _, tc := range cases {
		m, ok := reg.LookupMethod(tc.iface.Name, tc.fid)
		if !ok || m != tc.want {
			t.Errorf("LookupMethod(%s, %d) = %v, %v, want %v", tc.iface.Name, tc.fid, m, ok, tc.want)
		}
	}
}

func TestRegistryResolvesEveryMethodType(t *testing.T) {
	reg := NewRegistry()
	methods := []*unotype.Method{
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
		Handle,
		HandleInteractionRequest,
		GetRequest,
		GetContinuations,
		Select,
		SetPassword,
		CanSetUser,
		SetAuthUser,
		CanSetAuthPassword,
		SetAuthPassword,
		readBytesXInputStream,
		readSomeBytesXInputStream,
		skipBytesXInputStream,
		availableXInputStream,
		closeInputXInputStream,
		writeBytesXOutputStream,
		flushXOutputStream,
		closeOutputXOutputStream,
		seekXSeekable,
		getPositionXSeekable,
		getLengthXSeekable,
		getText,
		getString,
		getTextTables,
		hasElements,
		getCellByName,
		getCellNames,
		createSearchDescriptor,
		setSearchString,
		findFirst,
		getSheets,
		createCursor,
		gotoStartOfUsedArea,
		gotoEndOfUsedArea,
		getRangeAddress,
		getDataArray,
		getDrawPages,
		getCount,
		getByIndex,
		getName,
	}

	var check func(*unotype.Type)

	check = func(ty *unotype.Type) {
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

	for _, ty := range []*unotype.Type{
		XInterface, XComponentContext, XMultiComponentFactory, XComponentLoader, XComponent, XEventListener,
		XInputStream, XOutputStream, XSeekable, xStream,
		xTextDocument, xText, xTextRange, xTextContent, xTextTablesSupplier, xTextTable, xCell, xSearchable, xSearchDescriptor,
		xSpreadsheetDocument, xSpreadsheets, xSpreadsheet, xSheetCellCursor, xUsedAreaCursor, xRangeAddressable, xRangeData,
		xDrawPagesSupplier, xDrawPages, xDrawPage, xShape, xShapes, xIndexAccess, xNamed, rangeAddress,
	} {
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

	p := PropertyValueOf("FilterName", unotype.Any{Type: unotype.TypeString, Value: "writer_pdf_Export"})
	if p.Type != PropertyValue {
		t.Fatalf("type = %v", p.Type)
	}

	if len(p.Values) != len(want) {
		t.Fatalf("values = %d, want %d", len(p.Values), len(want))
	}

	if p.Values[0] != "FilterName" || p.Values[1] != int32(0) || p.Values[3] != int32(0) {
		t.Fatalf("values = %v", p.Values)
	}

	a, ok := p.Values[2].(unotype.Any)
	if !ok || a.Value != "writer_pdf_Export" {
		t.Fatalf("value any = %v", p.Values[2])
	}
}

func TestExceptionInheritance(t *testing.T) {
	// Wire order is base members first: Message, Context, then own members.
	if got := len(IllegalArgumentException.MemberTypes()); got != 3 {
		t.Fatalf("IllegalArgumentException has %d members, want 3", got)
	}

	if IllegalArgumentException.MemberTypes()[2].Class != unotype.ClassShort {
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

	// IOErrorCode must cover the full IDL range (ABORT=0 .. WRONG_VERSION=35).
	// A truncated table makes decode.go reject legal I/O interaction Codes and
	// drop the bridge; here we lock down the boundary and the tail constants.
	if got := len(IOErrorCode.Values); got != 36 {
		t.Fatalf("IOErrorCode has %d values, want 36", got)
	}

	for i, want := range IOErrorCode.Values {
		if want != int32(i) {
			t.Fatalf("IOErrorCode.Values[%d] = %d, want %d", i, want, i)
		}
	}

	if IOErrorCode.Values[32] != 32 || IOErrorCode.Values[33] != 33 ||
		IOErrorCode.Values[34] != 34 || IOErrorCode.Values[35] != 35 {
		t.Fatalf("IOErrorCode tail = %v, want WRITE_PROTECTED=33, WRONG_FORMAT=34, WRONG_VERSION=35", IOErrorCode.Values[32:])
	}
}
