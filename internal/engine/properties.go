// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"

	"github.com/chaunsin/go-libreoffice-convert/internal/uno"
	"github.com/chaunsin/go-libreoffice-convert/internal/unotype"
)

// ValidatePropertyMaps fails fast on empty property names, on LoadOptions that
// would override security-fixed or request/source-owned load properties, on
// StoreOptions keys owned by typed fields or the converter's staged-output
// contract, and on unsupported UNO scalar value types. It runs before any URP
// traffic (AC-018) and is called by both the root SDK and the engine.
func ValidatePropertyMaps(req Request) error {
	for _, m := range []map[string]any{req.FilterData, req.LoadOptions, req.StoreOptions} {
		if len(m) == 0 {
			continue
		}

		for _, k := range slices.Sorted(maps.Keys(m)) {
			if strings.TrimSpace(k) == "" {
				return fmt.Errorf("%w: property name must not be empty", ErrInvalidRequest)
			}
		}
	}

	if err := validateLoadOptions(req.LoadOptions); err != nil {
		return err
	}

	if err := validateStoreOptions(req.StoreOptions); err != nil {
		return err
	}

	for _, m := range []map[string]any{req.FilterData, req.LoadOptions, req.StoreOptions} {
		if len(m) == 0 {
			continue
		}

		for _, k := range slices.Sorted(maps.Keys(m)) {
			if _, err := unoAny(m[k]); err != nil {
				return fmt.Errorf("property %q: %w", k, err)
			}
		}
	}

	return nil
}

