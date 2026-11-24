// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package uno

import (
	"errors"
	"fmt"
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

// NormalizeFormat returns the canonical user-facing format identifier. A UNO
// FilterName is deliberately not normalized by this function.
func NormalizeFormat(format string) string {
	return strings.ToLower(strings.TrimLeft(strings.TrimSpace(format), "."))
}

// ResolveFilter selects an export filter for the services reported by an
// already-loaded document. It never performs I/O or guesses from a Filter name.
func (c *Capabilities) ResolveFilter(documentServices []string, format, filterName string, autoDetect bool) (Filter, error) {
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
		if filter.Flags&FilterExport == 0 || !matchesDocumentService(filter, services) || !matchesFormat(filter, format) {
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

	defaults := make([]Filter, 0, 1)

	for _, f := range matches {
		if f.Flags&FilterDefault != 0 {
			defaults = append(defaults, f)
		}
	}

	if len(defaults) == 1 {
		return cloneFilter(&defaults[0]), nil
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
	formats := make([]string, 0)

	for i := range c.filters {
		filter := &c.filters[i]
		if filter.Flags&FilterExport == 0 || !matchesDocumentService(filter, services) {
			continue
		}

		candidates := make([]string, 0, len(filter.Extensions)+1)
		candidates = append(candidates, filter.Extensions...)
		candidates = append(candidates, filter.Type)

		for _, candidate := range candidates {
			format := NormalizeFormat(candidate)
			if format == "" {
				continue
			}

			if _, exists := seen[format]; exists {
				continue
			}

			seen[format] = struct{}{}
			formats = append(formats, format)
		}
	}

	slices.Sort(formats)
	return formats
}

func matchesDocumentService(f *Filter, services map[string]struct{}) bool {
	_, ok := services[f.DocumentService]
	return ok
}

func matchesFormat(f *Filter, format string) bool {
	if NormalizeFormat(f.Type) == format {
		return true
	}

	return slices.ContainsFunc(f.Extensions, func(ext string) bool {
		return NormalizeFormat(ext) == format
	})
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
