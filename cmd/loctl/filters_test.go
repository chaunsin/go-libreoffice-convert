// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	loconvert "github.com/chaunsin/go-libreoffice-convert"
)

func TestFiltersUsage(t *testing.T) {
	out := captureStderr(t, filtersUsage)
	for _, exp := range []string{
		"Usage:\n  loctl filters",
		"Aliases:\n  capabilities",
		"-n, --name",
		"-s, --service",
		"-x, --ext",
		"-i, --import",
		"-E, --export",
		"-d, --default",
		"-o, --output",
		"-h, --help",
		"table|json|csv",
		"List available import/export filters.",
		"loctl filters --service writer --export",
		"loctl filters -s writer -E",
		"loctl filters -n pdf -E",
		"loctl filters -x .html -s writer",
		"loctl filters -o json > filter.json",
		"loctl filters -o csv > filters.csv",
		"loctl filters -E -o json | jq -r '.[].Name'",
		"Global flags such as -e/--endpoint and -t/--timeout must precede the",
	} {
		if !strings.Contains(out, exp) {
			t.Errorf("filtersUsage output missing %q, got:\n%s", exp, out)
		}
	}

	globalOut := captureStderr(t, usage)
	if !strings.Contains(globalOut, "filters  [flags]") {
		t.Errorf("global usage missing updated filters line, got:\n%s", globalOut)
	}
}

