// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"strings"
	"testing"

	loconvert "github.com/chaunsin/go-libreoffice-convert"
)

func TestFiltersUsage(t *testing.T) {
	out := captureStderr(t, filtersUsage)
	for _, exp := range []string{
		"Usage:\n  lo-convert filters",
		"Aliases:\n  capabilities",
		"-h, --help",
		"List available import/export filters.",
		"Global flags such as -e/--endpoint and -t/--timeout must precede the",
	} {
		if !strings.Contains(out, exp) {
			t.Errorf("filtersUsage output missing %q, got:\n%s", exp, out)
		}
	}
}

func TestFiltersRejectsPositionalArguments(t *testing.T) {
	code := run([]string{"filters", "extra"})
	if code != exitUsage {
		t.Errorf("run(filters extra) = %d, want %d", code, exitUsage)
	}
}

func TestFilterFlags(t *testing.T) {
	cases := []struct {
		name string
		view loconvert.FilterView
		want string
	}{
		{"empty", loconvert.FilterView{}, ""},
		{"import only", loconvert.FilterView{Import: true}, "IMPORT"},
		{"export only", loconvert.FilterView{Export: true}, "EXPORT"},
		{"default only", loconvert.FilterView{Default: true}, "DEFAULT"},
		{"import and export", loconvert.FilterView{Import: true, Export: true}, "IMPORT,EXPORT"},
		{"all flags", loconvert.FilterView{Import: true, Export: true, Default: true}, "IMPORT,EXPORT,DEFAULT"},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := filterFlags(c.view); got != c.want {
				t.Errorf("filterFlags(%+v) = %q, want %q", c.view, got, c.want)
			}
		})
	}
}
