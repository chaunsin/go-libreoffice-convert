// Copyright (c) 2026-2027 chaunsin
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
		"Usage:\n  loctl [global flags] <command> [command flags]",
		"-e, --endpoint",
		"--remote",
		"pipe://NAME",
		"--ssh-user USER",
		"--ssh-key FILE",
		"--ssh-known-hosts FILE",
		"requires --remote and --ssh-address",
		"-t, --timeout",
		"-v, --version",
		"print CLI version, build time, Git commit, Go version and OS/Arch",
		"-h, --help",
		"convert  SRC DST [--format F] [flags]",
		"batch    (--format F | --filter N) [flags] FILE...",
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
	if got := cmdHealth(t.Context(), nil, invalidConfig); got != exitUnhealth || got == exitUsage {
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
	ctx := t.Context()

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

func TestGlobalFlagsConfig(t *testing.T) {
	const endpoint = "127.0.0.1:2002"

	sshArgs := []string{"--remote", "--ssh-address=gw:22", "--ssh-user=lo", "--ssh-key=key", "--ssh-known-hosts=hosts"}

	for _, tc := range []struct {
		name          string
		args          []string
		mode          loconvert.Mode
		ssh, transfer bool
	}{
		{"default standalone", nil, loconvert.ModeStandalone, false, false},
		{"explicit remote", []string{"--remote"}, loconvert.ModeRemote, false, false},
		{"SSH shared storage", sshArgs, loconvert.ModeRemote, true, false},
		{"SSH transfer", append(sshArgs, "--transfer-files"), loconvert.ModeRemote, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var flags globalFlags
			if err := newGlobalFlagSet(&flags).Parse(append([]string{"-e", endpoint, "-t", "5s"}, tc.args...)); err != nil {
				t.Fatal(err)
			}

			cfg, err := flags.config()
			if err != nil || cfg.Mode != tc.mode || cfg.Timeout.TaskTimeout != 5*time.Second {
				t.Fatalf("mode = %v, timeout = %v, err = %v", cfg.Mode, cfg.Timeout.TaskTimeout, err)
			}

			r := cfg.Remote
			if tc.mode == loconvert.ModeStandalone {
				if len(r.Endpoints) != 0 || r.Transport != nil || r.TransferFiles {
					t.Fatal("standalone mode applied remote options")
				}
				return
			}

			if len(r.Endpoints) != 1 || r.Endpoints[0].Address != endpoint || r.TransferFiles != tc.transfer || (r.Transport == nil) != tc.ssh {
				t.Fatalf("unexpected remote settings: %+v", r)
			}

			if tc.ssh && (r.SSH.Address != "gw:22" || r.SSH.User != "lo" || r.SSH.PrivateKeyPath != "key" || r.SSH.KnownHostsPath != "hosts") {
				t.Fatal("SSH settings were not propagated")
			}
		})
	}
}

func TestInvalidSSHOptions(t *testing.T) {
	t.Setenv("LO_ENDPOINT", "127.0.0.1:2002")
	withMockConverter(t, &fakeConverterClient{caps: &loconvert.Capabilities{}})

	for _, args := range [][]string{
		{"--ssh-address=gw:22", "health"},
		{"--remote", "-e", "pipe://local", "--ssh-address=gw:22", "health"},
		{"--remote", "--ssh-user=lo", "health"},
		{"--remote", "--ssh-key=key", "health"},
		{"--remote", "--ssh-known-hosts=hosts", "health"},
		{"--remote", "--transfer-files", "health"},
	} {
		if code := run(args); code != exitUsage {
			t.Errorf("run(%v) = %d, want usage", args, code)
		}
	}
}

