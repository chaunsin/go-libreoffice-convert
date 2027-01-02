// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package uno

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// Filter request errors. The converter package maps these stable categories to
// its public error contract in M3; callers should use errors.Is.
var (
	ErrInvalidRequest    = errors.New("uno: invalid filter request")
	ErrFilterNotFound    = errors.New("uno: filter not found")
	ErrUnsupportedFormat = errors.New("uno: unsupported export format")
	ErrAmbiguousFilter   = errors.New("uno: ambiguous export filter")
)

// filterDisambiguators narrows multi-match export filters in stages using
// LibreOffice's own preference metadata only (FilterDefault ->
// TypeDetection.Preferred -> FilterPreferred). No static format-to-filter
// table is consulted; extensions that still have multiple genuinely distinct
// candidates (e.g. html, xml) stay ErrAmbiguousFilter.
var filterDisambiguators = [...]func(Filter) bool{
	func(f Filter) bool { return f.Flags&FilterDefault != 0 },
	func(f Filter) bool { return f.TypePreferred },
	func(f Filter) bool { return f.Flags&FilterPreferred != 0 },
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
	// TypePreferred mirrors the TypeDetection.Preferred property of this
	// filter's Type entry (true when LibreOffice prefers this Type among
	// registrations sharing an extension, e.g. writer_OOXML over
	// writer_MS_Word_2007 for docx).
	TypePreferred bool
}

// NormalizeFormat returns the canonical user-facing format identifier. A UNO
// FilterName is deliberately not normalized by this function.
func NormalizeFormat(format string) string {
	return strings.ToLower(strings.TrimLeft(strings.TrimSpace(format), "."))
}

// MatchesFormat reports whether a filter with the given Type name and
// TypeDetection extensions serves format (normalized like NormalizeFormat).
// Either Type or one of Extensions must equal format; an empty format never
// matches.
func MatchesFormat(typeName string, extensions []string, format string) bool {
	norm := NormalizeFormat(format)
	if norm == "" {
		return false
	}

	if NormalizeFormat(typeName) == norm {
		return true
	}

	return slices.ContainsFunc(extensions, func(ext string) bool {
		return NormalizeFormat(ext) == norm
	})
}

// ResolveFilter selects an export filter for the services reported by an
// already-loaded document. It never performs I/O or guesses from a Filter name.
func (c *Capabilities) ResolveFilter(documentServices []string, format, filterName string, autoDetect bool) (Filter, error) {
	if c == nil {
		return Filter{}, errors.New("uno: nil capabilities")
	}

	if filterName != "" {
		if strings.TrimSpace(filterName) != filterName {
			return Filter{}, fmt.Errorf("%w: FilterName has surrounding whitespace", ErrInvalidRequest)
		}
		return c.resolveExplicitFilter(documentServices, filterName)
	}

	if !autoDetect {
		return Filter{}, fmt.Errorf("%w: automatic Filter detection is disabled", ErrInvalidRequest)
	}

	format = NormalizeFormat(format)
	if format == "" {
		return Filter{}, fmt.Errorf("%w: empty Format and FilterName", ErrInvalidRequest)
	}

	services := serviceSet(documentServices)
	matches := make([]Filter, 0, 1)

	for i := range c.filters {
		filter := &c.filters[i]
		if filter.Flags&FilterExport == 0 || !matchesDocumentService(filter, services) || !MatchesFormat(filter.Type, filter.Extensions, format) {
			continue
		}

		matches = append(matches, *filter)
	}

	if len(matches) == 0 {
		return Filter{}, fmt.Errorf(
			"%w: %q (available: %s)",
			ErrUnsupportedFormat,
			format,
			strings.Join(c.availableFormats(services), ", "),
		)
	}

	if len(matches) == 1 {
		return cloneFilter(&matches[0]), nil
	}

	for _, keep := range filterDisambiguators {
		matches = narrowFilters(matches, keep)
		if len(matches) == 1 {
			return cloneFilter(&matches[0]), nil
		}
	}

	names := make([]string, 0, len(matches))
	for _, f := range matches {
		names = append(names, f.Name)
	}

	return Filter{}, fmt.Errorf("%w: %q matches %s", ErrAmbiguousFilter, format, strings.Join(names, ", "))
}

func (c *Capabilities) resolveExplicitFilter(documentServices []string, name string) (Filter, error) {
	services := serviceSet(documentServices)

	for i := range c.filters {
		filter := &c.filters[i]
		if filter.Name != name {
			continue
		}

		if filter.Flags&FilterExport == 0 {
			return Filter{}, fmt.Errorf("%w: Filter %q has no EXPORT capability", ErrUnsupportedFormat, name)
		}

		if !matchesDocumentService(filter, services) {
			return Filter{}, fmt.Errorf(
				"%w: Filter %q requires document service %q",
				ErrUnsupportedFormat,
				name,
				filter.DocumentService,
			)
		}

		return cloneFilter(filter), nil
	}

	return Filter{}, fmt.Errorf("%w: %q", ErrFilterNotFound, name)
}

func (c *Capabilities) availableFormats(services map[string]struct{}) []string {
	seen := make(map[string]struct{})

	for i := range c.filters {
		filter := &c.filters[i]
		if filter.Flags&FilterExport == 0 || !matchesDocumentService(filter, services) {
			continue
		}

		for _, candidate := range filter.Extensions {
			if format := NormalizeFormat(candidate); format != "" {
				seen[format] = struct{}{}
			}
		}

		if format := NormalizeFormat(filter.Type); format != "" {
			seen[format] = struct{}{}
		}
	}
	return slices.Sorted(maps.Keys(seen))
}

func matchesDocumentService(f *Filter, services map[string]struct{}) bool {
	_, ok := services[f.DocumentService]
	return ok
}

func serviceSet(services []string) map[string]struct{} {
	out := make(map[string]struct{}, len(services))
	for _, service := range services {
		out[service] = struct{}{}
	}
	return out
}

func cloneFilter(f *Filter) Filter {
	filter := *f
	filter.Extensions = slices.Clone(f.Extensions)
	return filter
}

// narrowFilters adopts a preferred subset only when it is non-empty and
// strictly smaller than the input, so a disambiguation stage never invents a
// choice or discards every candidate.
func narrowFilters(filters []Filter, keep func(Filter) bool) []Filter {
	subset := make([]Filter, 0, len(filters))
	for _, f := range filters {
		if keep(f) {
			subset = append(subset, f)
		}
	}

	if len(subset) == 0 || len(subset) == len(filters) {
		return filters
	}
	return subset
}
