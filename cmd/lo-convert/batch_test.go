// Copyright (c) 2024-2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package main

import "testing"

func TestBatchDestination(t *testing.T) {
	cases := []struct {
		name   string
		source string
		outdir string
		format string
		want   string
	}{
		{"format extension", "/in/a.docx", "", "pdf", "/in/a.pdf"},
		{"format with dot", "/in/a.docx", "", ".pdf", "/in/a.pdf"},
		{"format padded", "/in/a.docx", "", " .PDF ", "/in/a.PDF"},
		{"outdir override", "/in/a.docx", "/out", "pdf", "/out/a.pdf"},
		{"filter-only strips ext", "/in/a.docx", "", "", "/in/a"},
		{"filter-only outdir", "/in/a.docx", "/out", "", "/out/a"},
		{"no source ext", "/in/a", "", "pdf", "/in/a.pdf"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := batchDestination(c.source, c.outdir, c.format); got != c.want {
				t.Errorf("batchDestination(%q, %q, %q) = %q, want %q", c.source, c.outdir, c.format, got, c.want)
			}
		})
	}
}
