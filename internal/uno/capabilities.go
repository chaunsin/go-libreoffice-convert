// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package uno

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/chaunsin/go-libreoffice-convert/internal/unotype"
	"github.com/chaunsin/go-libreoffice-convert/internal/urp"
)

const (
	filterFactoryService = "com.sun.star.document.FilterFactory"
	typeDetectionService = "com.sun.star.document.TypeDetection"
)

// Runtime capability flag values from include/comphelper/documentconstants.hxx.
const (
	FilterImport  int32 = 0x00000001
	FilterExport  int32 = 0x00000002
	FilterDefault int32 = 0x00000100
)

// RuntimeInfo describes the connected LibreOffice Runtime. BuildID and
// Platform are empty until a stable remote UNO source is confirmed; a
// client-local installation file must not be presented as the remote
// Runtime's identity.
type RuntimeInfo struct {
	ProductName string
	Version     string
	BuildID     string
	Platform    string
}

// Filter is one FilterFactory record joined with TypeDetection extension hints.
// Extensions never come from a hard-coded format-to-filter mapping.
type Filter struct {
	Name            string
	UIName          string
	DocumentService string
	Type            string
	Flags           int32
	Extensions      []string
}

// Capabilities is an immutable snapshot built by DiscoverCapabilities. Accessors
// return copies so callers cannot modify the snapshot or one another's views.
type Capabilities struct {
	runtime RuntimeInfo
	filters []Filter
}

// NewCapabilities builds an immutable snapshot from an already-read runtime
// and filter table. Production code uses DiscoverCapabilities; this
// constructor is the seam higher-layer tests use to script a conversion.
func NewCapabilities(runtime RuntimeInfo, filters []Filter) *Capabilities {
	cloned := make([]Filter, len(filters))
	for i := range filters {
		cloned[i] = cloneFilter(&filters[i])
	}
	return &Capabilities{runtime: runtime, filters: cloned}
}

// Runtime returns the Runtime identity captured with this snapshot.
func (c *Capabilities) Runtime() RuntimeInfo { return c.runtime }

// Filters returns a deep copy of the snapshot's Filter records.
func (c *Capabilities) Filters() []Filter {
	filters := make([]Filter, 0, len(c.filters))
	for i := range c.filters {
		filters = append(filters, cloneFilter(&c.filters[i]))
	}

	return filters
}

// DiscoverCapabilities reads the actual FilterFactory and TypeDetection
// services. It fails instead of returning an empty or partially trusted table.
//
//nolint:nonamedreturns // named err is required by the deferred protocol marker.
func (s *Session) DiscoverCapabilities(ctx context.Context) (caps *Capabilities, err error) {
	// A discovery is a new capability epoch: the connected LO's filter table
	// (and therefore its document classes) may have changed, so any previously
	// cached class-to-services mapping is no longer authoritative. Reset even
	// on a failed refresh, which itself signals that remote state moved.
	s.resetServiceCache()

	// Malformed discovery replies are protocol violations. Marking them here
	// keeps callers from having to match the "uno: " textual prefix. Typed
	// causes (context, connection, remote exceptions) remain discoverable
	// through Unwrap and take precedence when callers classify.
	defer func() { err = urp.MarkProtocol(err) }()

	factory, err := s.Service(ctx, filterFactoryService, XNameAccess)
	if err != nil {
		return nil, fmt.Errorf("uno: discover %s: %w", filterFactoryService, err)
	}
	// Discovery runs on every session build and RefreshCapabilities; without
	// these releases a long-lived session accumulates remote objects (M1).
	defer func() { _ = factory.Release() }()

	detection, err := s.Service(ctx, typeDetectionService, XNameAccess)
	if err != nil {
		return nil, fmt.Errorf("uno: discover %s: %w", typeDetectionService, err)
	}

	defer func() { _ = detection.Release() }()

	namesValue, _, err := factory.Call(ctx, GetElementNames)
	if err != nil {
		return nil, fmt.Errorf("uno: enumerate FilterFactory: %w", err)
	}

	names, err := stringsFromSequence(namesValue)
	if err != nil {
		return nil, fmt.Errorf("uno: enumerate FilterFactory: %w", err)
	}

	if len(names) == 0 {
		return nil, errors.New("uno: FilterFactory returned no filters")
	}

	typesValue, _, err := detection.Call(ctx, GetElementNames)
	if err != nil {
		return nil, fmt.Errorf("uno: enumerate TypeDetection: %w", err)
	}

	typeNames, err := stringsFromSequence(typesValue)
	if err != nil {
		return nil, fmt.Errorf("uno: enumerate TypeDetection: %w", err)
	}

	if len(typeNames) == 0 {
		return nil, errors.New("uno: TypeDetection returned no types")
	}

	filters, err := readFilters(ctx, factory, detection, names)
	if err != nil {
		return nil, err
	}

	runtime, err := readRuntimeInfo(ctx, s)
	if err != nil {
		return nil, fmt.Errorf("uno: discover Runtime information: %w", err)
	}

	return &Capabilities{runtime: runtime, filters: filters}, nil
}