func TestFiltersRejectsPositionalArguments(t *testing.T) {
	_, stderr, code := captureBoth(t, func() int {
		return run([]string{"filters", "extra"})
	})
	if code != exitUsage {
		t.Errorf("run(filters extra) = %d, want %d", code, exitUsage)
	}

	if !strings.Contains(stderr, "loctl: filters accepts no arguments, got \"extra\"") {
		t.Errorf("stderr missing positional error, got:\n%s", stderr)
	}

	if !strings.Contains(stderr, "Usage:\n  loctl filters") {
		t.Errorf("stderr missing filtersUsage, got:\n%s", stderr)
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
	calls := withCountingConverter(t, &filtersMockConverter{fakeConverterClient: &fakeConverterClient{}})

	for _, args := range [][]string{
		{"--help"},
		{"-h"},
	} {
		stdout, stderr, code := captureBoth(t, func() int {
			return cmdFilters(t.Context(), args, invalidConfig)
		})
		if code != exitOK {
			t.Errorf("cmdFilters(%v) = %d, want %d", args, code, exitOK)
		}

		if stdout != "" {
			t.Errorf("cmdFilters(%v) stdout = %q, want empty", args, stdout)
		}

		if !strings.Contains(stderr, "Usage:\n  loctl filters") {
			t.Errorf("cmdFilters(%v) stderr missing usage, got:\n%s", args, stderr)
		}
	}

	for _, runArgs := range [][]string{
		{"help", "filters"},
		{"help", "capabilities"},
		{"capabilities", "-h"},
	} {
		stdout, stderr, code := captureBoth(t, func() int {
			return run(runArgs)
		})
		if code != exitOK {
			t.Errorf("run(%v) = %d, want %d", runArgs, code, exitOK)
		}

		if stdout != "" {
			t.Errorf("run(%v) stdout = %q, want empty", runArgs, stdout)
		}

		if !strings.Contains(stderr, "Usage:\n  loctl filters") {
			t.Errorf("run(%v) stderr missing usage, got:\n%s", runArgs, stderr)
		}
	}

	if *calls != 0 {
		t.Errorf("help paths called newConverter %d times, want 0", *calls)
	}
}

func TestCmdFiltersInvalidFlags(t *testing.T) {
	_, stderr, code := captureBoth(t, func() int {
		return cmdFilters(t.Context(), []string{"--invalid-flag"}, invalidConfig)
	})
	if code != exitUsage {
		t.Errorf("cmdFilters(--invalid-flag) = %d, want %d", code, exitUsage)
	}

	if !strings.Contains(stderr, "loctl: flag provided but not defined: -invalid-flag") {
		t.Errorf("stderr = %q, want undefined flag error", stderr)
	}
}

func TestCmdFiltersConfigFailure(t *testing.T) {
	stdout, stderr, code := captureBoth(t, func() int {
		return cmdFilters(t.Context(), nil, invalidConfig)
	})
	if code != exitUsage {
		t.Errorf("cmdFilters(invalidConfig) = %d, want %d", code, exitUsage)
	}

	if stdout != "" {
		t.Errorf("stdout = %q, want empty", stdout)
	}

	if !strings.Contains(stderr, "loctl: configuration error:") {
		t.Errorf("stderr = %q, want configuration error", stderr)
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
	mock := &filtersMockConverter{fakeConverterClient: &fakeConverterClient{caps: caps}}
	withMockConverter(t, mock)

	stdout, stderr, code := captureBoth(t, func() int {
		return cmdFilters(t.Context(), nil, invalidConfig)
	})
	if code != exitOK {
		t.Errorf("cmdFilters success = %d, want %d", code, exitOK)
	}

	if strings.Contains(stdout, "runtime:") {
		t.Errorf("stdout must not contain runtime preamble, got:\n%s", stdout)
	}

	if !strings.Contains(stdout, "writer_pdf_Export") || !strings.Contains(stdout, "Name  ") {
		t.Errorf("stdout missing aligned table output, got:\n%s", stdout)
	}

	wantStderr := fmt.Sprintf("loctl: filters: runtime %s %s (endpoint %s), matched %d/%d filters, format %s\n%s\n",
		caps.ProductName, caps.Version, caps.Endpoint, len(caps.Filters), len(caps.Filters), filterOutputTable, filterRedirectNote)
	if stderr != wantStderr {
		t.Errorf("stderr = %q, want %q", stderr, wantStderr)
	}

	if mock.capsCalls != 1 || mock.closeCalls != 1 {
		t.Errorf("capsCalls=%d closeCalls=%d, want 1 and 1", mock.capsCalls, mock.closeCalls)
	}
}

func TestCmdFiltersCapabilitiesError(t *testing.T) {
	mock := &filtersMockConverter{fakeConverterClient: &fakeConverterClient{capsErr: errors.New("cannot probe")}}
	withMockConverter(t, mock)

	stdout, stderr, code := captureBoth(t, func() int {
		return cmdFilters(t.Context(), nil, invalidConfig)
	})
	if code != exitFailed {
		t.Errorf("cmdFilters capsErr = %d, want %d", code, exitFailed)
	}

	if stdout != "" {
		t.Errorf("stdout = %q, want empty", stdout)
	}

	if !strings.Contains(stderr, "loctl: filters: cannot probe") {
		t.Errorf("stderr = %q, want capabilities error", stderr)
	}

	if mock.closeCalls != 1 {
		t.Errorf("closeCalls = %d, want 1", mock.closeCalls)
	}
}

func TestCmdFiltersNilCapabilitiesSnapshot(t *testing.T) {
	mock := &filtersMockConverter{fakeConverterClient: &fakeConverterClient{}}
	withMockConverter(t, mock)

	stdout, stderr, code := captureBoth(t, func() int {
		return cmdFilters(t.Context(), nil, invalidConfig)
	})
	if code != exitFailed {
		t.Errorf("cmdFilters nil caps = %d, want %d", code, exitFailed)
	}

	if stdout != "" {
		t.Errorf("stdout = %q, want empty", stdout)
	}

	if !strings.Contains(stderr, "loctl: filters: empty capabilities snapshot") {
		t.Errorf("stderr = %q, want empty capabilities error", stderr)
	}

	if mock.closeCalls != 1 {
		t.Errorf("closeCalls = %d, want 1", mock.closeCalls)
	}
}

func TestCmdFiltersCloseErrorOnSuccessExitsZero(t *testing.T) {
	caps := sampleFilterCapabilities()
	mock := &filtersMockConverter{fakeConverterClient: &fakeConverterClient{
		caps:     caps,
		closeErr: errors.New("close warning"),
	}}
	withMockConverter(t, mock)

	stdout, stderr, code := captureBoth(t, func() int {
		return cmdFilters(t.Context(), []string{"-o", "json"}, invalidConfig)
	})
	if code != exitOK {
		t.Errorf("cmdFilters close error on success = %d, want %d", code, exitOK)
	}

	if stdout == "" {
		t.Errorf("stdout unexpectedly empty")
	}

	if !strings.Contains(stderr, "matched 8/8 filters, format json") || !strings.Contains(stderr, "loctl: close warning") {
		t.Errorf("stderr = %q, want both matched summary and close warning", stderr)
	}

	if mock.closeCalls != 1 {
		t.Errorf("closeCalls = %d, want 1", mock.closeCalls)
	}
}

func TestParseFilterArgs(t *testing.T) {
	cases := []struct {
		name       string
		args       []string
		wantQuery  filterQuery
		wantStatus int
		wantOK     bool
		wantStderr string
	}{
		{
			name:       "defaults",
			args:       nil,
			wantQuery:  filterQuery{output: filterOutputTable},
			wantStatus: exitOK,
			wantOK:     true,
		},
		{
			name:       "short name deduplicates repeated terms",
			args:       []string{"-n", " PDF , pdf , ooxml "},
			wantQuery:  filterQuery{name: []string{"pdf", "ooxml"}, output: filterOutputTable},
			wantStatus: exitOK,
			wantOK:     true,
		},
		{
			name:       "long name",
			args:       []string{"--name", " PDF , ooxml "},
			wantQuery:  filterQuery{name: []string{"pdf", "ooxml"}, output: filterOutputTable},
			wantStatus: exitOK,
			wantOK:     true,
		},
		{
			name:       "short service",
			args:       []string{"-s", "Writer,CALC"},
			wantQuery:  filterQuery{service: []string{"writer", "calc"}, output: filterOutputTable},
			wantStatus: exitOK,
			wantOK:     true,
		},
		{
			name:       "long service",
			args:       []string{"--service", "Writer,CALC"},
			wantQuery:  filterQuery{service: []string{"writer", "calc"}, output: filterOutputTable},
			wantStatus: exitOK,
			wantOK:     true,
		},
		{
			name:       "ext normalization and empty segments",
			args:       []string{"-x", "pdf, , .., .HTML, ...docx"},
			wantQuery:  filterQuery{ext: []string{"pdf", "html", "docx"}, output: filterOutputTable},
			wantStatus: exitOK,
			wantOK:     true,
		},
		{
			name:       "long ext normalization",
			args:       []string{"--ext", "pdf, , .., .HTML, ...docx"},
			wantQuery:  filterQuery{ext: []string{"pdf", "html", "docx"}, output: filterOutputTable},
			wantStatus: exitOK,
			wantOK:     true,
		},
		{
			name:       "short bool flags enabled",
			args:       []string{"-i", "-E", "-d"},
			wantQuery:  filterQuery{importOnly: true, exportOnly: true, defaultOnly: true, output: filterOutputTable},
			wantStatus: exitOK,
			wantOK:     true,
		},
		{
			name:       "long bool flags enabled",
			args:       []string{"--import", "--export", "--default"},
			wantQuery:  filterQuery{importOnly: true, exportOnly: true, defaultOnly: true, output: filterOutputTable},
			wantStatus: exitOK,
			wantOK:     true,
		},
		{
			name:       "bool flags explicitly false",
			args:       []string{"-i=false", "-E=false", "-d=false"},
			wantQuery:  filterQuery{output: filterOutputTable},
			wantStatus: exitOK,
			wantOK:     true,
		},
		{
			name:       "repeat flag last wins",
			args:       []string{"--service", "calc", "-s", "writer", "-E", "--export=false"},
			wantQuery:  filterQuery{service: []string{"writer"}, exportOnly: false, output: filterOutputTable},
			wantStatus: exitOK,
			wantOK:     true,
		},
		{
			name:       "output case and spaces",
			args:       []string{"-o", " CSV "},
			wantQuery:  filterQuery{output: filterOutputCSV, outputExplicit: true},
			wantStatus: exitOK,
			wantOK:     true,
		},
		{
			name:       "long output json uppercase",
			args:       []string{"--output", "JSON"},
			wantQuery:  filterQuery{output: filterOutputJSON, outputExplicit: true},
			wantStatus: exitOK,
			wantOK:     true,
		},
		{
			name:       "explicit default table marks outputExplicit",
			args:       []string{"-o", "table"},
			wantQuery:  filterQuery{output: filterOutputTable, outputExplicit: true},
			wantStatus: exitOK,
			wantOK:     true,
		},
		{
			name:       "string flag consumes hyphen token",
			args:       []string{"-n", "--export"},
			wantQuery:  filterQuery{name: []string{"--export"}, exportOnly: false, output: filterOutputTable},
			wantStatus: exitOK,
			wantOK:     true,
		},
		{
			name:       "invalid output yaml",
			args:       []string{"-o", "yaml"},
			wantStatus: exitUsage,
			wantOK:     false,
			wantStderr: `loctl: filters: invalid --output "yaml" (want table, json, or csv)`,
		},
		{
			name:       "invalid output empty",
			args:       []string{"-o", ""},
			wantStatus: exitUsage,
			wantOK:     false,
			wantStderr: `loctl: filters: invalid --output "" (want table, json, or csv)`,
		},
		{
			name:       "invalid output whitespace",
			args:       []string{"--output", " "},
			wantStatus: exitUsage,
			wantOK:     false,
			wantStderr: `loctl: filters: invalid --output " " (want table, json, or csv)`,
		},
		{
			name:       "removed plain output rejected",
			args:       []string{"-o", "plain"},
			wantStatus: exitUsage,
			wantOK:     false,
			wantStderr: `loctl: filters: invalid --output "plain" (want table, json, or csv)`,
		},
		{
			name:       "explicit empty name long",
			args:       []string{"--name", ""},
			wantStatus: exitUsage,
			wantOK:     false,
			wantStderr: "loctl: filters: --name value must not be empty",
		},
		{
			name:       "explicit empty name short uses canonical long name",
			args:       []string{"-n", " , "},
			wantStatus: exitUsage,
			wantOK:     false,
			wantStderr: "loctl: filters: --name value must not be empty",
		},
		{
			name:       "repeat name last wins empty",
			args:       []string{"-n", "pdf", "--name", ""},
			wantStatus: exitUsage,
			wantOK:     false,
			wantStderr: "loctl: filters: --name value must not be empty",
		},
		{
			name:       "explicit empty service",
			args:       []string{"--service", " "},
			wantStatus: exitUsage,
			wantOK:     false,
			wantStderr: "loctl: filters: --service value must not be empty",
		},
		{
			name:       "explicit empty service short",
			args:       []string{"-s", ","},
			wantStatus: exitUsage,
			wantOK:     false,
			wantStderr: "loctl: filters: --service value must not be empty",
		},
		{
			name:       "explicit empty ext comma",
			args:       []string{"--ext", ","},
			wantStatus: exitUsage,
			wantOK:     false,
			wantStderr: "loctl: filters: --ext value must not be empty",
		},
		{
			name:       "explicit empty ext dots",
			args:       []string{"-x", " , . , .. "},
			wantStatus: exitUsage,
			wantOK:     false,
			wantStderr: "loctl: filters: --ext value must not be empty",
		},
		{
			name:       "positional argument",
			args:       []string{"extra"},
			wantStatus: exitUsage,
			wantOK:     false,
			wantStderr: `loctl: filters accepts no arguments, got "extra"`,
		},
		{
			name:       "positional after double dash",
			args:       []string{"--", "-weird"},
			wantStatus: exitUsage,
			wantOK:     false,
			wantStderr: `loctl: filters accepts no arguments, got "-weird"`,
		},
		{
			name:       "bool followed by bare word is positional",
			args:       []string{"--export", "yes"},
			wantStatus: exitUsage,
			wantOK:     false,
			wantStderr: `loctl: filters accepts no arguments, got "yes"`,
		},
		{
			name:       "positional before flags stops parsing",
			args:       []string{"extra", "-o", "yaml"},
			wantStatus: exitUsage,
			wantOK:     false,
			wantStderr: `loctl: filters accepts no arguments, got "extra"`,
		},
		{
			name:       "positional before help still exits usage",
			args:       []string{"extra", "--help"},
			wantStatus: exitUsage,
			wantOK:     false,
			wantStderr: `loctl: filters accepts no arguments, got "extra"`,
		},
		{
			name:       "missing flag value",
			args:       []string{"-n"},
			wantStatus: exitUsage,
			wantOK:     false,
			wantStderr: "loctl: flag needs an argument: -n",
		},
		{
			name:       "invalid bool value",
			args:       []string{"--export=abc"},
			wantStatus: exitUsage,
			wantOK:     false,
			wantStderr: "loctl: invalid boolean value",
		},
		{
			name:       "help returns exitOK and stops",
			args:       []string{"-h"},
			wantStatus: exitOK,
			wantOK:     false,
			wantStderr: "Usage:\n  loctl filters",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var (
				got    filterQuery
				status int
				ok     bool
			)

			stderr := captureStderr(t, func() {
				got, status, ok = parseFilterArgs(tc.args)
			})
			if status != tc.wantStatus || ok != tc.wantOK {
				t.Fatalf("parseFilterArgs(%v) = (status=%d, ok=%v), want (%d, %v); stderr:\n%s",
					tc.args, status, ok, tc.wantStatus, tc.wantOK, stderr)
			}

			if tc.wantOK && !reflect.DeepEqual(got, tc.wantQuery) {
				t.Errorf("parseFilterArgs(%v) query = %+v, want %+v", tc.args, got, tc.wantQuery)
			}

			if tc.wantStderr != "" && !strings.Contains(stderr, tc.wantStderr) {
				t.Errorf("parseFilterArgs(%v) stderr = %q, want substring %q", tc.args, stderr, tc.wantStderr)
			}
		})
	}
}

func TestCmdFiltersPreValidationAndGlobalFlags(t *testing.T) {
	mock := &filtersMockConverter{fakeConverterClient: &fakeConverterClient{caps: sampleFilterCapabilities()}}
	calls := withCountingConverter(t, mock)

	cases := []struct {
		name       string
		args       []string
		wantSubstr []string
	}{
		{"invalid output yaml", []string{"-o", "yaml"}, []string{"invalid --output"}},
		{"invalid output empty", []string{"-o", ""}, []string{"invalid --output"}},
		{"empty name", []string{"--name", ""}, []string{"--name value must not be empty"}},
		{"empty service", []string{"--service", " "}, []string{"--service value must not be empty"}},
		{"empty ext dot", []string{"-x", "."}, []string{"--ext value must not be empty"}},
		{"positional extra", []string{"extra"}, []string{"accepts no arguments"}},
		{"unknown flag", []string{"--no-such-flag"}, []string{"flag provided but not defined"}},
		{"global -e rejected after subcommand", []string{"-e", "127.0.0.1:2002"}, []string{"flag provided but not defined", "-e"}},
		{"global -t rejected after subcommand", []string{"-t", "5s"}, []string{"flag provided but not defined", "-t"}},
		{"global -v rejected after subcommand", []string{"-v"}, []string{"flag provided but not defined", "-v"}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stdout, stderr, code := captureBoth(t, func() int {
				return cmdFilters(t.Context(), tc.args, invalidConfig)
			})
			if code != exitUsage {
				t.Errorf("cmdFilters(%v) = %d, want %d", tc.args, code, exitUsage)
			}

			if stdout != "" {
				t.Errorf("cmdFilters(%v) stdout = %q, want empty", tc.args, stdout)
			}

			for _, sub := range tc.wantSubstr {
				if !strings.Contains(stderr, sub) {
					t.Errorf("cmdFilters(%v) stderr missing %q, got:\n%s", tc.args, sub, stderr)
				}
			}
		})
	}

	if *calls != 0 {
		t.Errorf("newConverter called %d times on invalid args, want 0", *calls)
	}
}

