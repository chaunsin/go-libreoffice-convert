// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	loconvert "github.com/chaunsin/go-libreoffice-convert"
)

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
				return cmdConvert([]string{"--format", "pdf", src, filepath.Join(outDir, "out.pdf")}, invalidConfig, ctx)
			},
			want: exitUsage,
		},
		{
			name: "batch",
			run: func() int {
				return cmdBatch([]string{"--format", "pdf", "--outdir", outDir, src}, invalidConfig, ctx)
			},
			want: exitUsage,
		},
		{
			name: "filters",
			run:  func() int { return cmdFilters(nil, invalidConfig, ctx) },
			want: exitUsage,
		},
		{
			name: "health",
			run:  func() int { return cmdHealth(nil, invalidConfig, ctx) },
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
	// An unreachable endpoint must not turn `version` into a failure: the
	// build identity is still printed and the command exits zero.
	if got := cmdVersion(nil, "127.0.0.1:1", time.Millisecond, context.Background()); got != exitOK {
		t.Fatalf("exit = %d, want %d", got, exitOK)
	}
}

func TestCliConfigAndDefaultCtx(t *testing.T) {
	cfg := cliConfig("127.0.0.1:2002", 5*time.Second)
	if cfg.Mode != loconvert.ModeRemote || len(cfg.Remote.Endpoints) != 1 {
		t.Fatalf("cliConfig = %+v", cfg)
	}

	if cfg.Remote.Endpoints[0].Address != "127.0.0.1:2002" || cfg.Timeout.TaskTimeout != 5*time.Second {
		t.Fatalf("cliConfig = %+v", cfg)
	}

	ctx, cancel := defaultCtx(context.Background())
	defer cancel()

	deadline, ok := ctx.Deadline()
	if !ok || time.Until(deadline) <= 0 {
		t.Fatalf("defaultCtx deadline = %v, ok = %v", deadline, ok)
	}
}

// invalidConfig is a config function that fails in loconvert.New before any
// runtime is started, letting the command error paths run without LibreOffice.
func invalidConfig() []loconvert.Option {
	return []loconvert.Option{loconvert.WithConfig(loconvert.Config{Mode: loconvert.Mode(99)})}
}
