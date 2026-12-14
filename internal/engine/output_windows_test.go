// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

//go:build windows

package engine

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// TestReplaceFileWindowsExistingTarget publishes a staged export onto a
// destination that already exists (AC-119). replaceFile must succeed and the
// destination must carry the new payload.
func TestReplaceFileWindowsExistingTarget(t *testing.T) {
	dir := t.TempDir()

	tmp := filepath.Join(dir, "export.tmp")
	dst := filepath.Join(dir, "out.pdf")

	writeFile(t, tmp, "new-payload")
	writeFile(t, dst, "old-payload")

	if err := replaceFile(tmp, dst); err != nil {
		t.Fatalf("replaceFile onto an existing target: %v", err)
	}

	got, err := os.ReadFile(dst) //nolint:gosec // path is a t.TempDir output of this test.
	if err != nil {
		t.Fatalf("read destination: %v", err)
	}

	if string(got) != "new-payload" {
		t.Fatalf("destination content = %q, want %q", got, "new-payload")
	}

	if _, err := os.Stat(tmp); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("staged temp %s survived the replace (err=%v)", tmp, err)
	}
}

func TestReplaceFileWindowsLockedTarget(t *testing.T) {
	dir := t.TempDir()
	tmp, dst := filepath.Join(dir, "new.tmp"), filepath.Join(dir, "out.pdf")
	writeFile(t, tmp, "new")
	writeFile(t, dst, "old")

	path, err := syscall.UTF16PtrFromString(dst)
	if err != nil {
		t.Fatal(err)
	}

	handle, err := syscall.CreateFile(path, syscall.GENERIC_READ, syscall.FILE_SHARE_READ, nil,
		syscall.OPEN_EXISTING, syscall.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}

	defer func() { _ = syscall.CloseHandle(handle) }()

	if replaceErr := replaceFile(tmp, dst); replaceErr == nil {
		t.Fatal("replacement succeeded while the target denied delete sharing")
	}

	data, err := os.ReadFile(dst)
	if err != nil || string(data) != "old" {
		t.Fatalf("failed replacement changed the target: %q, %v", data, err)
	}
}

// TestSyncDirWindows records the documented Windows degrade: syncDir returns
// nil because a directory cannot be opened as a file, so only the payload is
// fsynced before the rename and no directory entry is flushed afterwards
// (AC-119).
func TestSyncDirWindows(t *testing.T) {
	dir := t.TempDir()

	if err := syncDir(dir); err != nil {
		t.Fatalf("syncDir on Windows must degrade to nil, got %v", err)
	}

	t.Log("AC-119: syncDir returns nil on Windows: payload-only durability, no directory-entry fsync")
}

// writeFile is a small helper for the Windows-only output tests.
func writeFile(t *testing.T, path, content string) {
	t.Helper()

	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}
