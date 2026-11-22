// Copyright (c) 2026 chaunsin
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

// TestVersionFlagExitsWithoutRuntime proves --version and -v work without a
// COMMAND and never needs a LibreOffice endpoint.
func TestVersionFlagExitsWithoutRuntime(t *testing.T) {
	for _, flag := range []string{"--version", "-v"} {
		if code := run([]string{flag}); code != exitOK {
			t.Fatalf("run(%s) = %d, want %d", flag, code, exitOK)
		}
	}
}

// TestVersionFlagPrecedence checks that --version/-v short-circuits even when a
// subcommand is present (no conversion is attempted).
func TestVersionFlagPrecedence(t *testing.T) {
	for _, flag := range []string{"--version", "-v"} {
		if code := run([]string{flag, "convert"}); code != exitOK {
			t.Fatalf("run(%s convert) = %d, want %d", flag, code, exitOK)
		}
	}
}

func TestVersionUsage(t *testing.T) {
	out := captureStderr(t, versionUsage)
	for _, exp := range []string{
		"Usage:\n  lo-convert version",
		"-h, --help",
		"Print version and runtime info.",
		"Global flags such as -e/--endpoint must precede the subcommand",
		"-e/--endpoint only applies together with --remote",
		"-t/--timeout also bounds the optional runtime probe (capped at 3s)",
	} {
		if !strings.Contains(out, exp) {
			t.Errorf("versionUsage output missing %q, got:\n%s", exp, out)
		}
	}
}

func TestVersionRejectsPositionalArguments(t *testing.T) {
	code := run([]string{"version", "extra"})
	if code != exitUsage {
		t.Errorf("run(version extra) = %d, want %d", code, exitUsage)
	}
}
