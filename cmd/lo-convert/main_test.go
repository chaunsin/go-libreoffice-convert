// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"errors"
	"io"
	"os"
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
		})
	}
}

func TestGlobalUsage(t *testing.T) {
	out := captureStderr(t, func() {
		usage(nil)
	})

	for _, exp := range []string{
		"Usage:\n  lo-convert [global flags] <command> [command flags]",
		"-e, --endpoint",
		"-t, --timeout",
		"-v, --version",
		"-h, --help",
		"convert  SRC DST --format F [flags]",
		"batch    --format F [flags] FILE...",
		"filters",
		"health",
		"version",
		"help     [command]",
	} {
		if !strings.Contains(out, exp) {
			t.Errorf("global usage output missing %q, got:\n%s", exp, out)
		}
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
