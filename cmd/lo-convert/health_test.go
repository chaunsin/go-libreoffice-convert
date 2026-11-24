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

func TestHealthUsage(t *testing.T) {
	out := captureStderr(t, healthUsage)
	for _, exp := range []string{
		"Usage:\n  lo-convert health",
		"-h, --help",
		"Check LibreOffice endpoint health.",
		"Global flags such as -e/--endpoint and -t/--timeout must precede the",
		"Exit Codes: 0 healthy, 4 unhealthy",
	} {
		if !strings.Contains(out, exp) {
			t.Errorf("healthUsage output missing %q, got:\n%s", exp, out)
		}
	}
}

func TestHealthRejectsPositionalArguments(t *testing.T) {
	code := run([]string{"health", "xxx"})
	if code != exitUsage {
		t.Errorf("run(health xxx) = %d, want %d", code, exitUsage)
	}
}

func TestCmdHealthHelp(t *testing.T) {
	if code := cmdHealth(t.Context(), []string{"--help"}, invalidConfig); code != exitOK {
		t.Errorf("cmdHealth(--help) = %d, want %d", code, exitOK)
	}
}

func TestCmdHealthInvalidFlags(t *testing.T) {
	if code := cmdHealth(t.Context(), []string{"--invalid-flag"}, invalidConfig); code != exitUsage {
		t.Errorf("cmdHealth(--invalid-flag) = %d, want %d", code, exitUsage)
	}
}

func TestCmdHealthConfigFailure(t *testing.T) {
	if code := cmdHealth(t.Context(), nil, invalidConfig); code != exitUnhealth {
		t.Errorf("cmdHealth(invalidConfig) = %d, want %d", code, exitUnhealth)
	}
}

func TestCmdHealthSuccess(t *testing.T) {
	caps := &loconvert.Capabilities{
		ProductName: "LibreOffice",
		Version:     "26.8.0.0",
		Endpoint:    "127.0.0.1:2002",
		ConnectedAt: time.Now(),
		Filters: []loconvert.FilterView{
			{Name: "writer_pdf_Export", Extensions: []string{"pdf"}},
		},
	}
	withMockConverter(t, &fakeConverterClient{caps: caps})

	code := cmdHealth(t.Context(), nil, invalidConfig)
	if code != exitOK {
		t.Errorf("cmdHealth success = %d, want %d", code, exitOK)
	}
}

func TestCmdHealthEmptyFilters(t *testing.T) {
	caps := &loconvert.Capabilities{
		ProductName: "LibreOffice",
		Version:     "26.8.0.0",
		Filters:     nil,
	}
	withMockConverter(t, &fakeConverterClient{caps: caps})

	code := cmdHealth(t.Context(), nil, invalidConfig)
	if code != exitUnhealth {
		t.Errorf("cmdHealth empty filters = %d, want %d", code, exitUnhealth)
	}
}

func TestCmdHealthCapabilitiesError(t *testing.T) {
	withMockConverter(t, &fakeConverterClient{capsErr: errors.New("probe failed")})

	code := cmdHealth(t.Context(), nil, invalidConfig)
	if code != exitUnhealth {
		t.Errorf("cmdHealth capsErr = %d, want %d", code, exitUnhealth)
	}
}
