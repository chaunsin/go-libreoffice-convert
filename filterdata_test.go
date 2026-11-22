// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package loconvert

import "testing"

func TestPDFExportOptionsFilterData(t *testing.T) {
	if m := (PDFExportOptions{}).FilterData(); len(m) != 0 {
		t.Fatalf("zero PDFExportOptions = %v, want empty", m)
	}

	m := PDFExportOptions{
		PageRange:       new("1-3"),
		Quality:         new(int32(90)),
		ExportBookmarks: new(true),
	}.FilterData()

	if m["PageRange"] != "1-3" || m["Quality"] != int32(90) || m["ExportBookmarks"] != true {
		t.Fatalf("FilterData = %v", m)
	}

	if len(m) != 3 {
		t.Fatalf("FilterData has %d keys, want 3", len(m))
	}
}
