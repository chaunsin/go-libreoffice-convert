// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	loconvert "github.com/chaunsin/go-libreoffice-convert"
)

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
		loconvert.ErrWrongPassword,
		loconvert.ErrDocumentExport,
		loconvert.ErrOutputInvalid,
		loconvert.ErrWorkerUnhealthy,
		loconvert.ErrExecutionUnknown,
		loconvert.ErrInternal,
		loconvert.ErrClosed,
	}
	for _, code := range codes {
		got := errorCode(&loconvert.Error{Code: code})
		if got != string(code) {
			t.Errorf("errorCode(%s) = %q", code, got)
		}
	}

	if got := errorCode(errors.New("plain failure")); got != string(loconvert.ErrInternal) {
		t.Errorf("errorCode(plain) = %q, want INTERNAL_ERROR", got)
	}
}

// TestGlobalFlagShorthandAndPrecedence tests short flags (-e, -t, -v) and their
// precedence / override behavior against long flags.
func TestGlobalFlagShorthandAndPrecedence(t *testing.T) {
	cases := []struct {
		name        string
		args        []string
		wantEnd     string
		wantTimeout time.Duration
		wantVersion bool
		wantRemote  bool
	}{
		{
			name:        "shorthand parsing",
			args:        []string{"-e", "192.168.1.10:3000", "-t", "45s", "-v"},
			wantEnd:     "192.168.1.10:3000",
			wantTimeout: 45 * time.Second,
			wantVersion: true,
		},
		{
			name:        "long overrides short",
			args:        []string{"-e", "host1:1000", "--endpoint", "host2:2000", "-t", "10s", "--timeout", "20s"},
			wantEnd:     "host2:2000",
			wantTimeout: 20 * time.Second,
			wantVersion: false,
		},
		{
			name:        "short overrides long",
			args:        []string{"--endpoint", "host1:1000", "-e", "host2:2000", "--timeout", "10s", "-t", "30s"},
			wantEnd:     "host2:2000",
			wantTimeout: 30 * time.Second,
			wantVersion: false,
		},
		{
			name:        "remote mode enabled",
			args:        []string{"--remote", "-e", "10.0.0.1:3000"},
			wantEnd:     "10.0.0.1:3000",
			wantTimeout: 90 * time.Second,
			wantRemote:  true,
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var flags globalFlags

			fs := newGlobalFlagSet(&flags)
			if err := fs.Parse(c.args); err != nil {
				t.Fatalf("fs.Parse: %v", err)
			}

			if flags.endpoint != c.wantEnd {
				t.Errorf("endpoint = %q, want %q", flags.endpoint, c.wantEnd)
			}

			if flags.timeout != c.wantTimeout {
				t.Errorf("timeout = %v, want %v", flags.timeout, c.wantTimeout)
			}

			if flags.showVersion != c.wantVersion {
				t.Errorf("showVersion = %v, want %v", flags.showVersion, c.wantVersion)
			}

			if flags.remote != c.wantRemote {
				t.Errorf("remote = %v, want %v", flags.remote, c.wantRemote)
			}
		})
	}
}

func TestGlobalUsage(t *testing.T) {
	out := captureStderr(t, func() {
		usage()
	})

	for _, exp := range []string{
		"Usage:\n  lo-convert [global flags] <command> [command flags]",
		"-e, --endpoint",
		"--remote",
		"-t, --timeout",
		"-v, --version",
		"-h, --help",
		"convert  SRC DST --format F [flags]",
		"batch    --format F [flags] FILE...",
		"filters",
		"health",
		"version",
		"help     [command]",
		"4 unhealthy",
	} {
		if !strings.Contains(out, exp) {
			t.Errorf("global usage output missing %q, got:\n%s", exp, out)
		}
	}
}

// TestExitCodesAreDistinctAndHealthUsesUnhealth prevents the CLI health probe
// from reusing the usage-error code: scripts must be able to tell a failing
// endpoint (4) from a bad invocation (1).
func TestExitCodesAreDistinctAndHealthUsesUnhealth(t *testing.T) {
	seen := make(map[int]string)
	for name, code := range map[string]int{
		"exitOK":       exitOK,
		"exitUsage":    exitUsage,
		"exitFailed":   exitFailed,
		"exitPartial":  exitPartial,
		"exitUnhealth": exitUnhealth,
	} {
		if previous, exists := seen[code]; exists {
			t.Errorf("exit code collision: %s and %s both use %d", previous, name, code)
		}

		seen[code] = name
	}

	if exitUnhealth != 4 {
		t.Errorf("exitUnhealth = %d, want 4", exitUnhealth)
	}

	// A config failure makes health return the unhealthy code, not the usage
	// code (bad arguments are still rejected with exitUsage).
	if got := cmdHealth(context.Background(), nil, invalidConfig); got != exitUnhealth || got == exitUsage {
		t.Fatalf("cmdHealth(config failure) = %d, want unhealthy %d (not usage %d)", got, exitUnhealth, exitUsage)
	}

	if got := run([]string{"health", "xxx"}); got != exitUsage {
		t.Fatalf("run(health xxx) = %d, want usage %d", got, exitUsage)
	}
}

func TestDefaultEndpoint(t *testing.T) {
	t.Run("default fallback", func(t *testing.T) {
		t.Setenv("LO_ENDPOINT", "")

		if got := defaultEndpoint(); got != "127.0.0.1:2002" {
			t.Errorf("defaultEndpoint() = %q, want 127.0.0.1:2002", got)
		}
	})

	t.Run("environment override", func(t *testing.T) {
		t.Setenv("LO_ENDPOINT", "10.0.0.1:2002")

		if got := defaultEndpoint(); got != "10.0.0.1:2002" {
			t.Errorf("defaultEndpoint() = %q, want 10.0.0.1:2002", got)
		}
	})
}

