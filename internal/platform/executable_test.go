// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package platform

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestDiscoverExecutableExplicitValid(t *testing.T) {
	dir := t.TempDir()
	exe := createFakeExecutable(t, dir, "fake-soffice", 0o755)

	path, err := DiscoverExecutable(exe)
	if err != nil {
		t.Fatalf("DiscoverExecutable(%q) unexpected error: %v", exe, err)
	}

	if path != exe {
		t.Errorf("DiscoverExecutable(%q) = %q, want %q", exe, path, exe)
	}

	aliasPath, err := FindExecutable(exe)
	if err != nil {
		t.Fatalf("FindExecutable(%q) unexpected error: %v", exe, err)
	}

	if aliasPath != exe {
		t.Errorf("FindExecutable(%q) = %q, want %q", exe, aliasPath, exe)
	}
}

func TestDiscoverExecutableExplicitNotFound(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "nonexistent-soffice")

	_, err := DiscoverExecutable(missing)
	if err == nil {
		t.Fatalf("DiscoverExecutable(%q) expected error, got nil", missing)
	}

	if errors.Is(err, ErrNotFound) {
		t.Errorf("DiscoverExecutable(%q) returned ErrNotFound, want os.ErrNotExist/stat error", missing)
	}
}

func TestDiscoverExecutableExplicitDirectory(t *testing.T) {
	dir := t.TempDir()

	_, err := DiscoverExecutable(dir)
	if err == nil {
		t.Fatalf("DiscoverExecutable(%q) expected error for directory, got nil", dir)
	}

	if !strings.Contains(err.Error(), "is a directory") {
		t.Errorf("expected 'is a directory' error, got %v", err)
	}
}

func TestDiscoverExecutableExplicitNotExecutable(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("executable bit checks are not meaningful on Windows")
	}

	dir := t.TempDir()
	nonExec := createFakeExecutable(t, dir, "not-exec", 0o644)

	_, err := DiscoverExecutable(nonExec)
	if err == nil {
		t.Fatalf("DiscoverExecutable(%q) expected error for non-executable file, got nil", nonExec)
	}

	if !strings.Contains(err.Error(), "is not executable") {
		t.Errorf("expected 'is not executable' error, got %v", err)
	}
}

func TestDiscoverExecutableEnvLOExecutable(t *testing.T) {
	isolateEnv(t)

	dir := t.TempDir()
	exe := createFakeExecutable(t, dir, "soffice-lo", 0o755)

	t.Setenv("LO_EXECUTABLE", exe)

	path, err := DiscoverExecutable("")
	if err != nil {
		t.Fatalf("DiscoverExecutable(\"\") with LO_EXECUTABLE unexpected error: %v", err)
	}

	if path != exe {
		t.Errorf("DiscoverExecutable(\"\") = %q, want %q", path, exe)
	}
}

func TestDiscoverExecutableEnvSOFFICE(t *testing.T) {
	isolateEnv(t)

	dir := t.TempDir()
	exe := createFakeExecutable(t, dir, "soffice-env", 0o755)

	t.Setenv("SOFFICE", exe)

	path, err := DiscoverExecutable("")
	if err != nil {
		t.Fatalf("DiscoverExecutable(\"\") with SOFFICE unexpected error: %v", err)
	}

	if path != exe {
		t.Errorf("DiscoverExecutable(\"\") = %q, want %q", path, exe)
	}
}

func TestDiscoverExecutableEnvPriority(t *testing.T) {
	isolateEnv(t)

	dir := t.TempDir()
	exe1 := createFakeExecutable(t, dir, "soffice-primary", 0o755)
	exe2 := createFakeExecutable(t, dir, "soffice-secondary", 0o755)

	t.Setenv("LO_EXECUTABLE", exe1)
	t.Setenv("SOFFICE", exe2)

	path, err := DiscoverExecutable("")
	if err != nil {
		t.Fatalf("DiscoverExecutable(\"\") unexpected error: %v", err)
	}

	if path != exe1 {
		t.Errorf("DiscoverExecutable(\"\") = %q, want %q (LO_EXECUTABLE should have priority)", path, exe1)
	}
}

