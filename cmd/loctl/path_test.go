// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestExpandPath(t *testing.T) {
	mockHome := filepath.Join(string(filepath.Separator), "mock", "home", "user")
	mockHomeFn := makeMockHome(mockHome, nil)

	tests := []struct {
		name      string
		input     string
		want      string
		wantErrIs error
		wantErr   string
	}{
		{
			name:  "empty path",
			input: "",
			want:  "",
		},
		{
			name:  "standard relative path",
			input: "test.docx",
			want:  "test.docx",
		},
		{
			name:  "dot-slash relative path",
			input: "./docs/test.docx",
			want:  filepath.Clean("docs/test.docx"),
		},
		{
			name:  "parent relative path",
			input: "../test.docx",
			want:  filepath.Clean("../test.docx"),
		},
		{
			name:  "absolute path",
			input: filepath.Join(string(filepath.Separator), "var", "tmp", "test.docx"),
			want:  filepath.Join(string(filepath.Separator), "var", "tmp", "test.docx"),
		},
		{
			name:  "tilde alone",
			input: "~",
			want:  mockHome,
		},
		{
			name:  "tilde slash alone",
			input: "~/",
			want:  mockHome,
		},
		{
			name:  "tilde slash subpath",
			input: "~/docs/test.docx",
			want:  filepath.Join(mockHome, "docs", "test.docx"),
		},
		{
			name:  "tilde slash with redundant dots and slashes",
			input: "~//docs/./sub/../test.docx",
			want:  filepath.Join(mockHome, "docs", "test.docx"),
		},
		{
			name:  "tilde backslash subpath",
			input: `~\docs\test.docx`,
			want:  filepath.Join(mockHome, "docs", "test.docx"),
		},
		{
			name:      "security forbidden: ~root",
			input:     "~root",
			wantErrIs: errUserExpansionForbidden,
		},
		{
			name:      "security forbidden: ~root/sensitive.docx",
			input:     "~root/sensitive.docx",
			wantErrIs: errUserExpansionForbidden,
		},
		{
			name:      "security forbidden: ~admin",
			input:     "~admin",
			wantErrIs: errUserExpansionForbidden,
		},
		{
			name:      "security forbidden: ~alice/docs/a.docx",
			input:     "~alice/docs/a.docx",
			wantErrIs: errUserExpansionForbidden,
		},
		{
			name:      "security forbidden: ~../../etc/passwd",
			input:     "~../../etc/passwd",
			wantErrIs: errUserExpansionForbidden,
		},
		{
			name:      "security forbidden: ~tempfile.docx",
			input:     "~tempfile.docx",
			wantErrIs: errUserExpansionForbidden,
			wantErr:   "use ./~tempfile.docx for a relative path",
		},
		{
			name:  "literal tilde in relative path is allowed",
			input: "./~tempfile.docx",
			want:  filepath.Clean("./~tempfile.docx"),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := expandPathWithHome(tc.input, mockHomeFn)
			switch {
			case tc.wantErrIs != nil:
				if err == nil {
					t.Fatalf("expandPathWithHome(%q) returned nil error, want %v", tc.input, tc.wantErrIs)
				}

				if !errors.Is(err, tc.wantErrIs) {
					t.Fatalf("expandPathWithHome(%q) err = %v, want errors.Is %v", tc.input, err, tc.wantErrIs)
				}
			case tc.wantErr != "":
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("expandPathWithHome(%q) err = %v, want substring %q", tc.input, err, tc.wantErr)
				}
			default:
				if err != nil {
					t.Fatalf("expandPathWithHome(%q) unexpected err: %v", tc.input, err)
				}

				if got != tc.want {
					t.Fatalf("expandPathWithHome(%q) = %q, want %q", tc.input, got, tc.want)
				}
			}
		})
	}
}

func TestExpandPathHomeError(t *testing.T) {
	homeErr := errors.New("cannot determine home")
	failingHomeFn := makeMockHome("", homeErr)

	for _, input := range []string{"~", "~/docs/test.docx"} {
		_, err := expandPathWithHome(input, failingHomeFn)
		if err == nil {
			t.Fatalf("expandPathWithHome(%q) with failing home expected error, got nil", input)
		}

		if !errors.Is(err, homeErr) {
			t.Fatalf("expandPathWithHome(%q) expected error wrapping %v, got %v", input, homeErr, err)
		}
	}
}

func TestExpandPathRealHome(t *testing.T) {
	realHome, err := os.UserHomeDir()
	if err != nil {
		t.Skip("skipping real home test: os.UserHomeDir() failed:", err)
	}

	got, err := expandPath("~/test.docx")
	if err != nil {
		t.Fatalf("expandPath(~/test.docx) error: %v", err)
	}

	want := filepath.Join(realHome, "test.docx")
	if got != want {
		t.Fatalf("expandPath(~/test.docx) = %q, want %q", got, want)
	}
}

func TestSameFile(t *testing.T) {
	dir := t.TempDir()

	src := filepath.Join(dir, "src.docx")
	if err := os.WriteFile(src, []byte("x"), 0o600); err != nil {
		t.Fatalf("write src: %v", err)
	}

	if !sameFile(src, src) {
		t.Error("identical path not detected")
	}

	if sameFile(src, filepath.Join(dir, "dst.pdf")) {
		t.Error("distinct files detected as same")
	}

	hard := filepath.Join(dir, "hard.pdf")
	if err := os.Link(src, hard); err != nil {
		t.Fatalf("link: %v", err)
	}

	if !sameFile(src, hard) {
		t.Error("hard link not detected")
	}

	sym := filepath.Join(dir, "sym.pdf")
	if err := os.Symlink(src, sym); err != nil {
		t.Fatalf("symlink: %v", err)
	}

	if !sameFile(src, sym) {
		t.Error("symlink not detected")
	}

	// A missing source with an identical destination string (batch filter-only).
	missing := filepath.Join(dir, "rawdata")
	if !sameFile(missing, missing) {
		t.Error("identical missing path not detected")
	}

	// A symlinked directory with a missing leaf resolves to the same location.
	alias := filepath.Join(dir, "alias")
	if err := os.Symlink(dir, alias); err != nil {
		t.Fatalf("symlink dir: %v", err)
	}

	if !sameFile(missing, filepath.Join(alias, "rawdata")) {
		t.Error("symlinked directory not detected for missing leaf")
	}
}

func makeMockHome(home string, err error) func() (string, error) {
	return func() (string, error) {
		return home, err
	}
}