func TestFilterViews(t *testing.T) {
	all := sampleFilterCapabilities().Filters
	extraBogusWriter := append(slices.Clone(all), loconvert.FilterView{
		Name:            "custom_writer_filter",
		UIName:          "Custom Writer",
		DocumentService: "com.example.CustomWriterDocument",
		Type:            "custom_pdf_type",
		Export:          true,
		Extensions:      []string{"custom"},
	})

	cases := []struct {
		name      string
		input     []loconvert.FilterView
		query     filterQuery
		wantNames []string
	}{
		{
			name:      "no filters returns all in order",
			input:     all,
			query:     filterQuery{},
			wantNames: []string{"writer_pdf_Export", "MS Word 2007 XML", "HTML (StarWriter)", "calc_pdf_Export", "Calc MS Excel 2007 XML", "impress_pdf_Export", "draw_svg_Export", "chart8"},
		},
		{
			name:      "name matches Name-only and UIName-only case-insensitively with OR",
			input:     all,
			query:     filterQuery{name: []string{"portable", "starwriter"}},
			wantNames: []string{"writer_pdf_Export", "HTML (StarWriter)"},
		},
		{
			name:      "service alias writer matches exact TextDocument only",
			input:     extraBogusWriter,
			query:     filterQuery{service: []string{"writer"}},
			wantNames: []string{"writer_pdf_Export", "MS Word 2007 XML", "HTML (StarWriter)"},
		},
		{
			name:      "service alias calc",
			input:     all,
			query:     filterQuery{service: []string{"calc"}},
			wantNames: []string{"calc_pdf_Export", "Calc MS Excel 2007 XML"},
		},
		{
			name:      "service alias sheet",
			input:     all,
			query:     filterQuery{service: []string{"sheet"}},
			wantNames: []string{"calc_pdf_Export", "Calc MS Excel 2007 XML"},
		},
		{
			name:      "service alias impress",
			input:     all,
			query:     filterQuery{service: []string{"impress"}},
			wantNames: []string{"impress_pdf_Export"},
		},
		{
			name:      "service alias draw",
			input:     all,
			query:     filterQuery{service: []string{"draw"}},
			wantNames: []string{"draw_svg_Export"},
		},
		{
			name:      "service full UNO name",
			input:     all,
			query:     filterQuery{service: []string{"com.sun.star.text.textdocument"}},
			wantNames: []string{"writer_pdf_Export", "MS Word 2007 XML", "HTML (StarWriter)"},
		},
		{
			name:      "service substring fallback spreadsheet and chart",
			input:     all,
			query:     filterQuery{service: []string{"spreadsheet", "chart"}},
			wantNames: []string{"calc_pdf_Export", "Calc MS Excel 2007 XML", "chart8"},
		},
		{
			name:      "service substring fallback text",
			input:     all,
			query:     filterQuery{service: []string{"text"}},
			wantNames: []string{"writer_pdf_Export", "MS Word 2007 XML", "HTML (StarWriter)"},
		},
		{
			name:      "ext matches Extensions normalized",
			input:     all,
			query:     filterQuery{ext: []string{"docx"}},
			wantNames: []string{"MS Word 2007 XML"},
		},
		{
			name:      "ext matches exact Type and Extensions but not Type substring",
			input:     extraBogusWriter,
			query:     filterQuery{ext: []string{"pdf"}},
			wantNames: []string{"writer_pdf_Export", "calc_pdf_Export", "impress_pdf_Export"},
		},
		{
			name:      "import only",
			input:     all,
			query:     filterQuery{importOnly: true},
			wantNames: []string{"MS Word 2007 XML", "HTML (StarWriter)", "Calc MS Excel 2007 XML", "draw_svg_Export"},
		},
		{
			name:      "export only excludes zero-flag chart8",
			input:     all,
			query:     filterQuery{exportOnly: true},
			wantNames: []string{"writer_pdf_Export", "MS Word 2007 XML", "HTML (StarWriter)", "calc_pdf_Export", "Calc MS Excel 2007 XML", "impress_pdf_Export", "draw_svg_Export"},
		},
		{
			name:      "default only",
			input:     all,
			query:     filterQuery{defaultOnly: true},
			wantNames: []string{"MS Word 2007 XML", "Calc MS Excel 2007 XML"},
		},
		{
			name:      "import and export AND",
			input:     all,
			query:     filterQuery{importOnly: true, exportOnly: true},
			wantNames: []string{"MS Word 2007 XML", "HTML (StarWriter)", "Calc MS Excel 2007 XML", "draw_svg_Export"},
		},
		{
			name:      "cross-dimension AND with within-dimension OR",
			input:     all,
			query:     filterQuery{service: []string{"writer", "calc"}, ext: []string{"pdf"}, exportOnly: true},
			wantNames: []string{"writer_pdf_Export", "calc_pdf_Export"},
		},
		{
			name:      "zero matches",
			input:     all,
			query:     filterQuery{name: []string{"no_such_zzz"}},
			wantNames: nil,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := filterViews(tc.input, tc.query)

			gotNames := make([]string, 0, len(got))
			for _, f := range got {
				gotNames = append(gotNames, f.Name)
			}

			if len(gotNames) == 0 && len(tc.wantNames) == 0 {
				return
			}

			if !slices.Equal(gotNames, tc.wantNames) {
				t.Errorf("filterViews() names = %v, want %v", gotNames, tc.wantNames)
			}
		})
	}
}

