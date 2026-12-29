// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package uno

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/chaunsin/go-libreoffice-convert/internal/unotype"
)

func TestDecodePropertyValues(t *testing.T) {
	value := propertySequenceValue(
		PropertyValueOf("Name", unotype.Any{Type: unotype.TypeString, Value: writerPDFExport}),
		PropertyValueOf("Flags", unotype.Any{Type: unotype.TypeLong, Value: FilterExport}),
	)

	properties, err := decodePropertyValues(value)
	if err != nil {
		t.Fatalf("decodePropertyValues: %v", err)
	}

	if properties["Name"] != writerPDFExport || properties["Flags"] != FilterExport {
		t.Fatalf("properties = %#v", properties)
	}
}

func TestDecodePropertyValuesRejectsMalformedData(t *testing.T) {
	duplicate := propertySequenceValue(
		PropertyValueOf("Name", unotype.Any{Type: unotype.TypeString, Value: "first"}),
		PropertyValueOf("Name", unotype.Any{Type: unotype.TypeString, Value: "second"}),
	)
	missingAny := propertySequenceValue(&unotype.Struct{
		Type:   PropertyValue,
		Values: []any{"Name", int32(0), writerPDFExport, int32(0)},
	})
	nilProperty := propertySequenceValue(nil)
	nilType := propertySequenceValue(&unotype.Struct{
		Values: []any{"Name", int32(0), unotype.Any{Type: unotype.TypeString, Value: "value"}, int32(0)},
	})
	wrongFieldCount := propertySequenceValue(&unotype.Struct{
		Type:   PropertyValue,
		Values: []any{"Name"},
	})

	tests := []struct {
		name  string
		value any
	}{
		{name: "outer value is not any", value: []any{}},
		{name: "any does not contain sequence", value: unotype.Any{Type: unotype.TypeString, Value: "value"}},
		{name: "sequence does not contain structs", value: unotype.Any{Type: unotype.SequenceOf(unotype.TypeString), Value: []any{"value"}}},
		{name: "duplicate property", value: duplicate},
		{name: "property value is not any", value: missingAny},
		{name: "nil PropertyValue struct", value: nilProperty},
		{name: "nil PropertyValue type", value: nilType},
		{name: "wrong PropertyValue field count", value: wrongFieldCount},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := decodePropertyValues(tt.value); err == nil {
				t.Fatal("decodePropertyValues accepted malformed data")
			}
		})
	}
}

func TestFilterFromPropertiesRequiresCompleteTypes(t *testing.T) {
	valid := map[string]any{
		"Name": writerPDFExport, "UIName": "PDF", "DocumentService": textDocumentService,
		"Type": pdfType, "Flags": FilterExport,
	}

	tests := []struct {
		name    string
		mutate  func(map[string]any)
		wantErr bool
	}{
		{name: "valid", mutate: func(map[string]any) {}},
		{name: "missing name", mutate: func(p map[string]any) { delete(p, "Name") }, wantErr: true},
		{name: "wrong flags type", mutate: func(p map[string]any) { p["Flags"] = int64(FilterExport) }, wantErr: true},
		{name: "empty document service", mutate: func(p map[string]any) { p["DocumentService"] = "" }, wantErr: true},
		{name: "empty type", mutate: func(p map[string]any) { p["Type"] = "" }, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			properties := make(map[string]any, len(valid))
			maps.Copy(properties, valid)

			tt.mutate(properties)

			_, err := filterFromProperties(properties)
			if (err != nil) != tt.wantErr {
				t.Fatalf("filterFromProperties error = %v, wantErr=%v", err, tt.wantErr)
			}
		})
	}
}

func TestDiscoverCapabilitiesRejectsEmptyFilterFactory(t *testing.T) {
	transport := newFakeTransport()
	s := testSession(t, transport)

	defer func() { _ = s.Close() }()

	transport.handle = func(call fakeCall) (any, []any, error) {
		if call.method == GetElementNames {
			return []any{}, nil, nil
		}
		return bootstrapHandle(call)
	}

	_, err := s.DiscoverCapabilities(context.Background())
	if err == nil || !strings.Contains(err.Error(), "no filters") {
		t.Fatalf("DiscoverCapabilities error = %v, want empty capability error", err)
	}
}

