// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

//go:build windows

package engine

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// TestReplaceFileWindowsExistingTarget publishes a staged export onto a
// destination that already exists (AC-119). replaceFile must succeed and the
// destination must carry the new payload. The bare os.Rename probe records
// whether the remove-then-rename fallback in replaceFile is reachable at all
// on this Go/Windows build: Go renames with MoveFileEx(MOVEFILE_REPLACE_EXISTING),
// which is expected to replace silently instead of returning os.ErrExist.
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

	// AC-119 reachability evidence for the remove-then-rename fallback.
	probeTmp := filepath.Join(dir, "probe.tmp")
	probeDst := filepath.Join(dir, "probe.pdf")

	writeFile(t, probeTmp, "probe-new")
	writeFile(t, probeDst, "probe-old")

	switch err := os.Rename(probeTmp, probeDst); {
	case err == nil:
		t.Log("AC-119: bare os.Rename replaced an existing target without error; " +
			"the os.ErrExist fallback branch in replaceFile is NOT reachable on this build")
	case errors.Is(err, os.ErrExist):
		t.Log("AC-119: bare os.Rename returned os.ErrExist; " +
			"the remove-then-rename fallback branch in replaceFile IS reachable")
	default:
		t.Logf("AC-119: bare os.Rename returned %v (neither nil nor os.ErrExist)", err)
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
