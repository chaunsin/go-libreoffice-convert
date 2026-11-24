// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package engine

import "testing"

// TestServiceFamilyConsistency covers the two pure helpers behind the C7
// miss-time cache check: matching families keep the cached entry, known-but-
// differing families invalidate it, and unknowns disable the check entirely.
func TestServiceFamilyConsistency(t *testing.T) {
	const (
		text    = "com.sun.star.text.TextDocument"
		generic = "com.sun.star.text.GenericTextDocument"
		sheet   = "com.sun.star.sheet.SpreadsheetDocument"
		pres    = "com.sun.star.presentation.PresentationDocument"
	)

	cases := []struct {
		name        string
		hint        string
		services    []string
		wantHint    string
		wantService string
	}{
		{"odf text / text", "odf:text", []string{text}, familyText, familyText},
		{"ooxml word / generic text", "ooxml:word", []string{generic}, familyText, familyText},
		{"text wins over generic", "ole:word", []string{generic, text}, familyText, familyText},
		{"odf sheet / spreadsheet", "odf:spreadsheet", []string{sheet}, familySpreadsheet, familySpreadsheet},
		{"ooxml excel / spreadsheet", "ooxml:excel", []string{sheet}, familySpreadsheet, familySpreadsheet},
		{"odf presentation / presentation", "odf:presentation", []string{pres}, familyPresentation, familyPresentation},
		{"powerpoint hint / presentation", "ooxml:powerpoint", []string{pres}, familyPresentation, familyPresentation},
		{"text hint / sheet services mismatch", "odf:text", []string{sheet}, familyText, familySpreadsheet},
		{"sheet hint / presentation services mismatch", "ole:excel", []string{pres}, familySpreadsheet, familyPresentation},
		{"empty hint stays unknown", "", []string{text}, "", familyText},
		{"unrecognized hint stays unknown", "pdf", []string{text}, "", familyText},
		{"unrecognized services stay unknown", "odf:text", []string{"com.sun.star.foo.Bar"}, familyText, ""},
		{"empty services stay unknown", "odf:presentation", nil, familyPresentation, ""},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			hf := hintFamily(tc.hint)
			if hf != tc.wantHint {
				t.Errorf("hintFamily(%q) = %q, want %q", tc.hint, hf, tc.wantHint)
			}

			sf := serviceFamily(tc.services)
			if sf != tc.wantService {
				t.Errorf("serviceFamily(%v) = %q, want %q", tc.services, sf, tc.wantService)
			}

			wantInvalidate := tc.wantHint != "" && tc.wantService != "" && tc.wantHint != tc.wantService

			gotInvalidate := hf != "" && sf != "" && hf != sf
			if gotInvalidate != wantInvalidate {
				t.Errorf("invalidate for hint %q / services %v = %v, want %v",
					tc.hint, tc.services, gotInvalidate, wantInvalidate)
			}
		})
	}
}
