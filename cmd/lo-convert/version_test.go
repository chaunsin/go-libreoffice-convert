// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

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

func TestCmdVersionHelp(t *testing.T) {
	if code := cmdVersion(t.Context(), []string{"--help"}, invalidConfig, 0); code != exitOK {
		t.Errorf("cmdVersion(--help) = %d, want %d", code, exitOK)
	}
}

func TestCmdVersionInvalidFlags(t *testing.T) {
	if code := cmdVersion(t.Context(), []string{"--invalid-flag"}, invalidConfig, 0); code != exitUsage {
		t.Errorf("cmdVersion(--invalid-flag) = %d, want %d", code, exitUsage)
	}
}

// Build information is available even if the optional probe cannot start
// or the runtime fails after startup. Neither case needs a live endpoint.
func TestVersionRuntimeProbeFailureIsOptional(t *testing.T) {
	t.Run("startup", func(t *testing.T) {
		if code := cmdVersion(t.Context(), nil, invalidConfig, 0); code != exitOK {
			t.Fatalf("version exit = %d", code)
		}
	})
	t.Run("runtime", func(t *testing.T) {
		withMockConverter(t, &fakeConverterClient{runtimeErr: errors.New("unavailable")})

		if code := cmdVersion(t.Context(), nil, invalidConfig, 0); code != exitOK {
			t.Fatalf("version exit = %d", code)
		}
	})
}

func TestCmdVersionSuccess(t *testing.T) {
	info := &loconvert.RuntimeInfo{
		ProductName: "LibreOffice",
		Version:     "26.8.0.0",
		BuildID:     "build-123",
		Platform:    "darwin_arm64",
	}
	withMockConverter(t, &fakeConverterClient{runtime: info})

	code := cmdVersion(t.Context(), nil, invalidConfig, 0)
	if code != exitOK {
		t.Errorf("cmdVersion success = %d, want %d", code, exitOK)
	}
}

func TestCmdVersionProbeTimeoutBound(t *testing.T) {
	orig := newConverter

	t.Cleanup(func() { newConverter = orig })

	var capturedDeadline time.Time

	newConverter = func(ctx context.Context, _ ...loconvert.Option) (cmdConverter, error) {
		var ok bool

		capturedDeadline, ok = ctx.Deadline()
		if !ok {
			t.Fatal("probe context missing deadline")
		}
		return &fakeConverterClient{runtime: &loconvert.RuntimeInfo{ProductName: "LO", Version: "26.8"}}, nil
	}

	start := time.Now()

	if code := cmdVersion(t.Context(), nil, invalidConfig, 10*time.Second); code != exitOK {
		t.Fatalf("cmdVersion exit = %d, want %d", code, exitOK)
	}

	if got := capturedDeadline.Sub(start); got > 4*time.Second || got <= 0 {
		t.Fatalf("probe timeout = %v, want capped near 3s", got)
	}

	start = time.Now()

	if code := cmdVersion(t.Context(), nil, invalidConfig, 200*time.Millisecond); code != exitOK {
		t.Fatalf("cmdVersion exit = %d, want %d", code, exitOK)
	}

	if got := capturedDeadline.Sub(start); got > time.Second || got <= 0 {
		t.Fatalf("probe timeout with 200ms arg = %v, want <= 1s", got)
	}
}
