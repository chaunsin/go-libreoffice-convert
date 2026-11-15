// Copyright (c) 2024-2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package uno

import (
	"context"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/chaunsin/go-libreoffice-convert/internal/urp"
)

func TestDecodePropertyValues(t *testing.T) {
	value := propertySequenceValue(
		PropertyValueOf("Name", urp.Any{Type: urp.TypeString, Value: writerPDFExport}),
		PropertyValueOf("Flags", urp.Any{Type: urp.TypeLong, Value: FilterExport}),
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
		PropertyValueOf("Name", urp.Any{Type: urp.TypeString, Value: "first"}),
		PropertyValueOf("Name", urp.Any{Type: urp.TypeString, Value: "second"}),
	)
	missingAny := propertySequenceValue(&urp.Struct{
		Type:   PropertyValue,
		Values: []any{"Name", int32(0), writerPDFExport, int32(0)},
	})

	tests := []struct {
		name  string
		value any
	}{
		{name: "outer value is not any", value: []any{}},
		{name: "any does not contain sequence", value: urp.Any{Type: urp.TypeString, Value: "value"}},
		{name: "sequence does not contain structs", value: urp.Any{Type: urp.SequenceOf(urp.TypeString), Value: []any{"value"}}},
		{name: "duplicate property", value: duplicate},
		{name: "property value is not any", value: missingAny},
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

func propertySequenceValue(properties ...*urp.Struct) urp.Any {
	values := make([]any, 0, len(properties))
	for _, property := range properties {
		values = append(values, property)
	}
	return urp.Any{Type: urp.SequenceOf(PropertyValue), Value: values}
}