func TestFilterViewsSnapshotImmutabilityAndOrder(t *testing.T) {
	reversed := []loconvert.FilterView{
		{Name: "z_last", UIName: "Z", DocumentService: "com.sun.star.text.TextDocument", Export: true, Extensions: []string{"z", "zz"}},
		{Name: "a_first", UIName: "A", DocumentService: "com.sun.star.text.TextDocument", Export: true, Extensions: []string{"a"}},
	}

	snapshot := make([]loconvert.FilterView, len(reversed))
	for i, f := range reversed {
		f.Extensions = slices.Clone(f.Extensions)
		snapshot[i] = f
	}

	q := filterQuery{service: []string{"writer"}, exportOnly: true}
	first := filterViews(reversed, q)
	second := filterViews(reversed, q)

	if len(first) != 2 || first[0].Name != "z_last" || first[1].Name != "a_first" {
		t.Fatalf("order changed: %+v", first)
	}

	if !reflect.DeepEqual(reversed, snapshot) {
		t.Errorf("input snapshot mutated: got %+v, want %+v", reversed, snapshot)
	}

	var buf1, buf2 bytes.Buffer
	if err := renderFilters(filterOutputJSON, &buf1, first); err != nil {
		t.Fatalf("first renderFilters(json): %v", err)
	}

	if err := renderFilters(filterOutputJSON, &buf2, second); err != nil {
		t.Fatalf("second renderFilters(json): %v", err)
	}

	if !bytes.Equal(buf1.Bytes(), buf2.Bytes()) {
		t.Errorf("repeated renders differ:\n%s\nvs\n%s", buf1.String(), buf2.String())
	}
}

