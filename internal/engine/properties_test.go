// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"errors"
	"math"
	"strings"
	"testing"

	"github.com/chaunsin/go-libreoffice-convert/internal/uno"
	"github.com/chaunsin/go-libreoffice-convert/internal/unotype"
)

func TestUnoAnyMapping(t *testing.T) {
	cases := []struct {
		in   any
		want *unotype.Type
		val  any
	}{
		{true, unotype.TypeBoolean, true},
		{"1-3", unotype.TypeString, "1-3"},
		{int8(-5), unotype.TypeByte, int8(-5)},
		{int16(7), unotype.TypeShort, int16(7)},
		{uint16(7), unotype.TypeUnsignedShort, uint16(7)},
		{int32(90), unotype.TypeLong, int32(90)},
		{uint32(90), unotype.TypeUnsignedLong, uint32(90)},
		{int(90), unotype.TypeLong, int32(90)},
		{uint(90), unotype.TypeUnsignedLong, uint32(90)},
		{int64(90), unotype.TypeHyper, int64(90)},
		{uint64(90), unotype.TypeUnsignedHyper, uint64(90)},
		{float32(1.5), unotype.TypeFloat, float32(1.5)},
		{float64(1.5), unotype.TypeDouble, float64(1.5)},
	}
	for _, c := range cases {
		got, err := unoAny(c.in)
		if err != nil {
			t.Fatalf("unoAny(%T): %v", c.in, err)
		}

		if got.Type != c.want || got.Value != c.val {
			t.Errorf("unoAny(%T) = {%v %v}, want {%v %v}", c.in, got.Type, got.Value, c.want, c.val)
		}
	}
}

func TestUnoAnyRejectsUnsupported(t *testing.T) {
	for _, v := range []any{[]string{"x"}, struct{}{}, complex(1, 2)} {
		if _, err := unoAny(v); !errors.Is(err, ErrInvalidRequest) {
			t.Errorf("unoAny(%T) err = %v, want INVALID_REQUEST", v, err)
		}
	}
}

func TestUnoAnyIntOverflow(t *testing.T) {
	if _, err := unoAny(int(math.MaxInt32) + 1); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("overflowing int err = %v, want INVALID_REQUEST", err)
	}
}

func TestUnoAnyUintOverflow(t *testing.T) {
	if _, err := unoAny(uint(math.MaxUint32) + 1); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("overflowing uint err = %v, want INVALID_REQUEST", err)
	}
}

func TestFilterDataValueSortedAndTyped(t *testing.T) {
	v, err := filterDataValue(map[string]any{
		"Quality":         int32(90),
		"PageRange":       "1-3",
		"ExportBookmarks": true,
	})
	if err != nil {
		t.Fatalf("filterDataValue: %v", err)
	}

	if v.Type.Class != unotype.ClassSequence || v.Type.Elem != uno.PropertyValue {
		t.Fatalf("FilterData type = %v, want sequence<PropertyValue>", v.Type)
	}

	items, ok := v.Value.([]any)
	if !ok || len(items) != 3 {
		t.Fatalf("FilterData value = %T (%d items), want 3 PropertyValues", v.Value, len(items))
	}

	// Keys are sorted so the wire output is deterministic.
	wantNames := []string{"ExportBookmarks", "PageRange", "Quality"}
	for i, name := range wantNames {
		if got := propName(t, items[i]); got != name {
			t.Errorf("item %d name = %q, want %q", i, got, name)
		}
	}

	st, ok := items[2].(*unotype.Struct)
	if !ok {
		t.Fatalf("item 2 is %T, want *unotype.Struct", items[2])
	}

	q, ok := st.Values[2].(unotype.Any)
	if !ok || q.Type != unotype.TypeLong || q.Value != int32(90) {
		t.Errorf("Quality value = %#v, want long 90", st.Values[2])
	}
}

func TestStorePropsFilterData(t *testing.T) {
	plain, err := storeProps("writer_pdf_Export", nil, nil)
	if err != nil {
		t.Fatalf("storeProps: %v", err)
	}

	if len(plain) != 2 {
		t.Fatalf("plain storeProps has %d properties, want 2", len(plain))
	}

	withData, err := storeProps("writer_pdf_Export", map[string]any{"PageRange": "1"}, nil)
	if err != nil {
		t.Fatalf("storeProps with FilterData: %v", err)
	}

	if len(withData) != 3 {
		t.Fatalf("storeProps with FilterData has %d properties, want 3", len(withData))
	}

	if name := propName(t, withData[2]); name != "FilterData" {
		t.Fatalf("last property = %q, want FilterData", name)
	}
}