func TestDiscoverExecutableEnvFallback(t *testing.T) {
	isolateEnv(t)

	dir := t.TempDir()
	badExe := filepath.Join(dir, "missing")
	goodExe := createFakeExecutable(t, dir, "soffice-fallback", 0o755)

	t.Setenv("LO_EXECUTABLE", badExe)
	t.Setenv("SOFFICE", goodExe)

	path, err := DiscoverExecutable("")
	if err != nil {
		t.Fatalf("DiscoverExecutable(\"\") unexpected error: %v", err)
	}

	if path != goodExe {
		t.Errorf("DiscoverExecutable(\"\") = %q, want %q (should fall back to SOFFICE)", path, goodExe)
	}
}

func TestDiscoverExecutablePATH(t *testing.T) {
	isolateEnv(t)

	dir := t.TempDir()

	name := "soffice"
	if runtime.GOOS == "windows" {
		name = "soffice.exe"
	}

	exe := createFakeExecutable(t, dir, name, 0o755)

	t.Setenv("PATH", dir)

	path, err := DiscoverExecutable("")
	if err != nil {
		t.Fatalf("DiscoverExecutable(\"\") via PATH unexpected error: %v", err)
	}

	if path != exe {
		t.Errorf("DiscoverExecutable(\"\") via PATH = %q, want %q", path, exe)
	}
}

func TestDiscoverExecutableDefaultPaths(t *testing.T) {
	isolateEnv(t)

	dir := t.TempDir()
	mockExe := createFakeExecutable(t, dir, "mock-default-soffice", 0o755)

	orig := defaultPathsFunc
	defaultPathsFunc = func() []string {
		return []string{filepath.Join(dir, "nonexistent"), mockExe}
	}

	t.Cleanup(func() {
		defaultPathsFunc = orig
	})

	path, err := DiscoverExecutable("")
	if err != nil {
		t.Fatalf("DiscoverExecutable(\"\") via defaultPaths unexpected error: %v", err)
	}

	if path != mockExe {
		t.Errorf("DiscoverExecutable(\"\") = %q, want %q", path, mockExe)
	}
}

func TestDiscoverExecutableNotFound(t *testing.T) {
	isolateEnv(t)

	orig := defaultPathsFunc
	defaultPathsFunc = func() []string {
		return []string{filepath.Join(t.TempDir(), "none1"), filepath.Join(t.TempDir(), "none2")}
	}

	t.Cleanup(func() {
		defaultPathsFunc = orig
	})

	path, err := DiscoverExecutable("")
	if err == nil {
		t.Fatalf("DiscoverExecutable(\"\") expected ErrNotFound, got path %q", path)
	}

	if !errors.Is(err, ErrNotFound) {
		t.Errorf("expected errors.Is(err, ErrNotFound), got %v", err)
	}

	if !errors.Is(err, ErrExecutableNotFound) {
		t.Errorf("expected errors.Is(err, ErrExecutableNotFound), got %v", err)
	}
}

func TestDefaultPathsForOS(t *testing.T) {
	paths := defaultPaths()
	if len(paths) == 0 {
		t.Fatal("defaultPaths() returned an empty slice")
	}

	switch runtime.GOOS {
	case "darwin":
		found := false

		for _, p := range paths {
			if strings.Contains(p, "LibreOffice.app") {
				found = true

				break
			}
		}

		if !found {
			t.Errorf("defaultPaths() on darwin = %v, expected LibreOffice.app", paths)
		}
	case "windows":
		found := false

		for _, p := range paths {
			if strings.Contains(p, "LibreOffice") {
				found = true

				break
			}
		}

		if !found {
			t.Errorf("defaultPaths() on windows = %v, expected LibreOffice", paths)
		}
	default:
		found := false

		for _, p := range paths {
			if strings.HasSuffix(p, "/soffice") {
				found = true

				break
			}
		}

		if !found {
			t.Errorf("defaultPaths() on unix/linux = %v, expected /soffice", paths)
		}
	}
}

func createFakeExecutable(t *testing.T, dir, name string, perm os.FileMode) string {
	t.Helper()

	target := filepath.Join(dir, name)

	content := []byte("#!/bin/sh\nexit 0\n")
	if runtime.GOOS == "windows" {
		content = []byte("exit /b 0\r\n")
	}

	if err := os.WriteFile(target, content, perm); err != nil {
		t.Fatalf("write executable fixture %s: %v", target, err)
	}

	return target
}

func isolateEnv(t *testing.T) {
	t.Helper()

	t.Setenv("LO_EXECUTABLE", "")
	t.Setenv("SOFFICE", "")
	t.Setenv("PATH", t.TempDir())
}