func TestM2DiscoverCapabilities(t *testing.T) {
	s := dialForTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)

	defer cancel()

	capabilities, err := s.DiscoverCapabilities(ctx)
	if err != nil {
		t.Fatalf("DiscoverCapabilities: %v", err)
	}

	filters := capabilities.Filters()
	if len(filters) < 2 {
		t.Fatalf("DiscoverCapabilities returned %d filters", len(filters))
	}

	if !slices.IsSortedFunc(filters, func(a, b Filter) int { return strings.Compare(a.Name, b.Name) }) {
		t.Fatal("filters are not sorted by internal name")
	}

	filter, err := capabilities.ResolveFilter([]string{textDocumentService}, " .PDF ", "", true)
	if err != nil {
		t.Fatalf("ResolveFilter(.PDF): %v", err)
	}

	if filter.Name != writerPDFExport {
		t.Fatalf("ResolveFilter(.PDF) = %q, want %q", filter.Name, writerPDFExport)
	}

	if filter.Flags&FilterExport == 0 || !slices.Contains(filter.Extensions, "pdf") {
		t.Fatalf("resolved filter lacks measured EXPORT or extension data: %+v", filter)
	}

	runtime := capabilities.Runtime()
	if runtime.ProductName == "" || runtime.Version == "" {
		t.Fatalf("runtime information is incomplete: %+v", runtime)
	}

	if runtime.BuildID != "" {
		t.Fatalf("BuildID = %q without a confirmed remote UNO source", runtime.BuildID)
	}

	t.Logf("runtime=%s %s; %d filters; .PDF resolved to %s", runtime.ProductName, runtime.Version, len(filters), filter.Name)
}

// TestDiscoverCapabilitiesRefsBounded verifies M1 across repeated capability
// refreshes: factory, detection, provider and configuration-node references
// are all released per discovery, so a long-lived session keeps only its
// session-lifetime context references.
func TestDiscoverCapabilitiesRefsBounded(t *testing.T) {
	f := newFakeTransport()
	f.handle = discoverHandle

	s := testSession(t, f)
	defer func() { _ = s.Close() }()

	base := trackedCount(s)

	const cycles = 5

	for range cycles {
		caps, err := s.DiscoverCapabilities(context.Background())
		if err != nil {
			t.Fatalf("DiscoverCapabilities: %v", err)
		}

		if caps.Runtime().ProductName != "LibreOffice" || len(caps.Filters()) != 1 {
			t.Fatalf("unexpected snapshot: %+v", caps)
		}

		if got := trackedCount(s); got != base {
			t.Fatalf("refs = %d after discovery, want %d (leak)", got, base)
		}
	}

	// Each cycle releases 11 references: three Service chains (service
	// manager + intermediate XInterface + requested interface each), the
	// configuration node's XInterface and its XNameAccess view.
	if want := cycles * 11; len(f.released) != want {
		t.Fatalf("released %d references after %d cycles, want %d", len(f.released), cycles, want)
	}

	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	if want := cycles*11 + base; len(f.released) != want {
		t.Fatalf("released %d references after Close, want %d", len(f.released), want)
	}
}

// TestDiscoverCapabilitiesErrorPathReleases verifies that a discovery failing
// after the services were created still releases every reference it obtained.
func TestDiscoverCapabilitiesErrorPathReleases(t *testing.T) {
	f := newFakeTransport()
	f.handle = func(c fakeCall) (any, []any, error) {
		// The version property fails after factory, detection, provider and
		// node references were all acquired.
		if c.method == GetByName && c.oid == "node-1" && c.args[0] == "ooSetupVersionAboutBox" {
			return nil, nil, errors.New("config read failed")
		}

		return discoverHandle(c)
	}

	s := testSession(t, f)
	defer func() { _ = s.Close() }()

	base := trackedCount(s)

	if _, err := s.DiscoverCapabilities(context.Background()); err == nil {
		t.Fatal("DiscoverCapabilities accepted a failing config read")
	}

	if got := trackedCount(s); got != base {
		t.Fatalf("refs = %d after failed discovery, want %d (leak)", got, base)
	}
}

