// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"os"
	"runtime"
	"runtime/debug"
	"strings"
	"testing"

	loconvert "github.com/chaunsin/go-libreoffice-convert"
)

// TestBuildInfo checks the build identity and target shared by -v, --version
// and the version subcommand (AC-202, AC-211).
func TestBuildInfo(t *testing.T) {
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
			name: "release keeps the full injected commit",
			in:   buildIdentity{version: "v1.2.3", commit: fullRev, buildTime: "2026-11-15T07:46:09Z"},
			info: vcsInfo,
			want: buildIdentity{version: "v1.2.3", commit: fullRev, buildTime: "2026-11-15T07:46:09Z"},
		},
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
			want := "loctl (go-libreoffice-convert)\n" +
				"  version:     " + tc.want.version + "\n" +
				"  build_time:  " + tc.want.buildTime + "\n" +
				"  commit:      " + tc.want.commit + "\n" +
				"  go_version:  " + runtime.Version() + "\n" +
				"  os_arch:     " + runtime.GOOS + "/" + runtime.GOARCH
			if got := buildInfo(tc.in, tc.info); got != want {
				t.Fatalf("buildInfo() =\n%s\nwant:\n%s", got, want)
			}
		})
	}
}

func TestBuildInfoFallbackWithoutLdflags(t *testing.T) {
	info, _ := debug.ReadBuildInfo()
	lines := strings.Split(buildInfo(buildIdentity{}, info), "\n")

	fields := []string{"version", "build_time", "commit", "go_version", "os_arch"}
	if len(lines) != len(fields)+1 {
		t.Fatalf("uninjected buildInfo() = %q, want a title and %d fields", lines, len(fields))
	}

	for i, field := range fields {
		key, value, ok := strings.Cut(lines[i+1], ":")
		if !ok || strings.TrimSpace(key) != field || strings.TrimSpace(value) == "" {
			t.Errorf("uninjected buildInfo() line %q, want a non-empty %s field", lines[i+1], field)
		}
	}
}

// FR-11 / AC-202: no version entry point may start a local process or dial
// an endpoint, even when global runtime flags are present.
func TestVersionWithoutLibreOffice(t *testing.T) {
	orig := newConverter

	t.Cleanup(func() { newConverter = orig })

	newConverter = func(context.Context, ...loconvert.Option) (cmdConverter, error) {
		t.Error("version attempted to create a converter")
		return &fakeConverterClient{}, nil
	}

	for _, args := range [][]string{
		{"-v"},
		{"--version"},
		{"version"},
		{"-v", "convert"},
		{"--version", "convert"},
		{"--remote", "-e", "127.0.0.1:2002", "version"},
		{"--ssh-user", "unused", "version"}, // Incomplete SSH settings are irrelevant.
	} {
		if code := run(args); code != exitOK {
			t.Errorf("run(%v) = %d, want %d", args, code, exitOK)
		}
	}
}

func TestVersionUsage(t *testing.T) {
	out := captureStderr(t, versionUsage)
	for _, exp := range []string{
		"Usage:\n  loctl version",
		"-h, --help",
		"Print the CLI version, build time, Git commit, Go version and OS/Arch.",
		"never starts or connects to LibreOffice",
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

func TestVersionWriteFailure(t *testing.T) {
	closed, err := os.CreateTemp(t.TempDir(), "stdout")
	if err != nil {
		t.Fatal(err)
	}

	if err := closed.Close(); err != nil {
		t.Fatal(err)
	}

	orig := os.Stdout

	os.Stdout = closed
	defer func() { os.Stdout = orig }()

	stderr := captureStderr(t, func() {
		if code := run([]string{"-v"}); code != exitFailed {
			t.Errorf("version exit = %d, want %d", code, exitFailed)
		}
	})
	if !strings.HasPrefix(stderr, "loctl: version: ") {
		t.Errorf("missing write error in stderr: %q", stderr)
	}
}
