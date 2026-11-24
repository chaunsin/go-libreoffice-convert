// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"fmt"
	"maps"
	"math"
	"slices"

	"github.com/chaunsin/go-libreoffice-convert/internal/uno"
	"github.com/chaunsin/go-libreoffice-convert/internal/unotype"
)

// loadProps builds the mandatory load properties (FR-05): hidden, the
// requested ReadOnly mode, macros never executed (MacroExecMode.NEVER_EXECUTE
// = 0) and no external updates (UpdateDocMode.NO_UPDATE = 0). Password is
// optional and per-request: MediaDescriptor.idl:317-328 defines it for both
// loading and storing encrypted documents, so the SDK never decrypts content
// itself.
func loadProps(req Request) ([]any, error) {
	props := []any{
		uno.PropertyValueOf("Hidden", unoBool(true)),
		uno.PropertyValueOf("ReadOnly", unoBool(req.ReadOnly)),
		uno.PropertyValueOf("MacroExecutionMode", unoShort(0)),
		uno.PropertyValueOf("UpdateDocMode", unoShort(0)),
	}

	if req.Password != "" {
		props = append(props, uno.PropertyValueOf("Password", unoString(req.Password)))
	}

	extra, err := propertyValues(req.LoadOptions)
	if err != nil {
		return nil, err
	}

	return append(props, extra...), nil
}

// storeProps builds the export properties for the converter-owned temporary
// output: the resolved internal Filter name, Overwrite=true and, when present,
// the per-filter FilterData options. The temp file always pre-exists
// (os.CreateTemp), so the export must be allowed to replace it (spec §2 step 8);
// the final destination is replaced atomically afterwards.
func storeProps(filterName string, filterData map[string]any) ([]any, error) {
	props := []any{
		uno.PropertyValueOf("FilterName", unoString(filterName)),
		uno.PropertyValueOf("Overwrite", unoBool(true)),
	}

	if len(filterData) > 0 {
		v, err := filterDataValue(filterData)
		if err != nil {
			return nil, err
		}

		props = append(props, uno.PropertyValueOf("FilterData", v))
	}

	return props, nil
}

// withInteractionHandler appends the InteractionHandler MediaDescriptor
// property pointing at a client-exported XInteractionHandler (M6a/M6b). The
// value is a UNO interface any; LO calls back on oid during the load. When oid
// is empty it returns props unchanged (v1.0 path, AC-036).
func withInteractionHandler(props []any, oid string) []any {
	if oid == "" {
		return props
	}

	ref := unotype.Interface{OID: oid, Type: uno.XInteractionHandler}
	return append(props, uno.PropertyValueOf("InteractionHandler",
		unotype.Any{Type: uno.XInteractionHandler, Value: ref}))
}

// validatePropertyMaps fails fast on unsupported value types, on LoadOptions
// that would override the engine's security-fixed load properties, and on
// LoadOptions keys owned by Request fields (Password/ReadOnly) that would
// duplicate a PropertyValue on the wire. It runs before any URP traffic (AC-018).
func validatePropertyMaps(req Request) error {
	for _, m := range []map[string]any{req.FilterData, req.LoadOptions} {
		for k, v := range m {
			if _, err := unoAny(v); err != nil {
				return fmt.Errorf("property %q: %w", k, err)
			}
		}
	}

	for k := range req.LoadOptions {
		if protectedLoadOptions[k] {
			return fmt.Errorf("%w: LoadOptions[%q] is fixed by the engine for security", ErrInvalidRequest, k)
		}

		if field, ok := requestLoadOptions[k]; ok {
			return fmt.Errorf("%w: LoadOptions[%q] is not allowed; set %s instead", ErrInvalidRequest, k, field)
		}
	}

	return nil
}

// protectedLoadOptions are MediaDescriptor keys the engine fixes for security
// (FR-05): hidden load, macros never execute, no external updates. LoadOptions
// must not override them.
var protectedLoadOptions = map[string]bool{
	"Hidden":             true,
	"MacroExecutionMode": true,
	"UpdateDocMode":      true,
}