func TestStorePropsStoreOptions(t *testing.T) {
	props, err := storeProps(
		"writer_pdf_Export",
		map[string]any{"PageRange": "1"},
		map[string]any{"SelectionOnly": true, "FilterOptions": "UTF8,LF"},
	)
	if err != nil {
		t.Fatalf("storeProps with StoreOptions: %v", err)
	}

	if len(props) != 5 {
		t.Fatalf("storeProps has %d properties, want 5", len(props))
	}

	wantNames := []string{"FilterName", "Overwrite", "FilterOptions", "SelectionOnly", "FilterData"}
	for i, want := range wantNames {
		if got := propName(t, props[i]); got != want {
			t.Errorf("property %d name = %q, want %q", i, got, want)
		}
	}
}

func TestLoadPropsLoadOptions(t *testing.T) {
	props, err := loadProps(Request{ReadOnly: true, LoadOptions: map[string]any{"Zoom": int16(100)}})
	if err != nil {
		t.Fatalf("loadProps: %v", err)
	}

	if len(props) != 5 {
		t.Fatalf("loadProps has %d properties, want 5", len(props))
	}

	if name := propName(t, props[4]); name != "Zoom" {
		t.Fatalf("last property = %q, want Zoom", name)
	}
}

func TestValidatePropertyMaps(t *testing.T) {
	if err := ValidatePropertyMaps(Request{LoadOptions: map[string]any{"Hidden": true}}); !errors.Is(err, ErrInvalidRequest) {
		t.Errorf("protected LoadOptions err = %v, want INVALID_REQUEST", err)
	}

	if err := ValidatePropertyMaps(Request{FilterData: map[string]any{"X": []string{}}}); !errors.Is(err, ErrInvalidRequest) {
		t.Errorf("unsupported FilterData err = %v, want INVALID_REQUEST", err)
	}

	if err := ValidatePropertyMaps(Request{
		FilterData:   map[string]any{"PageRange": "1"},
		LoadOptions:  map[string]any{"Zoom": int16(100)},
		StoreOptions: map[string]any{"FilterOptions": "UTF8,LF", "SelectionOnly": true, "NoThumbnail": true},
	}); err != nil {
		t.Errorf("valid FilterData err = %v, want nil", err)
	}
}

// TestValidatePropertyMapsRequestOwnedKeys covers C-L6: Password/ReadOnly in
// LoadOptions would duplicate the PropertyValue loadProps emits from the
// Request fields, so they are rejected with a message naming the owning field.
func TestValidatePropertyMapsRequestOwnedKeys(t *testing.T) {
	cases := []struct {
		key   string
		value any
		field string
	}{
		{"Password", "secret", "Request.Password"},
		{"ReadOnly", true, "Request.ReadOnly"},
	}

	for _, c := range cases {
		err := ValidatePropertyMaps(Request{LoadOptions: map[string]any{c.key: c.value}})
		if !errors.Is(err, ErrInvalidRequest) {
			t.Errorf("LoadOptions[%q] err = %v, want INVALID_REQUEST", c.key, err)
		}

		if err != nil && !strings.Contains(err.Error(), c.field) {
			t.Errorf("LoadOptions[%q] err = %v, want it to name %s", c.key, err, c.field)
		}
	}

	// A benign key is still accepted; only the request-owned keys are rejected.
	if err := ValidatePropertyMaps(Request{LoadOptions: map[string]any{"Zoom": int16(100)}}); err != nil {
		t.Errorf("benign LoadOptions err = %v, want nil", err)
	}
}

