// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"
)

func TestSyncHelpers(t *testing.T) {
	dir := t.TempDir()

	path := filepath.Join(dir, "data")
	if err := os.WriteFile(path, []byte("payload"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}

	if err := syncFile(path); err != nil {
		t.Fatalf("syncFile: %v", err)
	}

	if err := syncFile(filepath.Join(dir, "missing")); err == nil {
		t.Fatal("syncFile accepted a missing file")
	}

	if runtime.GOOS != "windows" {
		if err := syncDir(dir); err != nil {
			t.Fatalf("syncDir: %v", err)
		}

		if err := syncDir(filepath.Join(dir, "missing-dir")); err == nil {
			t.Fatal("syncDir accepted a missing directory")
		}
	}
}

func TestReplaceFileMissingTemp(t *testing.T) {
	dir := t.TempDir()

	if err := replaceFile(filepath.Join(dir, "missing"), filepath.Join(dir, "final")); err == nil {
		t.Fatal("replaceFile accepted a missing temp file")
	}
}

func TestUnsupportedSync(t *testing.T) {
	for _, err := range []error{
		syscall.EINVAL,
		syscall.EOPNOTSUPP,
		syscall.ENOTSUP,
		fmt.Errorf("wrapped: %w", syscall.EINVAL),
	} {
		if !unsupportedSync(err) {
			t.Fatalf("unsupportedSync(%v) = false, want true", err)
		}
	}

	if unsupportedSync(errors.New("disk I/O error")) {
		t.Fatal("unsupportedSync accepted an unrelated error")
	}
}