func TestRenderFormats(t *testing.T) {
	rows := []loconvert.FilterView{
		{
			Name:            "writer_pdf_Export",
			UIName:          "PDF - Portable",
			DocumentService: "com.sun.star.text.TextDocument",
			Type:            "writer_pdf_Export",
			Export:          true,
			Default:         true,
			Extensions:      []string{"pdf"},
		},
		{
			Name:            "calc_pdf_Export",
			UIName:          "PDF & Print",
			DocumentService: "com.sun.star.sheet.SpreadsheetDocument",
			Type:            "pdf",
			Export:          true,
			Extensions:      nil,
		},
		{
			Name:            "HTML (StarWriter)",
			UIName:          "HTML",
			DocumentService: "com.sun.star.text.TextDocument",
			Type:            "generic_HTML",
			Import:          true,
			Export:          true,
			Extensions:      []string{"html", "htm"},
		},
	}

	t.Run("table aligned and no preamble", func(t *testing.T) {
		var buf bytes.Buffer
		if err := renderFilters(filterOutputTable, &buf, rows); err != nil {
			t.Fatalf("renderFilters(table): %v", err)
		}

		out := buf.String()
		if strings.Contains(out, "runtime:") {
			t.Errorf("table output contains runtime preamble:\n%s", out)
		}

		lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
		if len(lines) != len(rows)+1 {
			t.Fatalf("table line count = %d, want %d:\n%s", len(lines), len(rows)+1, out)
		}

		if strings.Contains(lines[0], "\t") {
			t.Errorf("table header still contains raw tab: %q", lines[0])
		}

		colOffsets := make([]int, len(filterTextHeader))
		for i, col := range filterTextHeader {
			idx := strings.Index(lines[0], col)
			if idx < 0 {
				t.Fatalf("table header missing %q: %q", col, lines[0])
			}

			if i > 0 && (idx < colOffsets[i-1]+2 || lines[0][idx-2:idx] != "  ") {
				t.Errorf("table header column %q lacks >=2 space separator: %q", col, lines[0])
			}

			colOffsets[i] = idx
		}

		for rowIdx, f := range rows {
			line := lines[rowIdx+1]
			if strings.Contains(line, "\t") {
				t.Errorf("table row %d still contains raw tab: %q", rowIdx, line)
			}

			cells := filterRow(f)
			for colIdx, cell := range cells {
				offset := colOffsets[colIdx]
				if offset > len(line) {
					t.Errorf("table row %d too short for col %d (%q): %q", rowIdx, colIdx, cell, line)
					continue
				}

				if colIdx > 0 && line[offset-2:offset] != "  " {
					t.Errorf("table row %d col %d lacks >=2 space padding: %q", rowIdx, colIdx, line)
				}

				if !strings.HasPrefix(line[offset:], cell) {
					t.Errorf("table row %d col %d misaligned: got %q at offset %d, want prefix %q",
						rowIdx, colIdx, line[offset:], offset, cell)
				}
			}
		}
	})

	t.Run("csv header and row cells match filterRow", func(t *testing.T) {
		var csvBuf bytes.Buffer
		if err := renderFilters(filterOutputCSV, &csvBuf, rows); err != nil {
			t.Fatalf("renderFilters(csv): %v", err)
		}

		records, err := csv.NewReader(strings.NewReader(csvBuf.String())).ReadAll()
		if err != nil {
			t.Fatalf("csv.ReadAll: %v", err)
		}

		if len(records) != len(rows)+1 {
			t.Fatalf("csv record count = %d, want %d", len(records), len(rows)+1)
		}

		if !slices.Equal(records[0], filterTextHeader) {
			t.Errorf("csv header = %v, want %v", records[0], filterTextHeader)
		}

		for i, f := range rows {
			if want := filterRow(f); !slices.Equal(records[i+1], want) {
				t.Errorf("csv row %d = %v, want %v", i, records[i+1], want)
			}
		}
	})

	t.Run("json PascalCase no HTML escaping and non-nil Extensions", func(t *testing.T) {
		var buf bytes.Buffer
		if err := renderFilters(filterOutputJSON, &buf, rows); err != nil {
			t.Fatalf("renderFilters(json): %v", err)
		}

		out := buf.String()
		if !strings.HasSuffix(out, "\n") {
			t.Errorf("json missing trailing newline: %q", out)
		}

		if !strings.Contains(out, `"UIName": "PDF & Print"`) {
			t.Errorf("json escaped ampersand or wrong UIName:\n%s", out)
		}

		if strings.Contains(out, `"Extensions": null`) {
			t.Errorf("json serialized nil Extensions as null:\n%s", out)
		}

		if !strings.Contains(out, `"Extensions": []`) {
			t.Errorf("json missing empty array for nil Extensions:\n%s", out)
		}

		var decoded []filterJSONItem
		if err := json.Unmarshal(buf.Bytes(), &decoded); err != nil {
			t.Fatalf("json.Unmarshal: %v", err)
		}

		if len(decoded) != len(rows) {
			t.Fatalf("decoded len = %d, want %d", len(decoded), len(rows))
		}

		if decoded[1].Extensions == nil || len(decoded[1].Extensions) != 0 {
			t.Errorf("decoded[1].Extensions = %#v, want empty non-nil slice", decoded[1].Extensions)
		}
	})

	t.Run("csv and json RFC 4180 special characters round-trip", func(t *testing.T) {
		special := []loconvert.FilterView{
			{
				Name:            "special_filter",
				UIName:          `PDF, "Portable" & Format`,
				DocumentService: "com.sun.star.text.TextDocument",
				Type:            "pdf",
				Export:          true,
				Default:         true,
				Extensions:      []string{"doc", "docx"},
			},
			{
				Name:            "multiline_filter",
				UIName:          "Line1\nLine2",
				DocumentService: "com.sun.star.text.TextDocument",
				Type:            "txt",
				Import:          true,
				Extensions:      []string{"txt"},
			},
		}

		var csvBuf, jsonBuf bytes.Buffer
		if err := renderFilters(filterOutputCSV, &csvBuf, special); err != nil {
			t.Fatalf("renderFilters(csv) special: %v", err)
		}

		records, err := csv.NewReader(strings.NewReader(csvBuf.String())).ReadAll()
		if err != nil {
			t.Fatalf("csv.ReadAll special: %v\nraw:\n%s", err, csvBuf.String())
		}

		if len(records) != 3 {
			t.Fatalf("csv special record count = %d, want 3", len(records))
		}

		if records[1][1] != special[0].UIName || records[1][4] != "EXPORT,DEFAULT" || records[1][5] != "doc,docx" {
			t.Errorf("csv row 1 = %#v", records[1])
		}

		if records[2][1] != special[1].UIName {
			t.Errorf("csv row 2 UIName = %q, want %q", records[2][1], special[1].UIName)
		}

		if err := renderFilters(filterOutputJSON, &jsonBuf, special); err != nil {
			t.Fatalf("renderFilters(json) special: %v", err)
		}

		var decoded []filterJSONItem
		if err := json.Unmarshal(jsonBuf.Bytes(), &decoded); err != nil {
			t.Fatalf("json.Unmarshal special: %v", err)
		}

		if decoded[0].UIName != special[0].UIName || decoded[1].UIName != special[1].UIName {
			t.Errorf("json special UIName mismatch: %+v", decoded)
		}
	})

	t.Run("zero matches across all formats", func(t *testing.T) {
		var tableBuf, csvBuf, jsonBuf bytes.Buffer
		if err := renderFilters(filterOutputTable, &tableBuf, nil); err != nil {
			t.Fatalf("table empty: %v", err)
		}

		if strings.TrimSpace(tableBuf.String()) == "" || strings.Count(tableBuf.String(), "\n") != 1 {
			t.Errorf("table empty = %q, want single header line", tableBuf.String())
		}

		if err := renderFilters(filterOutputCSV, &csvBuf, nil); err != nil {
			t.Fatalf("csv empty: %v", err)
		}

		if want := "Name,UIName,Service,Type,Flags,Extensions\n"; csvBuf.String() != want {
			t.Errorf("csv empty = %q, want %q", csvBuf.String(), want)
		}

		if err := renderFilters(filterOutputJSON, &jsonBuf, nil); err != nil {
			t.Fatalf("json empty: %v", err)
		}

		if jsonBuf.String() != "[]\n" {
			t.Errorf("json empty = %q, want %q", jsonBuf.String(), "[]\n")
		}
	})

	t.Run("renderFilters unknown format default branch", func(t *testing.T) {
		for _, format := range []string{"yaml", "plain"} {
			var buf bytes.Buffer

			err := renderFilters(format, &buf, rows)
			if err == nil {
				t.Fatalf("renderFilters(%s) = nil, want error", format)
			}

			if buf.Len() != 0 {
				t.Errorf("renderFilters(%s) wrote %d bytes, want 0", format, buf.Len())
			}
		}
	})
}

func TestRenderAndWriteErrors(t *testing.T) {
	smallRows := []loconvert.FilterView{
		{
			Name:            "writer_pdf_Export",
			UIName:          "PDF",
			DocumentService: "com.sun.star.text.TextDocument",
			Type:            "writer_pdf_Export",
			Export:          true,
			Extensions:      []string{"pdf"},
		},
		{
			Name:            "calc_pdf_Export",
			UIName:          "Calc PDF",
			DocumentService: "com.sun.star.sheet.SpreadsheetDocument",
			Type:            "pdf",
			Export:          true,
			Extensions:      []string{"pdf"},
		},
	}

	t.Run("csv flush error directly with payload under 4096 bytes", func(t *testing.T) {
		var ref bytes.Buffer
		if err := renderFilters(filterOutputCSV, &ref, smallRows); err != nil {
			t.Fatalf("reference renderFilters(csv): %v", err)
		}

		if ref.Len() >= 4096 {
			t.Fatalf("reference CSV length = %d, must be < 4096 so Flush exercises cw.Error", ref.Len())
		}

		err := renderFilters(filterOutputCSV, errWriter{err: syscall.ENOSPC}, smallRows)
		if !errors.Is(err, syscall.ENOSPC) {
			t.Errorf("renderFilters(csv) flush err = %v, want ENOSPC", err)
		}
	})

	t.Run("csv early write error with payload over 4096 bytes", func(t *testing.T) {
		largeRows := []loconvert.FilterView{
			{Name: "large", UIName: strings.Repeat("x", 5000)},
		}

		err := renderFilters(filterOutputCSV, errWriter{err: syscall.ENOSPC}, largeRows)
		if !errors.Is(err, syscall.ENOSPC) {
			t.Errorf("renderFilters(csv) large row err = %v, want ENOSPC", err)
		}
	})

	t.Run("table flush error directly with payload under 4096 bytes", func(t *testing.T) {
		var ref bytes.Buffer
		if err := renderFilters(filterOutputTable, &ref, smallRows); err != nil {
			t.Fatalf("reference renderFilters(table): %v", err)
		}

		if ref.Len() >= 4096 {
			t.Fatalf("reference table length = %d, must be < 4096", ref.Len())
		}

		err := renderFilters(filterOutputTable, errWriter{err: syscall.ENOSPC}, smallRows)
		if !errors.Is(err, syscall.ENOSPC) {
			t.Errorf("renderFilters(table) flush err = %v, want ENOSPC", err)
		}
	})

	t.Run("table early write error via form feed flush", func(t *testing.T) {
		ffRows := []loconvert.FilterView{
			{Name: "ff", UIName: "before\fafter"},
		}

		err := renderFilters(filterOutputTable, errWriter{err: syscall.ENOSPC}, ffRows)
		if !errors.Is(err, syscall.ENOSPC) {
			t.Errorf("renderFilters(table) form-feed err = %v, want ENOSPC", err)
		}
	})

	t.Run("json write error", func(t *testing.T) {
		err := renderFilters(filterOutputJSON, errWriter{err: syscall.ENOSPC}, smallRows)
		if !errors.Is(err, syscall.ENOSPC) {
			t.Errorf("renderFilters(json) err = %v, want ENOSPC", err)
		}
	})

	t.Run("writeFiltersOutput propagates ENOSPC short write and render error", func(t *testing.T) {
		for _, format := range filterOutputFormats {
			if err := writeFiltersOutput(errWriter{err: syscall.ENOSPC}, format, smallRows); !errors.Is(err, syscall.ENOSPC) {
				t.Errorf("writeFiltersOutput(%s, ENOSPC) = %v, want ENOSPC", format, err)
			}

			if err := writeFiltersOutput(shortWriter{}, format, smallRows); !errors.Is(err, io.ErrShortWrite) {
				t.Errorf("writeFiltersOutput(%s, shortWriter) = %v, want ErrShortWrite", format, err)
			}
		}

		if err := writeFiltersOutput(errWriter{err: syscall.ENOSPC}, "yaml", smallRows); err == nil || errors.Is(err, syscall.ENOSPC) {
			t.Errorf("writeFiltersOutput(yaml) = %v, want render format error without writing", err)
		}
	})
}

