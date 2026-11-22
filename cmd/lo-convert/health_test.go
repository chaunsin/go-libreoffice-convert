// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"strings"
	"testing"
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
