// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"strings"
	"testing"
)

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

// TestHelpCommand verifies `lo-convert help` and `lo-convert help <command>`,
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
				"Usage:\n  lo-convert [global flags] <command> [command flags]",
				"-h, --help",
				"help     [command]                    display help for a command",
			},
		},
		{
			name:     "help convert",
			args:     []string{"help", "convert"},
			wantCode: exitOK,
			mustHave: []string{"Usage:\n  lo-convert convert SRC DST --format F [flags]"},
		},
		{
			name:     "help batch",
			args:     []string{"help", "batch"},
			wantCode: exitOK,
			mustHave: []string{"Usage:\n  lo-convert batch --format F [flags] FILE..."},
		},
		{
			name:     "help filters",
			args:     []string{"help", "filters"},
			wantCode: exitOK,
			mustHave: []string{"Usage:\n  lo-convert filters"},
		},
		{
			name:     "help capabilities alias",
			args:     []string{"help", "capabilities"},
			wantCode: exitOK,
			mustHave: []string{"Usage:\n  lo-convert filters"},
		},
		{
			name:     "help health",
			args:     []string{"help", "health"},
			wantCode: exitOK,
			mustHave: []string{
				"Usage:\n  lo-convert health",
				"Global flags such as -e/--endpoint and -t/--timeout must precede the",
			},
		},
		{
			name:     "help version",
			args:     []string{"help", "version"},
			wantCode: exitOK,
			mustHave: []string{
				"Usage:\n  lo-convert version",
				"Global flags such as -e/--endpoint must precede the subcommand",
			},
		},
		{
			name:     "help help",
			args:     []string{"help", "help"},
			wantCode: exitOK,
			mustHave: []string{"Usage:\n  lo-convert help [command]"},
		},
		{
			name:     "help flag -h",
			args:     []string{"help", "-h"},
			wantCode: exitOK,
			mustHave: []string{"Usage:\n  lo-convert help [command]"},
		},
		{
			name:     "help flag --help",
			args:     []string{"help", "--help"},
			wantCode: exitOK,
			mustHave: []string{"Usage:\n  lo-convert help [command]"},
		},
		{
			name:     "help unknown command",
			args:     []string{"help", "unknown"},
			wantCode: exitUsage,
			mustHave: []string{
				`lo-convert: unknown command "unknown"`,
				"Usage:\n  lo-convert [global flags] <command> [command flags]",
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
		"Usage:\n  lo-convert help [command]",
		"-h, --help",
		"Display help for a command.",
	} {
		if !strings.Contains(out, exp) {
			t.Errorf("helpUsage output missing %q, got:\n%s", exp, out)
		}
	}
}