func TestCmdFiltersFormatsShortLongAndAlias(t *testing.T) {
	caps := sampleFilterCapabilities()

	t.Run("short and long flag pairs produce identical stdout", func(t *testing.T) {
		pairs := []struct {
			name  string
			short []string
			long  []string
		}{
			{"name", []string{"-n", "pdf"}, []string{"--name", "pdf"}},
			{"service", []string{"-s", "writer"}, []string{"--service", "writer"}},
			{"ext", []string{"-x", ".pdf"}, []string{"--ext", ".pdf"}},
			{"import", []string{"-i"}, []string{"--import"}},
			{"export", []string{"-E"}, []string{"--export"}},
			{"default", []string{"-d"}, []string{"--default"}},
			{"output json", []string{"-o", "json"}, []string{"--output", "json"}},
			{"output csv", []string{"-o", "CSV"}, []string{"--output", "csv"}},
			{"output table", []string{"-o", "Table"}, []string{"--output", "table"}},
			{"mixed flags", []string{"-s", "writer", "--export", "-o", "json"}, []string{"--service", "writer", "-E", "--output", "json"}},
		}

		for _, pair := range pairs {
			t.Run(pair.name, func(t *testing.T) {
				mock1 := &filtersMockConverter{fakeConverterClient: &fakeConverterClient{caps: caps}}
				withMockConverter(t, mock1)
				out1, err1, code1 := captureBoth(t, func() int {
					return cmdFilters(t.Context(), pair.short, invalidConfig)
				})

				mock2 := &filtersMockConverter{fakeConverterClient: &fakeConverterClient{caps: caps}}
				withMockConverter(t, mock2)
				out2, err2, code2 := captureBoth(t, func() int {
					return cmdFilters(t.Context(), pair.long, invalidConfig)
				})

				if code1 != exitOK || code2 != exitOK {
					t.Fatalf("codes = (%d, %d), want (0, 0)", code1, code2)
				}

				if out1 != out2 {
					t.Errorf("stdout mismatch:\nshort:\n%s\nlong:\n%s", out1, out2)
				}

				if err1 != err2 {
					t.Errorf("stderr mismatch: %q vs %q", err1, err2)
				}
			})
		}
	})

	t.Run("capabilities alias matches filters byte for byte", func(t *testing.T) {
		mock1 := &filtersMockConverter{fakeConverterClient: &fakeConverterClient{caps: caps}}
		withMockConverter(t, mock1)
		out1, err1, code1 := captureBoth(t, func() int {
			return run([]string{"filters", "-s", "writer", "-E", "-o", "json"})
		})

		mock2 := &filtersMockConverter{fakeConverterClient: &fakeConverterClient{caps: caps}}
		withMockConverter(t, mock2)
		out2, err2, code2 := captureBoth(t, func() int {
			return run([]string{"capabilities", "-s", "writer", "-E", "-o", "json"})
		})

		if code1 != exitOK || code2 != exitOK {
			t.Fatalf("codes = (%d, %d), want (0, 0)", code1, code2)
		}

		if out1 != out2 || err1 != err2 {
			t.Errorf("alias mismatch:\nout1=%q\nout2=%q\nerr1=%q\nerr2=%q", out1, out2, err1, err2)
		}
	})

	t.Run("zero matches and empty capabilities exit 0", func(t *testing.T) {
		emptyCaps := &loconvert.Capabilities{
			ProductName: "LibreOffice",
			Version:     "26.8.3.1",
			Endpoint:    "127.0.0.1:2002",
		}

		for _, format := range filterOutputFormats {
			mock := &filtersMockConverter{fakeConverterClient: &fakeConverterClient{caps: caps}}
			withMockConverter(t, mock)

			stdout, stderr, code := captureBoth(t, func() int {
				return cmdFilters(t.Context(), []string{"-n", "no_such_zzz", "-o", format}, invalidConfig)
			})
			if code != exitOK {
				t.Errorf("zero match (%s) code = %d, want 0", format, code)
			}

			wantErr := fmt.Sprintf("loctl: filters: runtime %s %s (endpoint %s), matched 0/%d filters, format %s\n",
				caps.ProductName, caps.Version, caps.Endpoint, len(caps.Filters), format)
			if stderr != wantErr {
				t.Errorf("zero match (%s) stderr = %q, want %q", format, stderr, wantErr)
			}

			switch format {
			case filterOutputTable:
				if strings.TrimSpace(stdout) == "" || strings.Count(stdout, "\n") != 1 || !strings.Contains(stdout, "Extensions") {
					t.Errorf("zero match table stdout = %q, want single header line", stdout)
				}
			case filterOutputCSV:
				if want := "Name,UIName,Service,Type,Flags,Extensions\n"; stdout != want {
					t.Errorf("zero match csv stdout = %q, want %q", stdout, want)
				}
			case filterOutputJSON:
				if stdout != "[]\n" {
					t.Errorf("zero match json stdout = %q, want []\\n", stdout)
				}
			}
		}

		mockEmpty := &filtersMockConverter{fakeConverterClient: &fakeConverterClient{caps: emptyCaps}}
		withMockConverter(t, mockEmpty)

		stdout, stderr, code := captureBoth(t, func() int {
			return cmdFilters(t.Context(), []string{"-o", "json"}, invalidConfig)
		})
		if code != exitOK || stdout != "[]\n" || !strings.Contains(stderr, "matched 0/0 filters") {
			t.Errorf("empty caps: code=%d stdout=%q stderr=%q", code, stdout, stderr)
		}
	})

	t.Run("file redirection matches stdout bytes and parses cleanly", func(t *testing.T) {
		mockRef := &filtersMockConverter{fakeConverterClient: &fakeConverterClient{caps: caps}}
		withMockConverter(t, mockRef)

		wantJSON, _, refCode := captureBoth(t, func() int {
			return cmdFilters(t.Context(), []string{"-o", "json"}, invalidConfig)
		})
		if refCode != exitOK {
			t.Fatalf("refCode = %d, want 0", refCode)
		}

		outPath := filepath.Join(t.TempDir(), "filter.json")
		mockFile := &filtersMockConverter{fakeConverterClient: &fakeConverterClient{caps: caps}}
		calls := withCountingConverter(t, mockFile)

		stderr, fileCode := redirectStdoutToFile(t, outPath, func() int {
			return cmdFilters(t.Context(), []string{"-o", "json"}, invalidConfig)
		})

		if fileCode != exitOK || *calls != 1 || mockFile.closeCalls != 1 {
			t.Fatalf("fileCode=%d newCalls=%d closeCalls=%d", fileCode, *calls, mockFile.closeCalls)
		}

		if !strings.Contains(stderr, "matched 8/8 filters, format json") {
			t.Errorf("stderr = %q, want matched summary with format", stderr)
		}

		if strings.Contains(stderr, filterRedirectNote) {
			t.Errorf("stderr unexpectedly included redirect note with explicit -o: %q", stderr)
		}

		gotBytes, err := os.ReadFile(outPath)
		if err != nil {
			t.Fatalf("os.ReadFile: %v", err)
		}

		if string(gotBytes) != wantJSON {
			t.Errorf("redirected file differs from captured stdout")
		}

		var decoded []filterJSONItem
		if err := json.Unmarshal(gotBytes, &decoded); err != nil {
			t.Fatalf("json.Unmarshal redirected file: %v", err)
		}

		if len(decoded) != len(caps.Filters) {
			t.Errorf("decoded count = %d, want %d", len(decoded), len(caps.Filters))
		}
	})
}

