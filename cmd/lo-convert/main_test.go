// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"errors"
	"strings"
	"testing"

	loconvert "github.com/chaunsin/go-libreoffice-convert"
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

// TestHelpExitsZero checks the conventional --help/-h exit code at both the
// global and subcommand level, while usage errors keep exit 1.
func TestHelpExitsZero(t *testing.T) {
	for _, args := range [][]string{
		{"--help"},
		{"-h"},
		{"convert", "--help"},
		{"batch", "-h"},
		{"filters", "--help"},
		{"health", "--help"},
		{"version", "--help"},
	} {
		if code := run(args); code != exitOK {
			t.Errorf("run(%v) = %d, want %d", args, code, exitOK)
		}
	}

	if code := run([]string{"--no-such-flag"}); code != exitUsage {
		t.Errorf("run(unknown flag) = %d, want %d", code, exitUsage)
	}

	if code := run([]string{"no-such-command"}); code != exitUsage {
		t.Errorf("run(unknown command) = %d, want %d", code, exitUsage)
	}
}

// TestErrorCodePublicVocabulary checks the CLI reports the public SDK error
// codes (B-M8: no internal engine codes leak into CLI output).
func TestErrorCodePublicVocabulary(t *testing.T) {
	codes := []loconvert.ErrorCode{
		loconvert.ErrInvalidConfig,
		loconvert.ErrLibreOfficeNotFound,
		loconvert.ErrProcessStart,
		loconvert.ErrProcessExit,
		loconvert.ErrTransportDial,
		loconvert.ErrSSHAuthentication,
		loconvert.ErrSSHHostKey,
		loconvert.ErrSSHForward,
		loconvert.ErrUNOConnect,
		loconvert.ErrUNOProtocol,
		loconvert.ErrQueueFull,
		loconvert.ErrTimeout,
		loconvert.ErrCanceled,
		loconvert.ErrUnsupportedFormat,
		loconvert.ErrDocumentLoad,
		loconvert.ErrDocumentExport,
		loconvert.ErrOutputInvalid,
		loconvert.ErrWorkerUnhealthy,
		loconvert.ErrExecutionUnknown,
		loconvert.ErrClosed,
	}
	for _, code := range codes {
		got := errorCode(&loconvert.Error{Code: code})
		if got != string(code) {
			t.Errorf("errorCode(%s) = %q", code, got)
		}
	}

	if got := errorCode(errors.New("plain failure")); got != string(loconvert.ErrExecutionUnknown) {
		t.Errorf("errorCode(plain) = %q, want EXECUTION_UNKNOWN", got)
	}
}
