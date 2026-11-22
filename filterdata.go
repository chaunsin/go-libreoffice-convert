// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package loconvert

// Ptr returns a pointer to v. It is a convenience for setting optional fields on
// the typed export-option helpers, e.g. PDFExportOptions{Quality: Ptr(int32(90))}.
//
//go:fix inline
func Ptr[T any](v T) *T { return new(v) }

// PDFExportOptions is a typed helper for the common PDF export FilterData keys
// (filter/source/pdf/pdfexport.cxx, references/libreoffice/core commit
// 34554daa75201720d66f503661ab6a6ea558eb73). Only non-nil fields are emitted, so
// the zero value keeps LibreOffice defaults. Assign FilterData() to
// Request.FilterData.
//
// Quality (0-100) and MaxImageResolution (DPI) are UNO long; the flags are UNO
// boolean; PageRange is a string such as "1-3" or "1,3,5" (empty = all pages).
// For less common filters, set Request.FilterData directly with name→value pairs.
type PDFExportOptions struct {
	PageRange             *string
	Quality               *int32
	MaxImageResolution    *int32
	ExportBookmarks       *bool
	ExportNotesPages      *bool
	UseTaggedPDF          *bool
	ExportFormFields      *bool
	PDFUACompliance       *bool
	ReduceImageResolution *bool
	SinglePageSheets      *bool
	IsSkipEmptyPages      *bool
	ExportPlaceholders    *bool
}

// FilterData renders the set options as a Request.FilterData map. The value types
// match the UNO types the PDF filter reads, so no further conversion is needed.
func (o PDFExportOptions) FilterData() map[string]any {
	m := make(map[string]any)

	if o.PageRange != nil {
		m["PageRange"] = *o.PageRange
	}

	if o.Quality != nil {
		m["Quality"] = *o.Quality
	}

	if o.MaxImageResolution != nil {
		m["MaxImageResolution"] = *o.MaxImageResolution
	}

	if o.ExportBookmarks != nil {
		m["ExportBookmarks"] = *o.ExportBookmarks
	}

	if o.ExportNotesPages != nil {
		m["ExportNotesPages"] = *o.ExportNotesPages
	}

	if o.UseTaggedPDF != nil {
		m["UseTaggedPDF"] = *o.UseTaggedPDF
	}

	if o.ExportFormFields != nil {
		m["ExportFormFields"] = *o.ExportFormFields
	}

	if o.PDFUACompliance != nil {
		m["PDFUACompliance"] = *o.PDFUACompliance
	}

	if o.ReduceImageResolution != nil {
		m["ReduceImageResolution"] = *o.ReduceImageResolution
	}

	if o.SinglePageSheets != nil {
		m["SinglePageSheets"] = *o.SinglePageSheets
	}

	if o.IsSkipEmptyPages != nil {
		m["IsSkipEmptyPages"] = *o.IsSkipEmptyPages
	}

	if o.ExportPlaceholders != nil {
		m["ExportPlaceholders"] = *o.ExportPlaceholders
	}

	return m
}
