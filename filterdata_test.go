// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package loconvert

import "testing"

func TestPtr(t *testing.T) {
	s := "hello"

	ps := Ptr(s)
	if ps == nil || *ps != s {
		t.Fatalf("Ptr(%q) = %v, want %q", s, ps, s)
	}

	i := int32(42)

	pi := Ptr(i)
	if pi == nil || *pi != i {
		t.Fatalf("Ptr(%d) = %v, want %d", i, pi, i)
	}

	b := true

	pb := Ptr(b)
	if pb == nil || *pb != b {
		t.Fatalf("Ptr(%v) = %v, want %v", b, pb, b)
	}
}

func TestPDFExportOptionsFilterData(t *testing.T) {
	if m := (PDFExportOptions{}).FilterData(); len(m) != 0 {
		t.Fatalf("zero PDFExportOptions = %v, want empty", m)
	}

	m := PDFExportOptions{
		PageRange:       Ptr("1-3"),
		Quality:         Ptr(int32(90)),
		ExportBookmarks: Ptr(true),
	}.FilterData()

	if m["PageRange"] != "1-3" || m["Quality"] != int32(90) || m["ExportBookmarks"] != true {
		t.Fatalf("FilterData = %v", m)
	}

	if len(m) != 3 {
		t.Fatalf("FilterData has %d keys, want 3", len(m))
	}
}