// requestLoadOptions are MediaDescriptor keys loadProps already emits from
// Request fields. Accepting them in LoadOptions would append a second,
// conflicting PropertyValue for the same key on the wire, so they are rejected
// and callers directed to the owning Request field (C-L6).
var requestLoadOptions = map[string]string{
	"Password": "Request.Password",
	"ReadOnly": "Request.ReadOnly",
}

// propertyValues encodes a name→value map as PropertyValue structs in sorted key
// order so the wire output is deterministic. An empty map yields no properties.
func propertyValues(m map[string]any) ([]any, error) {
	if len(m) == 0 {
		return nil, nil
	}

	keys := slices.Sorted(maps.Keys(m))

	out := make([]any, 0, len(keys))

	for _, k := range keys {
		v, err := unoAny(m[k])
		if err != nil {
			return nil, fmt.Errorf("property %q: %w", k, err)
		}

		out = append(out, uno.PropertyValueOf(k, v))
	}

	return out, nil
}

// filterDataValue wraps export options as the sequence<PropertyValue> any carried
// by storeToURL's FilterData property (filter/source/pdf/pdffilter.cxx:57-69).
func filterDataValue(m map[string]any) (unotype.Any, error) {
	items, err := propertyValues(m)
	if err != nil {
		return unotype.Any{}, err
	}

	return unotype.Any{Type: unotype.SequenceOf(uno.PropertyValue), Value: items}, nil
}

// unoAny maps a Go scalar to the UNO any a filter expects. The Go type selects
// the UNO type, so callers must match the filter's declaration (e.g. PDF
// Quality and MaxImageResolution are long; filter/source/pdf/pdfexport.hxx:48-49,
// references/libreoffice/core commit 34554daa75201720d66f503661ab6a6ea558eb73).
func unoAny(v any) (unotype.Any, error) {
	switch x := v.(type) {
	case bool:
		return unotype.Any{Type: unotype.TypeBoolean, Value: x}, nil
	case string:
		return unotype.Any{Type: unotype.TypeString, Value: x}, nil
	case int8:
		return unotype.Any{Type: unotype.TypeByte, Value: x}, nil
	case int16:
		return unotype.Any{Type: unotype.TypeShort, Value: x}, nil
	case uint16:
		return unotype.Any{Type: unotype.TypeUnsignedShort, Value: x}, nil
	case int32:
		return unotype.Any{Type: unotype.TypeLong, Value: x}, nil
	case uint32:
		return unotype.Any{Type: unotype.TypeUnsignedLong, Value: x}, nil
	case int:
		if x < math.MinInt32 || x > math.MaxInt32 {
			return unotype.Any{}, fmt.Errorf("%w: property value %d overflows UNO long", ErrInvalidRequest, x)
		}

		return unotype.Any{Type: unotype.TypeLong, Value: int32(x)}, nil
	case uint:
		if x > math.MaxUint32 {
			return unotype.Any{}, fmt.Errorf("%w: property value %d overflows UNO unsigned long", ErrInvalidRequest, x)
		}

		return unotype.Any{Type: unotype.TypeUnsignedLong, Value: uint32(x)}, nil
	case int64:
		return unotype.Any{Type: unotype.TypeHyper, Value: x}, nil
	case uint64:
		return unotype.Any{Type: unotype.TypeUnsignedHyper, Value: x}, nil
	case float32:
		return unotype.Any{Type: unotype.TypeFloat, Value: x}, nil
	case float64:
		return unotype.Any{Type: unotype.TypeDouble, Value: x}, nil
	default:
		return unotype.Any{}, fmt.Errorf("%w: unsupported property value type %T", ErrInvalidRequest, v)
	}
}

// unoBool, unoShort and unoString build typed UNO Any values for the
// mandatory load/store properties.
func unoBool(v bool) unotype.Any   { return unotype.Any{Type: unotype.TypeBoolean, Value: v} }
func unoShort(v int16) unotype.Any { return unotype.Any{Type: unotype.TypeShort, Value: v} }
func unoString(v string) unotype.Any {
	return unotype.Any{Type: unotype.TypeString, Value: v}
}
