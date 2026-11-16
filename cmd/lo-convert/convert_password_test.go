// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestResolveConvertPasswordSources covers the flag / file / environment
// precedence and the mutual-exclusion rule (C-M5: keep secrets out of the
// process list and shell history).
func TestResolveConvertPasswordSources(t *testing.T) {
	t.Setenv("LO_PASSWORD", "from-env")

	if got, err := resolveConvertPassword("from-flag", ""); err != nil || got != "from-flag" {
		t.Fatalf("flag source = %q / %v", got, err)
	}

	if got, err := resolveConvertPassword("", ""); err != nil || got != "from-env" {
		t.Fatalf("env source = %q / %v", got, err)
	}

	path := filepath.Join(t.TempDir(), "pw.txt")
	if err := os.WriteFile(path, []byte("from-file\r\nsecond line ignored\n"), 0o600); err != nil {
		t.Fatalf("write password file: %v", err)
	}

	if got, err := resolveConvertPassword("", path); err != nil || got != "from-file" {
		t.Fatalf("file source = %q / %v", got, err)
	}

	if _, err := resolveConvertPassword("from-flag", path); err == nil {
		t.Fatal("--password with --password-file must be rejected")
	}
}

// TestResolveConvertPasswordStdin checks the '-' form reads the first line
// from stdin.
func TestResolveConvertPasswordStdin(t *testing.T) {
	path := filepath.Join(t.TempDir(), "stdin.txt")
	if err := os.WriteFile(path, []byte("from-stdin\n"), 0o600); err != nil {
		t.Fatalf("write stdin stand-in: %v", err)
	}

	f, err := os.Open(path) //nolint:gosec // test-controlled path.
	if err != nil {
		t.Fatalf("open stdin stand-in: %v", err)
	}

	orig := os.Stdin
	os.Stdin = f

	t.Cleanup(func() {
		os.Stdin = orig
		_ = f.Close()
	})

	if got, err := resolveConvertPassword("", "-"); err != nil || got != "from-stdin" {
		t.Fatalf("stdin source = %q / %v", got, err)
	}
}

// TestResolveConvertPasswordNoLeak checks error messages never echo the
// password value itself.
func TestResolveConvertPasswordNoLeak(t *testing.T) {
	secret := "do-not-echo-me"

	_, err := resolveConvertPassword(secret, "/nonexistent/password-file")
	if err == nil {
		t.Fatal("mutually exclusive sources must fail")
	}

	if strings.Contains(err.Error(), secret) {
		t.Fatalf("error leaked the password: %v", err)
	}

	_, err = resolveConvertPassword("", "/nonexistent/password-file")
	if err == nil || strings.Contains(err.Error(), secret) {
		t.Fatalf("missing-file error = %v", err)
	}
}

// TestConvertPasswordFileMissing checks the CLI rejects an unreadable
// password file before contacting LibreOffice.
func TestConvertPasswordFileMissing(t *testing.T) {
	code := run([]string{"convert", "a.docx", "a.pdf", "--format", "pdf", "--password-file", "/nonexistent/pw"})
	if code != exitUsage {
		t.Fatalf("run(convert with missing password file) = %d, want %d", code, exitUsage)
	}
}
