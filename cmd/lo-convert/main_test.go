// Copyright (c) 2024-2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"strings"
	"testing"
)

// TestBuildInfo checks the three-part build identity used by both --version
// and the version subcommand, including ldflags-injected values.
func TestBuildInfo(t *testing.T) {
	origVersion, origTime, origHash := version, buildTime, commitHash

	t.Cleanup(func() {
		version, buildTime, commitHash = origVersion, origTime, origHash
	})

	version = "v1.2.3"
	buildTime = "2026-11-15T07:46:09Z"
	commitHash = "0123456789abcdef0123456789abcdef01234567"

	got := buildInfo()

	for _, want := range []string{
		"lo-convert (go-libreoffice-convert) v1.2.3",
		"build_time: 2026-11-15T07:46:09Z",
		"commit: 0123456789abcdef0123456789abcdef01234567",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("buildInfo() = %q, missing %q", got, want)
		}
	}
}

// TestVersionFlagExitsWithoutRuntime proves --version works without a
// COMMAND and never needs a LibreOffice endpoint.
func TestVersionFlagExitsWithoutRuntime(t *testing.T) {
	if code := run([]string{"--version"}); code != exitOK {
		t.Fatalf("run(--version) = %d, want %d", code, exitOK)
	}
}

// TestVersionFlagPrecedence checks that --version short-circuits even when a
// subcommand is present (no conversion is attempted).
func TestVersionFlagPrecedence(t *testing.T) {
	if code := run([]string{"--version", "convert"}); code != exitOK {
		t.Fatalf("run(--version convert) = %d, want %d", code, exitOK)
	}
}