func TestCmdFiltersRedirectNote(t *testing.T) {
	caps := sampleFilterCapabilities()

	t.Run("redirect to regular file without -o emits format mismatch note", func(t *testing.T) {
		outPath := filepath.Join(t.TempDir(), "tmp.csv")
		mock := &filtersMockConverter{fakeConverterClient: &fakeConverterClient{caps: caps}}
		withMockConverter(t, mock)

		stderr, code := redirectStdoutToFile(t, outPath, func() int {
			return cmdFilters(t.Context(), []string{"-d"}, invalidConfig)
		})
		if code != exitOK {
			t.Fatalf("code = %d, want %d", code, exitOK)
		}

		wantSummary := fmt.Sprintf("loctl: filters: runtime %s %s (endpoint %s), matched 2/%d filters, format table\n",
			caps.ProductName, caps.Version, caps.Endpoint, len(caps.Filters))

		want := wantSummary + filterRedirectNote + "\n"
		if stderr != want {
			t.Errorf("stderr = %q, want %q", stderr, want)
		}

		for _, phrase := range []string{
			`wrote default "table" format`,
			"file extension",
			"parse or display errors",
			"-o csv or -o json",
		} {
			if !strings.Contains(stderr, phrase) {
				t.Errorf("redirect note missing %q: %q", phrase, stderr)
			}
		}
	})

	t.Run("redirect to regular file with explicit -o omits note", func(t *testing.T) {
		for _, format := range filterOutputFormats {
			t.Run(format, func(t *testing.T) {
				outPath := filepath.Join(t.TempDir(), "filters."+format)
				mock := &filtersMockConverter{fakeConverterClient: &fakeConverterClient{caps: caps}}
				withMockConverter(t, mock)

				stderr, code := redirectStdoutToFile(t, outPath, func() int {
					return cmdFilters(t.Context(), []string{"-o", format}, invalidConfig)
				})
				if code != exitOK {
					t.Fatalf("code = %d, want %d", code, exitOK)
				}

				want := fmt.Sprintf("loctl: filters: runtime %s %s (endpoint %s), matched %d/%d filters, format %s\n",
					caps.ProductName, caps.Version, caps.Endpoint, len(caps.Filters), len(caps.Filters), format)
				if stderr != want {
					t.Errorf("stderr = %q, want %q", stderr, want)
				}
			})
		}
	})

	t.Run("pipe stdout without -o omits file redirect note", func(t *testing.T) {
		pr, pw, err := os.Pipe()
		if err != nil {
			t.Fatalf("os.Pipe: %v", err)
		}

		defer pr.Close()

		done := make(chan []byte, 1)

		go func() {
			data, _ := io.ReadAll(pr)
			done <- data
		}()

		mock := &filtersMockConverter{fakeConverterClient: &fakeConverterClient{caps: caps}}
		withMockConverter(t, mock)

		origOut := os.Stdout
		os.Stdout = pw

		defer func() {
			os.Stdout = origOut
			_ = pw.Close()
		}()

		var code int

		stderr := captureStderr(t, func() {
			code = cmdFilters(t.Context(), nil, invalidConfig)
		})
		os.Stdout = origOut
		_ = pw.Close()

		stdout := string(<-done)

		if code != exitOK {
			t.Fatalf("code = %d, want %d", code, exitOK)
		}

		if !strings.Contains(stdout, "writer_pdf_Export") {
			t.Errorf("pipe stdout missing filter output: %q", stdout)
		}

		want := fmt.Sprintf("loctl: filters: runtime %s %s (endpoint %s), matched %d/%d filters, format table\n",
			caps.ProductName, caps.Version, caps.Endpoint, len(caps.Filters), len(caps.Filters))
		if stderr != want {
			t.Errorf("pipe stderr = %q, want %q", stderr, want)
		}
	})

	t.Run("isRegularFile helper", func(t *testing.T) {
		if isRegularFile(nil) {
			t.Error("isRegularFile(nil) = true, want false")
		}

		pr, pw, err := os.Pipe()
		if err != nil {
			t.Fatalf("os.Pipe: %v", err)
		}

		defer pr.Close()
		defer pw.Close()

		if isRegularFile(pw) {
			t.Error("isRegularFile(pipe) = true, want false")
		}

		tmp, err := os.CreateTemp(t.TempDir(), "regular-*")
		if err != nil {
			t.Fatalf("CreateTemp: %v", err)
		}

		defer tmp.Close()

		if !isRegularFile(tmp) {
			t.Error("isRegularFile(regular file) = false, want true")
		}
	})
}

func TestCmdFiltersStdoutWriteFailure(t *testing.T) {
	caps := sampleFilterCapabilities()

	roPath := filepath.Join(t.TempDir(), "readonly-stdout")
	if err := os.WriteFile(roPath, nil, 0o600); err != nil {
		t.Fatalf("create readonly file: %v", err)
	}

	runWithReadonlyStdout := func(t *testing.T, mock *filtersMockConverter, format string) (string, int) {
		t.Helper()

		roFile, err := os.Open(roPath)
		if err != nil {
			t.Fatalf("open readonly file: %v", err)
		}

		defer roFile.Close()

		withMockConverter(t, mock)

		origOut := os.Stdout
		os.Stdout = roFile

		defer func() { os.Stdout = origOut }()

		var code int

		stderr := captureStderr(t, func() {
			code = cmdFilters(t.Context(), []string{"-o", format}, invalidConfig)
		})
		os.Stdout = origOut

		return stderr, code
	}

	for _, format := range filterOutputFormats {
		t.Run(format, func(t *testing.T) {
			mock := &filtersMockConverter{fakeConverterClient: &fakeConverterClient{caps: caps}}

			stderr, code := runWithReadonlyStdout(t, mock, format)
			if code != exitFailed {
				t.Errorf("cmdFilters write failure (%s) = %d, want %d", format, code, exitFailed)
			}

			if !strings.Contains(stderr, "loctl: filters: write output:") {
				t.Errorf("stderr = %q, want write output prefix", stderr)
			}

			if mock.closeCalls != 1 {
				t.Errorf("closeCalls = %d, want 1", mock.closeCalls)
			}
		})
	}

	t.Run("close error does not override write failure exit code", func(t *testing.T) {
		mock := &filtersMockConverter{fakeConverterClient: &fakeConverterClient{
			caps:     caps,
			closeErr: errors.New("close boom"),
		}}

		stderr, code := runWithReadonlyStdout(t, mock, filterOutputJSON)
		if code != exitFailed {
			t.Errorf("code = %d, want %d", code, exitFailed)
		}

		if !strings.Contains(stderr, "loctl: filters: write output:") || !strings.Contains(stderr, "loctl: close boom") {
			t.Errorf("stderr = %q, want both write output and close error", stderr)
		}

		if mock.closeCalls != 1 {
			t.Errorf("closeCalls = %d, want 1", mock.closeCalls)
		}
	})
}

