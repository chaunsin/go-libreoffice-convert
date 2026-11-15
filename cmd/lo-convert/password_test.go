// Copyright (c) 2024-2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"os"
	"path/filepath"
	"testing"
)

// TestResolvePasswords covers per-file password mapping, including the empty
// entries used for unencrypted files in a mixed batch.
func TestResolvePasswords(t *testing.T) {
	got, err := resolvePasswords("alpha,,gamma", "", 3)
	if err != nil {
		t.Fatalf("resolvePasswords: %v", err)
	}

	want := []string{"alpha", "", "gamma"}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("password[%d] = %q, want %q", i, got[i], want[i])
		}
	}

	plain, err := resolvePasswords("", "", 2)
	if err != nil || len(plain) != 2 || plain[0] != "" || plain[1] != "" {
		t.Fatalf("no-spec result = %v / %v", plain, err)
	}

	if _, err := resolvePasswords("a,b", "", 3); err == nil {
		t.Fatal("a mismatched --passwords count must be rejected")
	}
}

// TestResolvePasswordsFile checks the line-based form (commas allowed, CRLF
// tolerated, empty line means no password).
func TestResolvePasswordsFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "passwords.txt")

	content := "alpha,with,commas\r\n\r\nbeta\r\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write password file: %v", err)
	}

	got, err := resolvePasswords("", path, 3)
	if err != nil {
		t.Fatalf("resolvePasswords(file): %v", err)
	}

	want := []string{"alpha,with,commas", "", "beta"}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("password[%d] = %q, want %q", i, got[i], want[i])
		}
	}

	if _, err := resolvePasswords("", path, 2); err == nil {
		t.Fatal("a mismatched line count must be rejected")
	}
}

// TestBatchPasswordsMutuallyExclusive verifies the CLI rejects both forms at
// once without contacting LibreOffice.
func TestBatchPasswordsMutuallyExclusive(t *testing.T) {
	path := filepath.Join(t.TempDir(), "passwords.txt")
	if err := os.WriteFile(path, []byte("a\n"), 0o600); err != nil {
		t.Fatalf("write password file: %v", err)
	}

	code := run([]string{"batch", "--format", "pdf", "--passwords", "a", "--password-file", path, "a.docx"})
	if code != exitUsage {
		t.Fatalf("run(batch with both password forms) = %d, want %d", code, exitUsage)
	}
}
