// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package uno

import (
	"errors"
	"strings"
	"testing"
)

const (
	spreadsheetDocumentService = "com.sun.star.sheet.SpreadsheetDocument"
	otherFilterType            = "other_Internal_Type"
)

func TestNormalizeFormat(t *testing.T) {
	tests := []struct {
		name   string
		format string
		want   string
	}{
		{name: "plain", format: "pdf", want: "pdf"},
		{name: "mixed case and dot", format: ".PDF", want: "pdf"},
		{name: "whitespace", format: " PDF ", want: "pdf"},
		{name: "multiple dots", format: "..Pdf", want: "pdf"},
		{name: "only dots", format: " .. ", want: ""},
		{name: "unicode whitespace", format: "\u3000PDF\n", want: "pdf"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := NormalizeFormat(tt.format); got != tt.want {
				t.Fatalf("NormalizeFormat(%q) = %q, want %q", tt.format, got, tt.want)
			}
		})
	}
}

func TestResolveFilter(t *testing.T) {
	writer := Filter{
		Name:            writerPDFExport,
		DocumentService: textDocumentService,
		Type:            pdfType,
		Flags:           FilterExport,
		Extensions:      []string{"pdf"},
	}
	calc := Filter{
		Name:            "calc_pdf_Export",
		DocumentService: spreadsheetDocumentService,
		Type:            pdfType,
		Flags:           FilterExport,
		Extensions:      []string{"pdf"},
	}

	tests := []struct {
		name        string
		filters     []Filter
		services    []string
		format      string
		filterName  string
		autoDetect  bool
		want        string
		wantErr     error
		errContains string
	}{
		{
			name: "auto detects normalized extension", filters: []Filter{writer, calc},
			services: []string{textDocumentService}, format: " .PDF ", autoDetect: true, want: writerPDFExport,
		},
		{
			name: "matches complete internal type", filters: []Filter{writer},
			services: []string{textDocumentService}, format: "PDF_PORTABLE_DOCUMENT_FORMAT", autoDetect: true, want: writerPDFExport,
		},
		{
			name: "document service separates same extension", filters: []Filter{writer, calc},
			services: []string{spreadsheetDocumentService}, format: "pdf", autoDetect: true, want: "calc_pdf_Export",
		},
		{
			name: "explicit filter wins over format", filters: []Filter{writer, calc},
			services: []string{textDocumentService}, format: "unknown", filterName: writerPDFExport, want: writerPDFExport,
		},
		{
			name: "unknown explicit filter", filters: []Filter{writer}, services: []string{textDocumentService},
			filterName: "missing", wantErr: ErrFilterNotFound,
		},
		{
			name: "explicit filter without export", filters: []Filter{{Name: "import", DocumentService: textDocumentService, Flags: FilterImport}},
			services: []string{textDocumentService}, filterName: "import", wantErr: ErrUnsupportedFormat,
		},
		{
			name: "explicit filter wrong document service", filters: []Filter{writer},
			services: []string{spreadsheetDocumentService}, filterName: writerPDFExport, wantErr: ErrUnsupportedFormat,
		},
		{
			name: "explicit filter rejects whitespace", filters: []Filter{writer}, services: []string{textDocumentService},
			filterName: " " + writerPDFExport, wantErr: ErrInvalidRequest,
		},
		{
			name: "automatic detection disabled", filters: []Filter{writer}, services: []string{textDocumentService},
			format: "pdf", autoDetect: false, wantErr: ErrInvalidRequest,
		},
		{
			name: "empty request", filters: []Filter{writer}, services: []string{textDocumentService},
			autoDetect: true, wantErr: ErrInvalidRequest,
		},
		{
			name: "ambiguous filters", filters: []Filter{writer, {
				Name: "writer_other_Export", DocumentService: textDocumentService, Type: otherFilterType,
				Flags: FilterExport, Extensions: []string{".PDF"},
			}}, services: []string{textDocumentService}, format: "pdf", autoDetect: true, wantErr: ErrAmbiguousFilter,
		},
		{
			name: "one default resolves ambiguity", filters: []Filter{writer, {
				Name: "writer_default_Export", DocumentService: textDocumentService, Type: otherFilterType,
				Flags: FilterExport | FilterDefault, Extensions: []string{"pdf"},
			}}, services: []string{textDocumentService}, format: "pdf", autoDetect: true, want: "writer_default_Export",
		},
		{
			name: "multiple defaults remain ambiguous", filters: []Filter{{
				Name: "writer_default_Export", DocumentService: textDocumentService, Type: otherFilterType,
				Flags: FilterExport | FilterDefault, Extensions: []string{"pdf"},
			}, {
				Name: "writer_second_default_Export", DocumentService: textDocumentService, Type: pdfType,
				Flags: FilterExport | FilterDefault, Extensions: []string{"pdf"},
			}}, services: []string{textDocumentService}, format: "pdf", autoDetect: true, wantErr: ErrAmbiguousFilter,
		},
		{
			name: "unknown format reports sorted clues", filters: []Filter{writer, calc},
			services: []string{textDocumentService}, format: "unknown", autoDetect: true,
			wantErr: ErrUnsupportedFormat, errContains: NormalizeFormat(pdfType),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := &Capabilities{filters: tt.filters}

			got, err := c.ResolveFilter(tt.services, tt.format, tt.filterName, tt.autoDetect)
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("ResolveFilter error = %v, want errors.Is(%v)", err, tt.wantErr)
				}

				if tt.errContains != "" && !strings.Contains(err.Error(), tt.errContains) {
					t.Fatalf("ResolveFilter error = %q, want clue %q", err, tt.errContains)
				}
				return
			}

			if err != nil {
				t.Fatalf("ResolveFilter: %v", err)
			}

			if got.Name != tt.want {
				t.Fatalf("ResolveFilter = %q, want %q", got.Name, tt.want)
			}
		})
	}
}

func TestCapabilitiesAccessorsReturnDeepCopies(t *testing.T) {
	c := &Capabilities{
		runtime: RuntimeInfo{ProductName: "LibreOffice", Version: "26.8.3.1"},
		filters: []Filter{{
			Name: writerPDFExport, DocumentService: textDocumentService, Type: pdfType,
			Flags: FilterExport, Extensions: []string{"pdf"},
		}},
	}

	first := c.Filters()
	first[0].Name = "changed"
	first[0].Extensions[0] = "changed"

	second := c.Filters()
	if second[0].Name != writerPDFExport || second[0].Extensions[0] != "pdf" {
		t.Fatalf("caller modified snapshot: %+v", second[0])
	}

	if got := c.Runtime(); got.ProductName != "LibreOffice" || got.BuildID != "" {
		t.Fatalf("Runtime() = %+v", got)
	}
}

func TestCapabilitiesAndFilterNilGuards(t *testing.T) {
	var nilCaps *Capabilities
	if got := nilCaps.Runtime(); got != (RuntimeInfo{}) {
		t.Fatalf("(*Capabilities)(nil).Runtime() = %+v, want zero", got)
	}

	if got := nilCaps.Filters(); got != nil {
		t.Fatalf("(*Capabilities)(nil).Filters() = %v, want nil", got)
	}

	if _, err := nilCaps.ResolveFilter([]string{textDocumentService}, "pdf", "", true); err == nil {
		t.Fatal("(*Capabilities)(nil).ResolveFilter succeeded, want error")
	}
}
