// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
	"runtime/debug"
	"strings"
	"testing"
	"time"

	loconvert "github.com/chaunsin/go-libreoffice-convert"
)

// TestBuildInfo checks the three-part build identity used by both --version
// and the version subcommand, including ldflags-injected values.
func TestBuildInfo(t *testing.T) {
	origVersion, origCommit, origTime := Version, Commit, BuildTime

	t.Cleanup(func() {
		Version, Commit, BuildTime = origVersion, origCommit, origTime
	})

	Version = "v1.2.3"
	BuildTime = "2026-11-15T07:46:09Z"
	Commit = "0123456789abcdef0123456789abcdef01234567"

	got := buildInfo()

	want := "loctl (go-libreoffice-convert) v1.2.3\nbuild_time: 2026-11-15T07:46:09Z\ncommit: 0123456789abcdef0123456789abcdef01234567"
	if got != want {
		t.Fatalf("buildInfo() = %q, want %q", got, want)
	}
}

func TestResolveBuildInfo(t *testing.T) {
	fullRev := "0123456789abcdef0123456789abcdef01234567"
	vcsInfo := &debug.BuildInfo{
		Main: debug.Module{Version: "(devel)"},
		Settings: []debug.BuildSetting{
			{Key: "vcs.revision", Value: fullRev},
			{Key: "vcs.time", Value: "2026-12-29T06:00:00Z"},
			{Key: "vcs.modified", Value: "false"},
		},
	}

	cases := []struct {
		name string
		in   buildIdentity
		info *debug.BuildInfo
		want buildIdentity
	}{
		{
			name: "ldflags take precedence",
			in:   buildIdentity{version: "v9.9.9", commit: "abc1234", buildTime: "2026-01-02 03:04:05+0800"},
			info: vcsInfo,
			want: buildIdentity{version: "v9.9.9", commit: "abc1234", buildTime: "2026-01-02 03:04:05+0800"},
		},
		{
			name: "nil build info defaults to dev and unknown",
			want: buildIdentity{version: "dev", commit: "unknown", buildTime: "unknown"},
		},
		{
			name: "devel module with VCS settings falls back to dev, short revision and commit time",
			info: vcsInfo,
			want: buildIdentity{version: "dev", commit: "0123456", buildTime: "2026-12-29T06:00:00Z"},
		},
		{
			name: "Go 1.24+ local VCS build uses stamped pseudo-version and dirty revision",
			info: &debug.BuildInfo{
				Main: debug.Module{Version: "v0.0.0-20261229060000-0123456789ab+dirty"},
				Settings: []debug.BuildSetting{
					{Key: "vcs.revision", Value: fullRev},
					{Key: "vcs.time", Value: "2026-12-29T06:00:00Z"},
					{Key: "vcs.modified", Value: "true"},
				},
			},
			want: buildIdentity{
				version:   "v0.0.0-20261229060000-0123456789ab+dirty",
				commit:    "0123456-dirty",
				buildTime: "2026-12-29T06:00:00Z",
			},
		},
		{
			name: "dirty VCS build marks short revision",
			info: &debug.BuildInfo{
				Main: debug.Module{Version: "(devel)"},
				Settings: []debug.BuildSetting{
					{Key: "vcs.revision", Value: fullRev},
					{Key: "vcs.modified", Value: "true"},
				},
			},
			want: buildIdentity{version: "dev", commit: "0123456-dirty", buildTime: "unknown"},
		},
		{
			name: "short revision is not padded",
			info: &debug.BuildInfo{
				Settings: []debug.BuildSetting{
					{Key: "vcs.revision", Value: "abc"},
					{Key: "vcs.modified", Value: "true"},
				},
			},
			want: buildIdentity{version: "dev", commit: "abc-dirty", buildTime: "unknown"},
		},
		{
			name: "dirty flag without revision stays unknown",
			info: &debug.BuildInfo{
				Settings: []debug.BuildSetting{{Key: "vcs.modified", Value: "true"}},
			},
			want: buildIdentity{version: "dev", commit: "unknown", buildTime: "unknown"},
		},
		{
			name: "module version used for go install at version",
			in:   buildIdentity{version: " ", commit: " ", buildTime: " "},
			info: &debug.BuildInfo{Main: debug.Module{Version: "v1.0.0"}},
			want: buildIdentity{version: "v1.0.0", commit: "unknown", buildTime: "unknown"},
		},
		{
			name: "partial ldflags only fill missing fields from build info",
			in:   buildIdentity{version: " master "},
			info: vcsInfo,
			want: buildIdentity{version: "master", commit: "0123456", buildTime: "2026-12-29T06:00:00Z"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := resolveBuildInfo(tc.in, tc.info)
			if got != tc.want {
				t.Fatalf("resolveBuildInfo() = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestBuildInfoFallbackWithoutLdflags(t *testing.T) {
	origVersion, origCommit, origTime := Version, Commit, BuildTime

	t.Cleanup(func() {
		Version, Commit, BuildTime = origVersion, origCommit, origTime
	})

	Version, Commit, BuildTime = "", "", ""
	lines := strings.Split(buildInfo(), "\n")

	prefixes := []string{"loctl (go-libreoffice-convert) ", "build_time: ", "commit: "}
	if len(lines) != len(prefixes) {
		t.Fatalf("uninjected buildInfo() = %q, want %d lines", lines, len(prefixes))
	}

	for i, prefix := range prefixes {
		if value, ok := strings.CutPrefix(lines[i], prefix); !ok || strings.TrimSpace(value) == "" {
			t.Fatalf("uninjected buildInfo() line %d = %q, want non-empty %q value", i, lines[i], prefix)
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
		"Usage:\n  loctl version",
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