func TestValidatePropertyMapsReservedKeys(t *testing.T) {
	for key := range requestLoadOptions {
		err := ValidatePropertyMaps(Request{LoadOptions: map[string]any{key: "value"}})
		if !errors.Is(err, ErrInvalidRequest) {
			t.Errorf("LoadOptions[%q] err = %v, want INVALID_REQUEST", key, err)
		}
	}

	for key := range reservedLoadOptions {
		err := ValidatePropertyMaps(Request{LoadOptions: map[string]any{key: "value"}})
		if !errors.Is(err, ErrInvalidRequest) {
			t.Errorf("reserved LoadOptions[%q] err = %v, want INVALID_REQUEST", key, err)
		}
	}

	for key := range requestStoreOptions {
		err := ValidatePropertyMaps(Request{StoreOptions: map[string]any{key: "value"}})
		if !errors.Is(err, ErrInvalidRequest) {
			t.Errorf("StoreOptions[%q] err = %v, want INVALID_REQUEST", key, err)
		}
	}

	for key := range protectedStoreOptions {
		err := ValidatePropertyMaps(Request{StoreOptions: map[string]any{key: "value"}})
		if !errors.Is(err, ErrInvalidRequest) {
			t.Errorf("protected StoreOptions[%q] err = %v, want INVALID_REQUEST", key, err)
		}
	}

	for _, key := range []string{"EncryptFile", "DocumentOpenPassword"} {
		err := ValidatePropertyMaps(Request{StoreOptions: map[string]any{key: true}})
		if !errors.Is(err, ErrInvalidRequest) || !strings.Contains(err.Error(), "overwrites FilterData") {
			t.Errorf("StoreOptions[%q] err = %v, want INVALID_REQUEST mentioning FilterData overwrite", key, err)
		}
	}

	err := ValidatePropertyMaps(Request{StoreOptions: map[string]any{"InteractionHandler": "x"}})
	if !errors.Is(err, ErrInvalidRequest) ||
		!strings.Contains(err.Error(), "store-time interaction handler is unsupported") ||
		strings.Contains(err.Error(), "set Request.InteractionHandler instead") {
		t.Errorf("StoreOptions[InteractionHandler] err = %v, want unsupported store-time message", err)
	}
}

func TestValidatePropertyMapsRejectsBlankNames(t *testing.T) {
	for name, req := range map[string]Request{
		"FilterData":   {FilterData: map[string]any{" ": "value"}},
		"LoadOptions":  {LoadOptions: map[string]any{"\t": "value"}},
		"StoreOptions": {StoreOptions: map[string]any{"": "value"}},
	} {
		if err := ValidatePropertyMaps(req); !errors.Is(err, ErrInvalidRequest) {
			t.Errorf("%s blank key err = %v, want INVALID_REQUEST", name, err)
		}
	}
}

// TestLoadPropsRequestFieldsNotDuplicated verifies the Request fields produce
// exactly one Password and one ReadOnly PropertyValue, so the wire never carries
// conflicting duplicates once LoadOptions rejects those keys (C-L6).
func TestLoadPropsRequestFieldsNotDuplicated(t *testing.T) {
	props, err := loadProps(Request{Password: "secret", ReadOnly: true})
	if err != nil {
		t.Fatalf("loadProps: %v", err)
	}

	counts := map[string]int{}
	for _, p := range props {
		counts[propName(t, p)]++
	}

	if counts["Password"] != 1 {
		t.Errorf("Password appears %d times, want 1", counts["Password"])
	}

	if counts["ReadOnly"] != 1 {
		t.Errorf("ReadOnly appears %d times, want 1", counts["ReadOnly"])
	}
}

func TestUnoAnyScalarBoundaries(t *testing.T) {
	// Boundary valid int / uint
	gotMinInt, err := unoAny(int(math.MinInt32))
	if err != nil || gotMinInt.Value != int32(math.MinInt32) {
		t.Fatalf("unoAny(MinInt32): val=%v err=%v", gotMinInt.Value, err)
	}

	gotMaxInt, err := unoAny(int(math.MaxInt32))
	if err != nil || gotMaxInt.Value != int32(math.MaxInt32) {
		t.Fatalf("unoAny(MaxInt32): val=%v err=%v", gotMaxInt.Value, err)
	}

	gotMaxUint, err := unoAny(uint(math.MaxUint32))
	if err != nil || gotMaxUint.Value != uint32(math.MaxUint32) {
		t.Fatalf("unoAny(MaxUint32): val=%v err=%v", gotMaxUint.Value, err)
	}

	// Underflow int (< MinInt32)
	if _, err := unoAny(int(math.MinInt32) - 1); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("underflow int err = %v, want INVALID_REQUEST", err)
	}

	// Nil and complex values
	for _, v := range []any{nil, map[string]any{}, func() {}, make(chan int)} {
		if _, err := unoAny(v); !errors.Is(err, ErrInvalidRequest) {
			t.Errorf("unoAny(%T) err = %v, want INVALID_REQUEST", v, err)
		}
	}
}

