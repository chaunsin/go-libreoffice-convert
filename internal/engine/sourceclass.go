// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"slices"
	"strings"
)

// Document families shared by content-class hints and UNO service-name lists.
// They are deliberately coarse: only the three families with distinct PDF
// export filters matter for filter resolution.
const (
	familyText         = "text"
	familySpreadsheet  = "spreadsheet"
	familyPresentation = "presentation"
)

// UNO document service strings that identify a family in an authoritative
// getSupportedServiceNames reply (JODConverter's service-name mapping).
const (
	serviceTextDocument         = "com.sun.star.text.TextDocument"
	serviceGenericTextDocument  = "com.sun.star.text.GenericTextDocument"
	serviceSpreadsheetDocument  = "com.sun.star.sheet.SpreadsheetDocument"
	servicePresentationDocument = "com.sun.star.presentation.PresentationDocument"
)

// hintFamily maps a content-class hint to its document family. Only the hint's
// suffix carries class information ("odf:text", "ooxml:word", "ole:excel", ...).
// An empty or unrecognized hint yields "" so callers can skip consistency
// checks instead of rejecting a document they cannot classify.
func hintFamily(hint string) string {
	switch {
	case strings.HasSuffix(hint, ":text"), strings.HasSuffix(hint, ":word"):
		return familyText
	case strings.HasSuffix(hint, ":spreadsheet"), strings.HasSuffix(hint, ":excel"):
		return familySpreadsheet
	case strings.HasSuffix(hint, ":presentation"), strings.HasSuffix(hint, ":powerpoint"), strings.HasSuffix(hint, ":ppt"):
		return familyPresentation
	default:
		return ""
	}
}

// serviceFamily maps an authoritative UNO service-name list to the document
// family it describes. The specific TextDocument marker wins over the more
// generic GenericTextDocument marker (JODConverter precedence); an
// unrecognized list yields "" so a service set without a known document marker
// is not treated as a mismatch.
func serviceFamily(services []string) string {
	switch {
	case slices.Contains(services, serviceTextDocument), slices.Contains(services, serviceGenericTextDocument):
		return familyText
	case slices.Contains(services, serviceSpreadsheetDocument):
		return familySpreadsheet
	case slices.Contains(services, servicePresentationDocument):
		return familyPresentation
	default:
		return ""
	}
}