func TestIntegrationCmdFilters(t *testing.T) {
	endpoint := os.Getenv("LO_TEST_ENDPOINT")
	if endpoint == "" {
		t.Skip("set LO_TEST_ENDPOINT to a disposable LibreOffice instance")
	}

	t.Run("json writer export redirect", func(t *testing.T) {
		outPath := filepath.Join(t.TempDir(), "filter.json")

		stderr, code := redirectStdoutToFile(t, outPath, func() int {
			return run([]string{"--remote", "-e", endpoint, "filters", "-s", "writer", "-E", "-o", "json"})
		})

		if code != exitOK {
			t.Fatalf("run json exited %d, want 0; stderr:\n%s", code, stderr)
		}

		data, err := os.ReadFile(outPath)
		if err != nil {
			t.Fatalf("read output file: %v", err)
		}

		if strings.Contains(string(data), "runtime:") {
			t.Errorf("json file contains runtime preamble")
		}

		var items []filterJSONItem
		if err := json.Unmarshal(data, &items); err != nil {
			t.Fatalf("json.Unmarshal: %v", err)
		}

		if len(items) == 0 {
			t.Fatal("expected at least one Writer export filter")
		}

		for _, item := range items {
			if !item.Export || item.DocumentService != "com.sun.star.text.TextDocument" {
				t.Errorf("unexpected filter item: %+v", item)
			}
		}
	})

	t.Run("csv pdf export redirect", func(t *testing.T) {
		outPath := filepath.Join(t.TempDir(), "filters.csv")

		stderr, code := redirectStdoutToFile(t, outPath, func() int {
			return run([]string{"--remote", "-e", endpoint, "filters", "-x", "pdf", "-E", "-o", "csv"})
		})

		if code != exitOK {
			t.Fatalf("run csv exited %d, want 0; stderr:\n%s", code, stderr)
		}

		data, err := os.ReadFile(outPath)
		if err != nil {
			t.Fatalf("read csv file: %v", err)
		}

		records, err := csv.NewReader(bytes.NewReader(data)).ReadAll()
		if err != nil {
			t.Fatalf("csv.ReadAll: %v", err)
		}

		if len(records) < 2 {
			t.Fatalf("expected header + >=1 pdf filter, got %d records", len(records))
		}

		if !slices.Equal(records[0], filterTextHeader) {
			t.Errorf("csv header = %v, want %v", records[0], filterTextHeader)
		}

		for i, rec := range records {
			if len(rec) != 6 {
				t.Errorf("csv record %d has %d columns, want 6", i, len(rec))
			}
		}
	})
}

type filtersMockConverter struct {
	*fakeConverterClient

	closeCalls int
	capsCalls  int
}

func (m *filtersMockConverter) Capabilities(ctx context.Context) (*loconvert.Capabilities, error) {
	m.capsCalls++
	return m.fakeConverterClient.Capabilities(ctx)
}

func (m *filtersMockConverter) Close() error {
	m.closeCalls++
	return m.fakeConverterClient.Close()
}

func withCountingConverter(t *testing.T, client cmdConverter) *int {
	t.Helper()

	calls := 0
	orig := newConverter
	newConverter = func(context.Context, ...loconvert.Option) (cmdConverter, error) {
		calls++
		return client, nil
	}

	t.Cleanup(func() { newConverter = orig })

	return &calls
}

type errWriter struct{ err error }

func (e errWriter) Write([]byte) (int, error) { return 0, e.err }

type shortWriter struct{}

func (shortWriter) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}

	return len(p) - 1, nil
}

func captureBoth(t *testing.T, fn func() int) (string, string, int) {
	t.Helper()

	outFile, err := os.CreateTemp(t.TempDir(), "stdout-*")
	if err != nil {
		t.Fatalf("create temp stdout: %v", err)
	}

	errFile, err := os.CreateTemp(t.TempDir(), "stderr-*")
	if err != nil {
		_ = outFile.Close()

		t.Fatalf("create temp stderr: %v", err)
	}

	origOut := os.Stdout
	origErr := os.Stderr
	os.Stdout = outFile
	os.Stderr = errFile

	defer func() {
		os.Stdout = origOut
		os.Stderr = origErr
		_ = outFile.Close()
		_ = errFile.Close()
	}()

	code := fn()

	os.Stdout = origOut
	os.Stderr = origErr

	if _, err = outFile.Seek(0, io.SeekStart); err != nil {
		t.Fatalf("seek stdout: %v", err)
	}

	if _, err = errFile.Seek(0, io.SeekStart); err != nil {
		t.Fatalf("seek stderr: %v", err)
	}

	outBytes, err := io.ReadAll(outFile)
	if err != nil {
		t.Fatalf("read stdout: %v", err)
	}

	errBytes, err := io.ReadAll(errFile)
	if err != nil {
		t.Fatalf("read stderr: %v", err)
	}

	return string(outBytes), string(errBytes), code
}

func redirectStdoutToFile(t *testing.T, outPath string, fn func() int) (string, int) {
	t.Helper()

	file, err := os.Create(outPath)
	if err != nil {
		t.Fatalf("create output file: %v", err)
	}

	origOut := os.Stdout
	os.Stdout = file

	closed := false

	defer func() {
		os.Stdout = origOut

		if !closed {
			_ = file.Close()
		}
	}()

	var code int

	stderr := captureStderr(t, func() {
		code = fn()
	})
	os.Stdout = origOut
	closed = true

	if err = file.Close(); err != nil {
		t.Fatalf("close output file: %v", err)
	}

	return stderr, code
}

func sampleFilterCapabilities() *loconvert.Capabilities {
	return &loconvert.Capabilities{
		ProductName: "LibreOffice",
		Version:     "26.8.3.1",
		Endpoint:    "127.0.0.1:2002",
		ConnectedAt: time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC),
		Filters: []loconvert.FilterView{
			{
				Name:            "writer_pdf_Export",
				UIName:          "PDF - Portable Document Format",
				DocumentService: "com.sun.star.text.TextDocument",
				Type:            "writer_pdf_Export",
				Export:          true,
				Extensions:      []string{"pdf"},
			},
			{
				Name:            "MS Word 2007 XML",
				UIName:          "Word 2007-365",
				DocumentService: "com.sun.star.text.TextDocument",
				Type:            "MS Word 2007 XML",
				Import:          true,
				Export:          true,
				Default:         true,
				Extensions:      []string{"docx"},
			},
			{
				Name:            "HTML (StarWriter)",
				UIName:          "HTML Document (Writer)",
				DocumentService: "com.sun.star.text.TextDocument",
				Type:            "generic_HTML",
				Import:          true,
				Export:          true,
				Extensions:      []string{"html", "htm"},
			},
			{
				Name:            "calc_pdf_Export",
				UIName:          "PDF & Print",
				DocumentService: "com.sun.star.sheet.SpreadsheetDocument",
				Type:            "pdf",
				Export:          true,
				Extensions:      nil,
			},
			{
				Name:            "Calc MS Excel 2007 XML",
				UIName:          "Excel 2007-365",
				DocumentService: "com.sun.star.sheet.SpreadsheetDocument",
				Type:            "calc_MS_Excel_2007_XML",
				Import:          true,
				Export:          true,
				Default:         true,
				Extensions:      []string{"xlsx"},
			},
			{
				Name:            "impress_pdf_Export",
				UIName:          "Impress PDF",
				DocumentService: "com.sun.star.presentation.PresentationDocument",
				Type:            "impress_pdf_Export",
				Export:          true,
				Extensions:      []string{"pdf"},
			},
			{
				Name:            "draw_svg_Export",
				UIName:          "SVG - Scalable Vector Graphics",
				DocumentService: "com.sun.star.drawing.DrawingDocument",
				Type:            "svg_Scalable_Vector_Graphics",
				Import:          true,
				Export:          true,
				Extensions:      []string{"svg"},
			},
			{
				Name:            "chart8",
				UIName:          "ODF Chart",
				DocumentService: "com.sun.star.chart2.ChartDocument",
				Type:            "chart8",
				Extensions:      []string{"odc"},
			},
		},
	}
}