func TestPropertyValuesEmptyAndError(t *testing.T) {
	res, err := propertyValues(nil)
	if err != nil || res != nil {
		t.Fatalf("propertyValues(nil) = (%v, %v), want (nil, nil)", res, err)
	}

	res, err = propertyValues(map[string]any{})
	if err != nil || res != nil {
		t.Fatalf("propertyValues({}) = (%v, %v), want (nil, nil)", res, err)
	}

	_, err = propertyValues(map[string]any{"invalid": complex(1, 2)})
	if !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("propertyValues with invalid value err = %v, want ErrInvalidRequest", err)
	}

	if !strings.Contains(err.Error(), `property "invalid"`) {
		t.Fatalf("propertyValues error %q does not mention property name", err.Error())
	}

	if _, err := propertyValues(map[string]any{" ": true}); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("propertyValues blank key err = %v, want INVALID_REQUEST", err)
	}
}

func TestFilterDataValueUnsupportedType(t *testing.T) {
	_, err := filterDataValue(map[string]any{"InvalidType": []string{"a"}})
	if !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("filterDataValue with unsupported type err = %v, want ErrInvalidRequest", err)
	}
}

func TestLoadPropsErrorOnUnsupportedType(t *testing.T) {
	req := Request{
		LoadOptions: map[string]any{
			"BadOption": []int{1, 2, 3},
		},
	}

	_, err := loadProps(req)
	if !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("loadProps with unsupported type err = %v, want ErrInvalidRequest", err)
	}
}

func TestStorePropsErrorOnUnsupportedType(t *testing.T) {
	_, err := storeProps("writer_pdf_Export", nil, map[string]any{
		"BadOption": make(chan int),
	})
	if !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("storeProps with unsupported type err = %v, want ErrInvalidRequest", err)
	}
}

func TestValidatePropertyMapsAllProtectedKeys(t *testing.T) {
	for k := range protectedLoadOptions {
		req := Request{LoadOptions: map[string]any{k: true}}

		err := ValidatePropertyMaps(req)
		if !errors.Is(err, ErrInvalidRequest) {
			t.Errorf("protected key %q err = %v, want ErrInvalidRequest", k, err)
		}

		if err != nil && !strings.Contains(err.Error(), "fixed by the engine for security") {
			t.Errorf("protected key %q err = %v, want security message", k, err)
		}
	}
}

func TestValidatePropertyMapsLoadOptionsUnsupportedType(t *testing.T) {
	req := Request{
		LoadOptions: map[string]any{
			"Custom": complex(1, 2),
		},
	}

	err := ValidatePropertyMaps(req)
	if !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("validatePropertyMaps with unsupported LoadOptions err = %v, want ErrInvalidRequest", err)
	}
}

func TestValidatePropertyMapsStoreOptionsUnsupportedType(t *testing.T) {
	req := Request{
		StoreOptions: map[string]any{
			"FilterOptions": complex(1, 2),
		},
	}

	err := ValidatePropertyMaps(req)
	if !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("ValidatePropertyMaps with unsupported StoreOptions err = %v, want ErrInvalidRequest", err)
	}
}

func TestLoadPropsRejectsReservedKeys(t *testing.T) {
	for k := range protectedLoadOptions {
		if _, err := loadProps(Request{LoadOptions: map[string]any{k: true}}); !errors.Is(err, ErrInvalidRequest) {
			t.Errorf("loadProps protected key %q err = %v, want INVALID_REQUEST", k, err)
		}
	}

	for k, field := range requestLoadOptions {
		_, err := loadProps(Request{LoadOptions: map[string]any{k: "v"}})
		if !errors.Is(err, ErrInvalidRequest) || !strings.Contains(err.Error(), field) {
			t.Errorf("loadProps request key %q err = %v, want INVALID_REQUEST mentioning %s", k, err, field)
		}
	}

	for k, reason := range reservedLoadOptions {
		_, err := loadProps(Request{LoadOptions: map[string]any{k: "v"}})
		if !errors.Is(err, ErrInvalidRequest) || !strings.Contains(err.Error(), reason) {
			t.Errorf("loadProps reserved key %q err = %v, want INVALID_REQUEST mentioning %s", k, err, reason)
		}
	}
}

func TestStorePropsRejectsReservedKeysAndInvalidFilterData(t *testing.T) {
	for k, field := range requestStoreOptions {
		_, err := storeProps("writer_pdf_Export", nil, map[string]any{k: "v"})
		if !errors.Is(err, ErrInvalidRequest) || !strings.Contains(err.Error(), field) {
			t.Errorf("storeProps request key %q err = %v, want INVALID_REQUEST mentioning %s", k, err, field)
		}
	}

	for k, reason := range protectedStoreOptions {
		_, err := storeProps("writer_pdf_Export", nil, map[string]any{k: "v"})
		if !errors.Is(err, ErrInvalidRequest) || !strings.Contains(err.Error(), reason) {
			t.Errorf("storeProps protected key %q err = %v, want INVALID_REQUEST mentioning %s", k, err, reason)
		}
	}

	if _, err := storeProps("writer_pdf_Export", map[string]any{"Bad": []string{"a"}}, nil); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("storeProps invalid FilterData err = %v, want INVALID_REQUEST", err)
	}
}