// TestConfigNodeErrorPathsRelease verifies the provider and the intermediate
// node XInterface are released when opening or querying the node fails.
func TestConfigNodeErrorPathsRelease(t *testing.T) {
	tests := []struct {
		name   string
		handle func(fakeCall) (any, []any, error)
	}{
		{
			name: "createInstanceWithArguments fails",
			handle: func(c fakeCall) (any, []any, error) {
				if c.method == CreateInstanceWithArguments {
					return nil, nil, errors.New("no such node")
				}

				return discoverHandle(c)
			},
		},
		{
			name: "node does not support XNameAccess",
			handle: func(c fakeCall) (any, []any, error) {
				if c.method == unotype.MethodQueryInterface && c.oid == "node-1" {
					return unotype.Any{Type: unotype.TypeVoid}, nil, nil
				}

				return discoverHandle(c)
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFakeTransport()
			f.handle = tt.handle

			s := testSession(t, f)
			defer func() { _ = s.Close() }()

			base := trackedCount(s)

			if _, err := s.ConfigNode(context.Background(), productNode); err == nil {
				t.Fatal("ConfigNode accepted a failing node")
			}

			if got := trackedCount(s); got != base {
				t.Fatalf("refs = %d after failed ConfigNode, want %d (leak)", got, base)
			}
		})
	}
}

// TestConfigNodeReleasesIntermediateInterface verifies the success path: the
// returned XNameAccess stays tracked for the caller, while the provider and
// the node's single-use XInterface are already released.
func TestConfigNodeReleasesIntermediateInterface(t *testing.T) {
	f := newFakeTransport()
	f.handle = discoverHandle

	s := testSession(t, f)
	defer func() { _ = s.Close() }()

	base := trackedCount(s)

	access, err := s.ConfigNode(context.Background(), productNode)
	if err != nil {
		t.Fatalf("ConfigNode: %v", err)
	}

	if got := trackedCount(s); got != base+1 {
		t.Fatalf("refs = %d after ConfigNode, want %d (only the access view)", got, base+1)
	}

	if relErr := access.Release(); relErr != nil {
		t.Fatalf("access Release: %v", relErr)
	}

	if got := trackedCount(s); got != base {
		t.Fatalf("refs = %d after access Release, want %d", got, base)
	}
}

func TestDiscoverCapabilitiesNilSession(t *testing.T) {
	var s *Session
	if _, err := s.DiscoverCapabilities(context.Background()); err == nil {
		t.Fatal("(*Session)(nil).DiscoverCapabilities succeeded, want error")
	}
}

func TestDiscoverCapabilitiesReadsTypePreferred(t *testing.T) {
	typeProps := func(preferred *any, includeExtensions bool) []any {
		props := []*unotype.Struct{}

		if preferred != nil {
			pv := *preferred

			typ := unotype.TypeBoolean
			if _, isStr := pv.(string); isStr {
				typ = unotype.TypeString
			}

			props = append(props, PropertyValueOf("Preferred", unotype.Any{Type: typ, Value: pv}))
		}

		if includeExtensions {
			props = append(props, PropertyValueOf("Extensions", unotype.Any{
				Type: unotype.SequenceOf(unotype.TypeString), Value: []any{".DOCX", "docx", "  "},
			}))
		}
		return []any{propertySequenceValue(props...)}
	}

	filterProps := func(name, typeName string) any {
		return propertySequenceValue(
			PropertyValueOf("Name", unotype.Any{Type: unotype.TypeString, Value: name}),
			PropertyValueOf("UIName", unotype.Any{Type: unotype.TypeString, Value: name}),
			PropertyValueOf("DocumentService", unotype.Any{Type: unotype.TypeString, Value: textDocumentService}),
			PropertyValueOf("Type", unotype.Any{Type: unotype.TypeString, Value: typeName}),
			PropertyValueOf("Flags", unotype.Any{Type: unotype.TypeLong, Value: FilterExport}),
		)
	}

	newCaps := func(t *testing.T, preferredA, preferredB *any, includeExtensions bool) (*Capabilities, error) {
		t.Helper()

		f := newFakeTransport()
		f.handle = func(call fakeCall) (any, []any, error) {
			switch call.method {
			case GetElementNames:
				if call.oid == "factory-1" {
					return []any{"f-a", "f-b"}, nil, nil
				}

				if call.oid == "detection-1" {
					return []any{"type-a", "type-b"}, nil, nil
				}
			case GetByName:
				if call.oid == "factory-1" {
					name, _ := call.args[0].(string)

					typeName := "type-a"
					if name == "f-b" {
						typeName = "type-b"
					}
					return filterProps(name, typeName), nil, nil
				}

				if call.oid == "detection-1" {
					pref := preferredA
					if call.args[0] == "type-b" {
						pref = preferredB
					}
					return typeProps(pref, includeExtensions)[0], nil, nil
				}
			}
			return discoverHandle(call)
		}

		s := testSession(t, f)
		t.Cleanup(func() { _ = s.Close() })
		return s.DiscoverCapabilities(context.Background())
	}

	boolAny := func(b bool) any { return b }
	strAny := func(s string) any { return s }

	t.Run("Preferred bool drives TypePreferred", func(t *testing.T) {
		caps, err := newCaps(t, new(boolAny(false)), new(boolAny(true)), true)
		if err != nil {
			t.Fatalf("DiscoverCapabilities: %v", err)
		}

		filters := caps.Filters()
		if len(filters) != 2 || filters[0].TypePreferred || !filters[1].TypePreferred {
			t.Fatalf("TypePreferred flags = %+v", filters)
		}

		if !slices.Equal(filters[0].Extensions, []string{"docx"}) {
			t.Fatalf("Extensions = %v, want [docx] normalized and deduplicated", filters[0].Extensions)
		}

		got, err := caps.ResolveFilter([]string{textDocumentService}, "docx", "", true)
		if err != nil || got.Name != "f-b" {
			t.Fatalf("ResolveFilter(docx) = %+v, err=%v, want f-b", got, err)
		}
	})

	t.Run("missing Preferred and missing Extensions are optional", func(t *testing.T) {
		caps, err := newCaps(t, nil, new(boolAny(true)), false)
		if err != nil {
			t.Fatalf("DiscoverCapabilities: %v", err)
		}

		filters := caps.Filters()
		if filters[0].TypePreferred || !filters[1].TypePreferred || len(filters[0].Extensions) != 0 {
			t.Fatalf("unexpected filters = %+v", filters)
		}
	})

	t.Run("wrong Preferred type fails discovery", func(t *testing.T) {
		_, err := newCaps(t, new(strAny("yes")), nil, true)
		if err == nil || !strings.Contains(err.Error(), "Preferred is string") {
			t.Fatalf("DiscoverCapabilities error = %v, want Preferred type error", err)
		}
	})
}