func readFilters(ctx context.Context, factory, detection *Object, names []string) ([]Filter, error) {
	filters := make([]Filter, 0, len(names))
	typeExtensions := make(map[string][]string)

	for _, name := range names {
		value, _, err := factory.Call(ctx, GetByName, name)
		if err != nil {
			return nil, fmt.Errorf("uno: read Filter %q: %w", name, err)
		}

		properties, err := decodePropertyValues(value)
		if err != nil {
			return nil, fmt.Errorf("uno: read Filter %q: %w", name, err)
		}

		filter, err := filterFromProperties(properties)
		if err != nil {
			return nil, fmt.Errorf("uno: read Filter %q: %w", name, err)
		}

		if filter.Name != name {
			return nil, fmt.Errorf("uno: Filter %q declares inconsistent Name %q", name, filter.Name)
		}

		extensions, ok := typeExtensions[filter.Type]
		if !ok {
			extensions, err = readTypeExtensions(ctx, detection, filter.Type)
			if err != nil {
				return nil, err
			}

			typeExtensions[filter.Type] = extensions
		}

		filter.Extensions = slices.Clone(extensions)
		filters = append(filters, filter)
	}

	slices.SortFunc(filters, func(a, b Filter) int { return strings.Compare(a.Name, b.Name) })
	return filters, nil
}

func filterFromProperties(properties map[string]any) (Filter, error) {
	name, err := requiredStringProperty(properties, "Name")
	if err != nil {
		return Filter{}, err
	}

	uiName, err := requiredStringProperty(properties, "UIName")
	if err != nil {
		return Filter{}, err
	}

	documentService, err := requiredStringProperty(properties, "DocumentService")
	if err != nil {
		return Filter{}, err
	}

	typeName, err := requiredStringProperty(properties, "Type")
	if err != nil {
		return Filter{}, err
	}

	if name == "" || documentService == "" || typeName == "" {
		return Filter{}, errors.New("uno: Filter Name, DocumentService and Type must not be empty")
	}

	flags, ok := properties["Flags"].(int32)
	if !ok {
		return Filter{}, fmt.Errorf("uno: Filter Flags is %T, want UNO long", properties["Flags"])
	}

	return Filter{
		Name:            name,
		UIName:          uiName,
		DocumentService: documentService,
		Type:            typeName,
		Flags:           flags,
	}, nil
}

func readTypeExtensions(ctx context.Context, detection *Object, typeName string) ([]string, error) {
	value, _, err := detection.Call(ctx, GetByName, typeName)
	if err != nil {
		return nil, fmt.Errorf("uno: join Filter Type %q with TypeDetection: %w", typeName, err)
	}

	properties, err := decodePropertyValues(value)
	if err != nil {
		return nil, fmt.Errorf("uno: read TypeDetection entry %q: %w", typeName, err)
	}

	value, ok := properties["Extensions"]
	if !ok {
		return nil, nil
	}

	extensions, err := stringsFromSequence(value)
	if err != nil {
		return nil, fmt.Errorf("uno: TypeDetection entry %q Extensions: %w", typeName, err)
	}

	normalized := make([]string, 0, len(extensions))

	seen := make(map[string]struct{}, len(extensions))
	for _, extension := range extensions {
		extension = NormalizeFormat(extension)
		if extension == "" {
			continue
		}

		if _, exists := seen[extension]; exists {
			continue
		}

		seen[extension] = struct{}{}
		normalized = append(normalized, extension)
	}

	slices.Sort(normalized)
	return normalized, nil
}

func decodePropertyValues(value any) (map[string]any, error) {
	a, ok := value.(unotype.Any)
	if !ok {
		return nil, fmt.Errorf("uno: getByName returned %T, want any", value)
	}

	sequence, ok := a.Value.([]any)
	if !ok {
		return nil, fmt.Errorf("uno: getByName any contains %T, want a sequence", a.Value)
	}

	properties := make(map[string]any, len(sequence))
	for _, element := range sequence {
		property, ok := element.(*unotype.Struct)
		if !ok || property.Type.Name != PropertyValue.Name {
			return nil, fmt.Errorf("uno: sequence element is %T, want PropertyValue", element)
		}

		if len(property.Values) != len(PropertyValue.MemberTypes()) {
			return nil, fmt.Errorf("uno: PropertyValue has %d fields, want 4", len(property.Values))
		}

		name, ok := property.Values[0].(string)
		if !ok {
			return nil, fmt.Errorf("uno: PropertyValue.Name is %T, want string", property.Values[0])
		}

		propertyValue, ok := property.Values[2].(unotype.Any)
		if !ok {
			return nil, fmt.Errorf("uno: PropertyValue %q Value is %T, want any", name, property.Values[2])
		}

		if _, exists := properties[name]; exists {
			return nil, fmt.Errorf("uno: duplicate PropertyValue %q", name)
		}

		properties[name] = propertyValue.Value
	}
	return properties, nil
}

func requiredStringProperty(properties map[string]any, name string) (string, error) {
	value, ok := properties[name].(string)
	if !ok {
		return "", fmt.Errorf("uno: Filter property %s is %T, want string", name, properties[name])
	}
	return value, nil
}

func stringsFromSequence(value any) ([]string, error) {
	sequence, ok := value.([]any)
	if !ok {
		return nil, fmt.Errorf("uno: value is %T, want a sequence", value)
	}

	stringsOut := make([]string, 0, len(sequence))
	for _, element := range sequence {
		text, ok := element.(string)
		if !ok {
			return nil, fmt.Errorf("uno: sequence element is %T, want string", element)
		}

		stringsOut = append(stringsOut, text)
	}
	return stringsOut, nil
}