func TestValidatePropertyMapsDeterministicOrder(t *testing.T) {
	for range 16 {
		err := ValidatePropertyMaps(Request{
			StoreOptions: map[string]any{
				"URL":        "file:///tmp/x",
				"FilterName": "writer_pdf_Export",
			},
		})
		if !errors.Is(err, ErrInvalidRequest) || !strings.Contains(err.Error(), `StoreOptions["FilterName"]`) {
			t.Fatalf("reserved key error = %v, want FilterName first", err)
		}

		err = ValidatePropertyMaps(Request{
			StoreOptions: map[string]any{
				"ZBad": []string{"z"},
				"ABad": []string{"a"},
			},
		})
		if !errors.Is(err, ErrInvalidRequest) || !strings.Contains(err.Error(), `property "ABad"`) {
			t.Fatalf("unsupported value error = %v, want ABad first", err)
		}
	}
}

// TestLoadPropsPassword verifies that the password is a per-request load
// property and never leaks into requests without one.
func TestLoadPropsPassword(t *testing.T) {
	plain, err := loadProps(Request{ReadOnly: true})
	if err != nil {
		t.Fatalf("loadProps: %v", err)
	}

	if len(plain) != 4 {
		t.Fatalf("plain loadProps has %d properties, want 4", len(plain))
	}

	for _, p := range plain {
		if propName(t, p) == "Password" {
			t.Fatal("plain request must not carry a Password property")
		}
	}

	withPwd, err := loadProps(Request{ReadOnly: true, Password: "secret"})
	if err != nil {
		t.Fatalf("loadProps with password: %v", err)
	}

	if len(withPwd) != 5 {
		t.Fatalf("password loadProps has %d properties, want 5", len(withPwd))
	}

	last := withPwd[len(withPwd)-1]
	if propName(t, last) != "Password" {
		t.Fatalf("last property = %q, want Password", propName(t, last))
	}

	st, ok := last.(*unotype.Struct)
	if !ok {
		t.Fatalf("last property is %T, want *unotype.Struct", last)
	}

	value, ok := st.Values[2].(unotype.Any)
	if !ok || value.Value != "secret" {
		t.Fatalf("Password value = %#v, want unotype.Any{string, secret}", st.Values[2])
	}

	if value.Type != unotype.TypeString {
		t.Fatalf("Password type = %v, want string", value.Type)
	}
}

func TestWithInteractionHandler(t *testing.T) {
	props := []any{"existing"}

	if got := withInteractionHandler(props, ""); len(got) != 1 || got[0] != "existing" {
		t.Fatalf("empty oid changed props: %+v", got)
	}

	got := withInteractionHandler(props, "handler-1")
	if len(got) != 2 {
		t.Fatalf("props = %+v, want 2 entries", got)
	}

	value, ok := got[1].(*unotype.Struct)
	if !ok {
		t.Fatalf("interaction property is %T, want *unotype.Struct", got[1])
	}

	if len(value.Values) < 4 {
		t.Fatalf("property values = %+v", value.Values)
	}

	name, ok := value.Values[0].(string)
	if !ok || name != "InteractionHandler" {
		t.Fatalf("property name = %v", value.Values[0])
	}

	anyValue, ok := value.Values[2].(unotype.Any)
	if !ok || anyValue.Type != uno.XInteractionHandler {
		t.Fatalf("property value = %+v", value.Values[2])
	}

	ref, ok := anyValue.Value.(unotype.Interface)
	if !ok || ref.OID != "handler-1" || ref.Type != uno.XInteractionHandler {
		t.Fatalf("handler reference = %+v", anyValue.Value)
	}
}

func propName(t *testing.T, p any) string {
	t.Helper()

	st, ok := p.(*unotype.Struct)
	if !ok {
		t.Fatalf("property is %T, want *unotype.Struct", p)
	}

	name, ok := st.Values[0].(string)
	if !ok {
		t.Fatalf("property name is %T, want string", st.Values[0])
	}
	return name
}