func TestDefaultCtx(t *testing.T) {
	ctx, cancel := defaultCtx(t.Context())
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

// TestHelpExitsZero checks the conventional --help/-h and help exit code at both
// the global and subcommand level, while usage errors keep exit 1.
func TestHelpExitsZero(t *testing.T) {
	for _, args := range [][]string{
		{"--help"},
		{"-h"},
		{"convert", "--help"},
		{"convert", "-h"},
		{"batch", "--help"},
		{"batch", "-h"},
		{"filters", "--help"},
		{"filters", "-h"},
		{"health", "--help"},
		{"health", "-h"},
		{"version", "--help"},
		{"version", "-h"},
		{"help"},
		{"help", "convert"},
		{"help", "batch"},
		{"help", "filters"},
		{"help", "health"},
		{"help", "version"},
		{"help", "help"},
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

// TestFlagParseErrorsUseLoctlPrefix checks that flag parsing failures follow
// the CLI error contract: a single "loctl: " prefix followed by the command
// usage, while help output stays unprefixed.
func TestFlagParseErrorsUseLoctlPrefix(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want string
	}{
		{"global unknown flag", []string{"--no-such-flag"}, "flag provided but not defined: -no-such-flag"},
		{"global missing value", []string{"--endpoint"}, "flag needs an argument: -endpoint"},
		{"global invalid value", []string{"--timeout", "banana", "health"}, `invalid value "banana" for flag -timeout`},
		{"convert unknown flag", []string{"convert", "--no-such-flag"}, "flag provided but not defined: -no-such-flag"},
		{"batch unknown flag", []string{"batch", "--no-such-flag"}, "flag provided but not defined: -no-such-flag"},
		{"serve unknown flag", []string{"serve", "--no-such-flag"}, "flag provided but not defined: -no-such-flag"},
		{"serve missing value", []string{"serve", "--listen"}, "flag needs an argument: -listen"},
		{"serve invalid value", []string{"serve", "--workers=abc"}, `invalid value "abc" for flag -workers`},
		{"filters unknown flag", []string{"filters", "--no-such-flag"}, "flag provided but not defined: -no-such-flag"},
		{"health unknown flag", []string{"health", "--no-such-flag"}, "flag provided but not defined: -no-such-flag"},
		{"version unknown flag", []string{"version", "--no-such-flag"}, "flag provided but not defined: -no-such-flag"},
		{"preview unknown flag", []string{"preview", "--no-such-flag"}, "flag provided but not defined: -no-such-flag"},
		{"extract unknown flag", []string{"extract", "--no-such-flag"}, "flag provided but not defined: -no-such-flag"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var code int

			stderr := captureStderr(t, func() { code = run(tc.args) })

			if code != exitUsage {
				t.Fatalf("run(%v) = %d, want %d", tc.args, code, exitUsage)
			}

			if !strings.HasPrefix(stderr, "loctl: ") {
				t.Fatalf("stderr = %q, want loctl prefix", stderr)
			}

			if strings.HasPrefix(stderr, "loctl: loctl:") {
				t.Fatalf("stderr = %q, has duplicated loctl prefix", stderr)
			}

			if !strings.Contains(stderr, tc.want) {
				t.Errorf("stderr = %q, want substring %q", stderr, tc.want)
			}

			if !strings.Contains(stderr, "Usage:") {
				t.Errorf("stderr = %q, want usage after parse error", stderr)
			}
		})
	}

	for _, args := range [][]string{{"--help"}, {"convert", "--help"}, {"serve", "-h"}} {
		var code int

		stderr := captureStderr(t, func() { code = run(args) })

		if code != exitOK {
			t.Errorf("run(%v) = %d, want %d", args, code, exitOK)
		}

		if strings.HasPrefix(stderr, "loctl: ") {
			t.Errorf("help for %v printed error prefix: %q", args, stderr)
		}

		if !strings.Contains(stderr, "Usage:") {
			t.Errorf("help for %v missing usage, got %q", args, stderr)
		}
	}
}

// TestHelpCommand verifies `loctl help` and `loctl help <command>`,
// as well as error handling for unknown commands.
func TestHelpCommand(t *testing.T) {
	tests := []struct {
		name     string
		args     []string
		wantCode int
		mustHave []string
	}{
		{
			name:     "global help",
			args:     []string{"help"},
			wantCode: exitOK,
			mustHave: []string{
				"Usage:\n  loctl [global flags] <command> [command flags]",
				"-h, --help",
				"help     [command]                     display help for a command",
				"--store-options",
			},
		},
		{
			name:     "help convert",
			args:     []string{"help", "convert"},
			wantCode: exitOK,
			mustHave: []string{
				"Usage:\n  loctl convert SRC DST [--format F] [flags]",
				"--store-options",
			},
		},
		{
			name:     "help batch",
			args:     []string{"help", "batch"},
			wantCode: exitOK,
			mustHave: []string{
				"Usage:\n  loctl batch (--format F | --filter N) [flags] FILE...",
				"--store-options",
			},
		},
		{
			name:     "help filters",
			args:     []string{"help", "filters"},
			wantCode: exitOK,
			mustHave: []string{"Usage:\n  loctl filters"},
		},
		{
			name:     "help capabilities alias",
			args:     []string{"help", "capabilities"},
			wantCode: exitOK,
			mustHave: []string{"Usage:\n  loctl filters"},
		},
		{
			name:     "help health",
			args:     []string{"help", "health"},
			wantCode: exitOK,
			mustHave: []string{
				"Usage:\n  loctl health",
				"Global flags such as -e/--endpoint and -t/--timeout must precede the",
			},
		},
		{
			name:     "help version",
			args:     []string{"help", "version"},
			wantCode: exitOK,
			mustHave: []string{
				"Usage:\n  loctl version",
				"never starts or connects to LibreOffice",
			},
		},
		{
			name:     "help help",
			args:     []string{"help", "help"},
			wantCode: exitOK,
			mustHave: []string{"Usage:\n  loctl help [command]"},
		},
		{
			name:     "help flag -h",
			args:     []string{"help", "-h"},
			wantCode: exitOK,
			mustHave: []string{"Usage:\n  loctl help [command]"},
		},
		{
			name:     "help flag --help",
			args:     []string{"help", "--help"},
			wantCode: exitOK,
			mustHave: []string{"Usage:\n  loctl help [command]"},
		},
		{
			name:     "help unknown command",
			args:     []string{"help", "unknown"},
			wantCode: exitUsage,
			mustHave: []string{
				`loctl: unknown command "unknown"`,
				"Usage:\n  loctl [global flags] <command> [command flags]",
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var code int

			out := captureStderr(t, func() {
				code = run(tc.args)
			})

			if code != tc.wantCode {
				t.Fatalf("run(%v) = %d, want %d", tc.args, code, tc.wantCode)
			}

			for _, exp := range tc.mustHave {
				if !strings.Contains(out, exp) {
					t.Errorf("output missing %q, got:\n%s", exp, out)
				}
			}
		})
	}
}

func TestHelpUsage(t *testing.T) {
	out := captureStderr(t, helpUsage)
	for _, exp := range []string{
		"Usage:\n  loctl help [command]",
		"-h, --help",
		"Display help for a command.",
	} {
		if !strings.Contains(out, exp) {
			t.Errorf("helpUsage output missing %q, got:\n%s", exp, out)
		}
	}
}

func TestCloseConverter(t *testing.T) {
	closeConverter(nil)

	stderr := captureStderr(t, func() {
		closeConverter(&fakeConverterClient{closeErr: errors.New("close failed")})
	})
	if stderr != "loctl: close failed\n" {
		t.Fatalf("stderr = %q, want loctl-prefixed close failure", stderr)
	}

	stderr = captureStderr(t, func() {
		closeConverter(&fakeConverterClient{})
	})
	if stderr != "" {
		t.Fatalf("stderr = %q, want empty for successful close", stderr)
	}
}

// invalidConfig is a config function that fails in loconvert.New before any
// runtime is started, letting the command error paths run without LibreOffice.
func invalidConfig() []loconvert.Option {
	return []loconvert.Option{loconvert.WithConfig(loconvert.Config{Mode: loconvert.Mode(99)})}
}

type fakeConverterClient struct {
	convertFn       func(context.Context, *loconvert.Request) (*loconvert.Result, error)
	convertStreamFn func(context.Context, <-chan *loconvert.Request) <-chan *loconvert.Result
	caps            *loconvert.Capabilities
	capsErr         error
	closeErr        error
	recorded        []*loconvert.Request // requests served by the default ConvertStream
}

func (f *fakeConverterClient) Convert(ctx context.Context, req *loconvert.Request) (*loconvert.Result, error) {
	if f.convertFn != nil {
		return f.convertFn(ctx, req)
	}
	return &loconvert.Result{InputPath: req.InputPath, OutputPath: req.OutputPath, FilterName: "writer_pdf_Export"}, nil
}

func (f *fakeConverterClient) ConvertStream(ctx context.Context, in <-chan *loconvert.Request) <-chan *loconvert.Result {
	if f.convertStreamFn != nil {
		return f.convertStreamFn(ctx, in)
	}

	out := make(chan *loconvert.Result)
	go func() {
		defer close(out)

		for req := range in {
			f.recorded = append(f.recorded, req)
			out <- &loconvert.Result{
				InputPath:  req.InputPath,
				OutputPath: req.OutputPath,
				FilterName: "writer_pdf_Export",
				Status:     loconvert.TaskSucceeded,
			}
		}
	}()
	return out
}

func (f *fakeConverterClient) Capabilities(context.Context) (*loconvert.Capabilities, error) {
	return f.caps, f.capsErr
}

func (f *fakeConverterClient) Close() error {
	return f.closeErr
}

func withMockConverter(t *testing.T, client cmdConverter) {
	t.Helper()

	orig := newConverter
	newConverter = func(context.Context, ...loconvert.Option) (cmdConverter, error) {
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

	defer func() {
		os.Stderr = origStderr
		_ = w.Close()
		_ = r.Close()
	}()

	fn()

	_ = w.Close()
	os.Stderr = origStderr

	var buf strings.Builder

	_, _ = io.Copy(&buf, r)

	return buf.String()
}