func TestCommandConfigFailures(t *testing.T) {
	ctx := context.Background()

	work := t.TempDir()

	src := filepath.Join(work, "in.pdf")
	if err := os.WriteFile(src, []byte("%PDF-1.7"), 0o600); err != nil {
		t.Fatalf("write source: %v", err)
	}

	outDir := filepath.Join(work, "out")
	if err := os.Mkdir(outDir, 0o700); err != nil {
		t.Fatalf("mkdir out: %v", err)
	}

	cases := []struct {
		name string
		run  func() int
		want int
	}{
		{
			name: "convert",
			run: func() int {
				return cmdConvert(ctx, []string{"--format", "pdf", src, filepath.Join(outDir, "out.pdf")}, invalidConfig)
			},
			want: exitUsage,
		},
		{
			name: "batch",
			run: func() int {
				return cmdBatch(ctx, []string{"--format", "pdf", "--outdir", outDir, src}, invalidConfig)
			},
			want: exitUsage,
		},
		{
			name: "filters",
			run:  func() int { return cmdFilters(ctx, nil, invalidConfig) },
			want: exitUsage,
		},
		{
			name: "health",
			run:  func() int { return cmdHealth(ctx, nil, invalidConfig) },
			want: exitUnhealth,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.run(); got != tc.want {
				t.Fatalf("exit = %d, want %d", got, tc.want)
			}
		})
	}
}

func TestVersionRuntimeProbeFailureIsOptional(t *testing.T) {
	// An unreachable --remote endpoint must not turn `version` into a
	// failure: the build identity is still printed and the command exits zero.
	// The standalone probe is config-only (TestCliConfigAndDefaultCtx) so this
	// unit test never starts a real LibreOffice process.
	probeCfg := func(timeout time.Duration) []loconvert.Option {
		return []loconvert.Option{loconvert.WithConfig(cliConfig("127.0.0.1:1", timeout, true))}
	}
	if got := cmdVersion(context.Background(), nil, probeCfg, time.Millisecond); got != exitOK {
		t.Fatalf("exit = %d, want %d", got, exitOK)
	}
}

func TestCliConfigAndDefaultCtx(t *testing.T) {
	t.Run("default standalone", func(t *testing.T) {
		cfg := cliConfig("127.0.0.1:2002", 5*time.Second, false)
		if cfg.Mode != loconvert.ModeStandalone {
			t.Fatalf("cliConfig = %+v, want standalone mode", cfg)
		}

		if cfg.Timeout.TaskTimeout != 5*time.Second {
			t.Fatalf("cliConfig = %+v, want 5s timeout", cfg)
		}
	})

	t.Run("explicit remote", func(t *testing.T) {
		cfg := cliConfig("127.0.0.1:2002", 5*time.Second, true)
		if cfg.Mode != loconvert.ModeRemote || len(cfg.Remote.Endpoints) != 1 {
			t.Fatalf("cliConfig = %+v", cfg)
		}

		if cfg.Remote.Endpoints[0].Address != "127.0.0.1:2002" || cfg.Timeout.TaskTimeout != 5*time.Second {
			t.Fatalf("cliConfig = %+v", cfg)
		}
	})

	ctx, cancel := defaultCtx(context.Background())
	defer cancel()

	deadline, ok := ctx.Deadline()
	if !ok || time.Until(deadline) <= 0 {
		t.Fatalf("defaultCtx deadline = %v, ok = %v", deadline, ok)
	}
}

func TestRunCommandDispatch(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want int
	}{
		{"empty args shows usage", []string{}, exitUsage},
		{"unknown command shows usage", []string{"unknown-command"}, exitUsage},
		{"help command", []string{"help"}, exitOK},
		{"help convert", []string{"help", "convert"}, exitOK},
		{"filters help", []string{"filters", "--help"}, exitOK},
		{"health help", []string{"health", "--help"}, exitOK},
		{"version help", []string{"version", "--help"}, exitOK},
		{"convert help", []string{"convert", "--help"}, exitOK},
		{"batch help", []string{"batch", "--help"}, exitOK},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := run(tc.args); got != tc.want {
				t.Fatalf("run(%v) = %d, want %d", tc.args, got, tc.want)
			}
		})
	}
}

// invalidConfig is a config function that fails in loconvert.New before any
// runtime is started, letting the command error paths run without LibreOffice.
func invalidConfig() []loconvert.Option {
	return []loconvert.Option{loconvert.WithConfig(loconvert.Config{Mode: loconvert.Mode(99)})}
}

type fakeConverterClient struct {
	caps       *loconvert.Capabilities
	capsErr    error
	runtime    *loconvert.RuntimeInfo
	runtimeErr error
	closeErr   error
}

func (f *fakeConverterClient) Capabilities(context.Context) (*loconvert.Capabilities, error) {
	return f.caps, f.capsErr
}

func (f *fakeConverterClient) Runtime(context.Context) (*loconvert.RuntimeInfo, error) {
	return f.runtime, f.runtimeErr
}

func (f *fakeConverterClient) Close() error {
	return f.closeErr
}

func withMockConverter(t *testing.T, client cmdConverter) {
	t.Helper()

	orig := newConverter
	newConverter = func(opts ...loconvert.Option) (cmdConverter, error) {
		return client, nil
	}

	t.Cleanup(func() { newConverter = orig })
}

func captureStderr(t *testing.T, fn func()) string {
	t.Helper()

	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}

	origStderr := os.Stderr
	os.Stderr = w

	fn()

	_ = w.Close()
	os.Stderr = origStderr

	var buf strings.Builder

	_, _ = io.Copy(&buf, r)
	_ = r.Close()

	return buf.String()
}
