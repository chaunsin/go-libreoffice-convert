// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"errors"
	"strings"
	"testing"
	"time"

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

func TestCmdFiltersHelp(t *testing.T) {
	if code := cmdFilters(t.Context(), []string{"--help"}, invalidConfig); code != exitOK {
		t.Errorf("cmdFilters(--help) = %d, want %d", code, exitOK)
	}
}

func TestCmdFiltersInvalidFlags(t *testing.T) {
	if code := cmdFilters(t.Context(), []string{"--invalid-flag"}, invalidConfig); code != exitUsage {
		t.Errorf("cmdFilters(--invalid-flag) = %d, want %d", code, exitUsage)
	}
}

func TestCmdFiltersConfigFailure(t *testing.T) {
	if code := cmdFilters(t.Context(), nil, invalidConfig); code != exitUsage {
		t.Errorf("cmdFilters(invalidConfig) = %d, want %d", code, exitUsage)
	}
}

func TestCmdFiltersSuccess(t *testing.T) {
	caps := &loconvert.Capabilities{
		ProductName: "LibreOffice",
		Version:     "26.8.0.0",
		Endpoint:    "127.0.0.1:2002",
		ConnectedAt: time.Now(),
		Filters: []loconvert.FilterView{
			{
				Name:            "writer_pdf_Export",
				UIName:          "PDF",
				DocumentService: "com.sun.star.text.TextDocument",
				Type:            "writer_pdf_Export",
				Export:          true,
				Extensions:      []string{"pdf"},
			},
		},
	}
	withMockConverter(t, &fakeConverterClient{caps: caps})

	code := cmdFilters(t.Context(), nil, invalidConfig)
	if code != exitOK {
		t.Errorf("cmdFilters success = %d, want %d", code, exitOK)
	}
}

func TestCmdFiltersCapabilitiesError(t *testing.T) {
	withMockConverter(t, &fakeConverterClient{capsErr: errors.New("cannot probe")})

	code := cmdFilters(t.Context(), nil, invalidConfig)
	if code != exitFailed {
		t.Errorf("cmdFilters capsErr = %d, want %d", code, exitFailed)
	}
}