// loadProps builds the mandatory load properties (FR-05): hidden, the
// requested ReadOnly mode, macros never executed (MacroExecMode.NEVER_EXECUTE
// = 0) and no external updates (UpdateDocMode.NO_UPDATE = 0). Password is
// optional and per-request: MediaDescriptor.idl:317-328 defines it for both
// loading and storing encrypted documents, so the SDK never decrypts content
// itself.
func loadProps(req Request) ([]any, error) {
	if err := validateLoadOptions(req.LoadOptions); err != nil {
		return nil, err
	}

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
// output: the resolved internal Filter name, Overwrite=true, caller-provided
// top-level StoreOptions and, when present, per-filter FilterData options. The
// temp file always pre-exists, so the export must be allowed to replace it;
// the final destination is replaced atomically afterwards.
func storeProps(filterName string, filterData, storeOptions map[string]any) ([]any, error) {
	if err := validateStoreOptions(storeOptions); err != nil {
		return nil, err
	}

	props := []any{
		uno.PropertyValueOf("FilterName", unoString(filterName)),
		uno.PropertyValueOf("Overwrite", unoBool(true)),
	}

	extra, err := propertyValues(storeOptions)
	if err != nil {
		return nil, err
	}

	props = append(props, extra...)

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

// protectedLoadOptions are MediaDescriptor keys the engine fixes for security
// (FR-05): hidden load, macros never execute, no external updates, and no
// legacy OpenFlags string that can override Hidden/ReadOnly
// (MediaDescriptor.idl:280-295). LoadOptions must not override them.
var protectedLoadOptions = map[string]bool{
	"Hidden":             true,
	"MacroExecutionMode": true,
	"OpenFlags":          true,
	"UpdateDocMode":      true,
}

// requestLoadOptions are MediaDescriptor keys already controlled by typed
// Request fields during load. Accepting them in LoadOptions would emit a
// conflicting duplicate or bypass Request-level staging/policy wiring (C-L6).
var requestLoadOptions = map[string]string{
	"InputStream":        "Request.SourceReader",
	"InteractionHandler": "Request.InteractionHandler",
	"Password":           "Request.Password",
	"ReadOnly":           "Request.ReadOnly",
	"Stream":             "Request.SourceReader",
}

// reservedLoadOptions are MediaDescriptor load keys owned by the converter's
// source URL contract or unsupported structured UNO types.
var reservedLoadOptions = map[string]string{
	"EncryptionData": "structured UNO encryption data is unsupported; set Request.Password instead",
	"FileName":       "converter-owned source URL",
	"URL":            "converter-owned source URL",
}

// requestStoreOptions are top-level MediaDescriptor store keys already owned by
// typed Request fields or the resolved runtime filter.
var requestStoreOptions = map[string]string{
	"FilterData":   "Request.FilterData",
	"FilterName":   "Request.FilterName",
	"OutputStream": "Request.DestinationWriter",
	"Overwrite":    "Request.Overwrite",
	"Stream":       "Request.DestinationWriter",
}

// protectedStoreOptions are top-level store properties that would override
// the converter's staged-output destination, export semantics, FilterData
// isolation, or output validation contract. In particular, LibreOffice's
// SfxObjectShell::PreDoSaveAs_Impl (sfx2/source/doc/objstor.cxx:3244-3269,
// commit 34554daa75201720d66f503661ab6a6ea558eb73) scans top-level args for
// EncryptFile/DocumentOpenPassword on writer_pdf_Export and replaces
// SID_FILTER_DATA outright; InteractionHandler is only wired on load.
// Other scalar store properties remain open for LibreOffice and
// filter-specific extensions such as FilterOptions, SelectionOnly, or
// NoThumbnail.
var protectedStoreOptions = map[string]string{
	"AsTemplate":           "storeToURL export semantics",
	"CopyStreamIfPossible": "converter output lifecycle",
	"DocumentOpenPassword": "output encryption is unsupported and overwrites FilterData for writer_pdf_Export",
	"EncryptFile":          "output encryption is unsupported and overwrites FilterData for writer_pdf_Export",
	"EncryptionData":       "structured UNO encryption data is unsupported",
	"ExportDirectory":      "converter-owned destination directory",
	"FileName":             "converter-owned destination URL",
	"InputStream":          "converter-owned export stream",
	"InteractionHandler":   "store-time interaction handler is unsupported; Request.InteractionHandler applies to load only",
	"ModifyPasswordInfo":   "output encryption is unsupported",
	"Password":             "output encryption is unsupported",
	"PasswordToModify":     "output encryption is unsupported",
	"SaveACopy":            "storeToURL export semantics",
	"SaveTo":               "storeToURL export semantics",
	"StreamForOutput":      "converter-owned output stream",
	"Unpacked":             "regular-file output validation",
	"URL":                  "converter-owned destination URL",
}

func validateLoadOptions(options map[string]any) error {
	if len(options) == 0 {
		return nil
	}

	for _, key := range slices.Sorted(maps.Keys(options)) {
		if protectedLoadOptions[key] {
			return fmt.Errorf("%w: LoadOptions[%q] is fixed by the engine for security", ErrInvalidRequest, key)
		}

		if field, ok := requestLoadOptions[key]; ok {
			return fmt.Errorf("%w: LoadOptions[%q] is not allowed; set %s instead", ErrInvalidRequest, key, field)
		}

		if reason, ok := reservedLoadOptions[key]; ok {
			return fmt.Errorf("%w: LoadOptions[%q] is reserved by the converter (%s)", ErrInvalidRequest, key, reason)
		}
	}

	return nil
}

func validateStoreOptions(options map[string]any) error {
	if len(options) == 0 {
		return nil
	}

	for _, key := range slices.Sorted(maps.Keys(options)) {
		if field, ok := requestStoreOptions[key]; ok {
			return fmt.Errorf("%w: StoreOptions[%q] is not allowed; set %s instead", ErrInvalidRequest, key, field)
		}

		if reason, ok := protectedStoreOptions[key]; ok {
			return fmt.Errorf("%w: StoreOptions[%q] is reserved by the converter (%s)", ErrInvalidRequest, key, reason)
		}
	}

	return nil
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
		if strings.TrimSpace(k) == "" {
			return nil, fmt.Errorf("%w: property name must not be empty", ErrInvalidRequest)
		}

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
