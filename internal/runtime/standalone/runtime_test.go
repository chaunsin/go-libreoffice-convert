// Copyright (c) 2024-2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package standalone

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestNewDefaultsAndClose(t *testing.T) {
	exe := fakeExecutable(t)
	runtimeDir := t.TempDir()

	r, err := New(Config{Executable: exe, RuntimeDir: runtimeDir})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	if r.cfg.WorkerCount != 1 {
		t.Errorf("default WorkerCount = %d, want 1", r.cfg.WorkerCount)
	}

	if r.cfg.StartupTimeout != 30*time.Second {
		t.Errorf("default StartupTimeout = %v, want 30s", r.cfg.StartupTimeout)
	}

	if r.cfg.ShutdownTimeout != 10*time.Second {
		t.Errorf("default ShutdownTimeout = %v, want 10s", r.cfg.ShutdownTimeout)
	}

	if r.Transport() == nil {
		t.Error("Transport() is nil")
	}

	if len(r.Endpoints()) != 0 {
		t.Errorf("Endpoints() before Start = %v, want empty", r.Endpoints())
	}

	entries, err := os.ReadDir(runtimeDir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("session dir not created under RuntimeDir: %v (%d entries)", err, len(entries))
	}

	sessionDir := r.sessionDir
	if err := r.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	if _, err := os.Stat(sessionDir); !os.IsNotExist(err) {
		t.Fatalf("session dir not removed on Close: %v", err)
	}

	if err := r.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
}

func TestNewExecutableNotFound(t *testing.T) {
	if _, err := New(Config{Executable: "/nonexistent/soffice-xyz"}); err == nil {
		t.Fatal("missing executable accepted")
	}
}

// fakeExecutable writes a stand-in soffice so New's discovery and directory
// setup can be tested without launching LibreOffice (Start is not called).
func fakeExecutable(t *testing.T) string {
	t.Helper()

	exe := filepath.Join(t.TempDir(), "soffice")
	if err := os.WriteFile(exe, []byte("#!/bin/sh\n"), 0o700); err != nil { //nolint:gosec // G306: the stand-in needs the execute bit so discovery accepts it.
		t.Fatalf("write fake executable: %v", err)
	}
	return exe
}