// discoverHandle scripts the full DiscoverCapabilities chain: the bootstrap,
// the FilterFactory/TypeDetection/ConfigurationProvider services and the
// product configuration node. Every service instance gets a distinct OID so
// release accounting can be asserted per reference.
func discoverHandle(c fakeCall) (any, []any, error) {
	switch c.method {
	case CreateInstanceWithContext:
		switch c.args[0] {
		case filterFactoryService:
			return unotype.Interface{OID: "factory-1", Type: XInterface}, nil, nil
		case typeDetectionService:
			return unotype.Interface{OID: "detection-1", Type: XInterface}, nil, nil
		case configProviderService:
			return unotype.Interface{OID: "provider-1", Type: XInterface}, nil, nil
		}
	case CreateInstanceWithArguments:
		return unotype.Interface{OID: "node-1", Type: XInterface}, nil, nil
	case GetElementNames:
		switch c.oid {
		case "factory-1":
			return []any{writerPDFExport}, nil, nil
		case "detection-1":
			return []any{pdfType}, nil, nil
		}
	case GetByName:
		switch c.oid {
		case "factory-1":
			return propertySequenceValue(
				PropertyValueOf("Name", unotype.Any{Type: unotype.TypeString, Value: writerPDFExport}),
				PropertyValueOf("UIName", unotype.Any{Type: unotype.TypeString, Value: "PDF"}),
				PropertyValueOf("DocumentService", unotype.Any{Type: unotype.TypeString, Value: textDocumentService}),
				PropertyValueOf("Type", unotype.Any{Type: unotype.TypeString, Value: pdfType}),
				PropertyValueOf("Flags", unotype.Any{Type: unotype.TypeLong, Value: FilterExport}),
			), nil, nil
		case "detection-1":
			return propertySequenceValue(
				PropertyValueOf("Extensions", unotype.Any{Type: unotype.SequenceOf(unotype.TypeString), Value: []any{"pdf"}}),
			), nil, nil
		case "node-1":
			switch c.args[0] {
			case "ooName":
				return unotype.Any{Type: unotype.TypeString, Value: "LibreOffice"}, nil, nil
			case "ooSetupVersionAboutBox":
				return unotype.Any{Type: unotype.TypeString, Value: "26.8.3.1"}, nil, nil
			}
		}
	}

	return bootstrapHandle(c)
}

func propertySequenceValue(properties ...*unotype.Struct) unotype.Any {
	values := make([]any, 0, len(properties))
	for _, property := range properties {
		values = append(values, property)
	}
	return unotype.Any{Type: unotype.SequenceOf(PropertyValue), Value: values}
}
