// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package standalone

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	stdruntime "runtime"
	"slices"
	"strings"
	"sync"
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

	if r.cfg.Logger == nil {
		t.Error("default Logger is nil")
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

func TestNewForcesBaseDirPrivate(t *testing.T) {
	if stdruntime.GOOS == "windows" {
		t.Skip("POSIX permission bits are not meaningful on Windows")
	}

	exe := fakeExecutable(t)
	base := filepath.Join(t.TempDir(), "base")

	if err := os.MkdirAll(base, 0o755); err != nil { //nolint:gosec // G301: deliberately loose pre-existing dir to prove New tightens it.
		t.Fatalf("create base dir: %v", err)
	}

	r, err := New(Config{Executable: exe, RuntimeDir: base})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	defer func() { _ = r.Close() }()

	info, err := os.Stat(base)
	if err != nil {
		t.Fatalf("stat base dir: %v", err)
	}

	if perm := info.Mode().Perm(); perm != 0o700 {
		t.Fatalf("base dir perm = %o, want 0700", perm)
	}
}

func TestStartCascadeCleanupOnWaitReadyExit(t *testing.T) {
	if stdruntime.GOOS == "windows" {
		t.Skip("fakeExecutable is a POSIX shell script and cannot run on Windows")
	}

	exe := fakeExecutable(t)

	r, err := New(Config{
		Executable:     exe,
		RuntimeDir:     t.TempDir(),
		WorkerCount:    1,
		StartupTimeout: 50 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	sessionDir := r.sessionDir

	err = r.Start(context.Background())
	if err == nil {
		t.Fatal("expected Start to fail when executable exits before listening")
	}

	// Verify cascade cleanup removed sessionDir
	if _, statErr := os.Stat(sessionDir); !os.IsNotExist(statErr) {
		t.Fatalf("sessionDir %s not removed during cascade cleanup: %v", sessionDir, statErr)
	}
}

func TestStartCascadeCleanupOnStartProcessFailure(t *testing.T) {
	dirExe := t.TempDir()

	sessionDir := filepath.Join(t.TempDir(), "session")
	if err := os.MkdirAll(sessionDir, 0o700); err != nil {
		t.Fatalf("mkdir sessionDir: %v", err)
	}

	r := &Runtime{
		exe:        dirExe,
		sessionDir: sessionDir,
		stopCh:     make(chan struct{}),
		cfg: Config{
			WorkerCount:    1,
			StartupTimeout: 50 * time.Millisecond,
		},
	}

	err := r.Start(context.Background())
	if err == nil {
		t.Fatal("expected Start to fail when executable is a directory")
	}

	if _, statErr := os.Stat(sessionDir); !os.IsNotExist(statErr) {
		t.Fatalf("sessionDir %s not removed on cascade cleanup: %v", sessionDir, statErr)
	}
}

func TestStartCascadeCleanupOnMakeWorkerDirsFailure(t *testing.T) {
	fileAsDir := filepath.Join(t.TempDir(), "not_a_dir")
	if err := os.WriteFile(fileAsDir, []byte("x"), 0o600); err != nil {
		t.Fatalf("write file: %v", err)
	}

	r := &Runtime{
		exe:        fakeExecutable(t),
		sessionDir: fileAsDir,
		stopCh:     make(chan struct{}),
		cfg: Config{
			WorkerCount:    1,
			StartupTimeout: 50 * time.Millisecond,
		},
	}

	err := r.Start(context.Background())
	if err == nil {
		t.Fatal("expected Start to fail when sessionDir is a file")
	}
}

func TestWaitReadyEarlyExit(t *testing.T) {
	p := &process{
		done: make(chan struct{}),
	}
	close(p.done)

	err := waitReady(context.Background(), p, 0, 100*time.Millisecond)
	if !errors.Is(err, ErrProcessExited) {
		t.Fatalf("waitReady error = %v, want ErrProcessExited", err)
	}

	if !strings.Contains(err.Error(), "soffice exited before listening") {
		t.Fatalf("waitReady error = %v, want exited-before-listening detail", err)
	}
}

func TestWaitReadyContextCanceled(t *testing.T) {
	p := &process{
		done: make(chan struct{}),
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	err := waitReady(ctx, p, 0, 100*time.Millisecond)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("waitReady error = %v, want context.Canceled", err)
	}
}

func TestRuntimeEndpoints(t *testing.T) {
	r := &Runtime{
		workers: []*worker{
			{port: 2002},
			{port: 2003},
		},
	}

	endpoints := r.Endpoints()
	if len(endpoints) != 2 || endpoints[0] != "127.0.0.1:2002" || endpoints[1] != "127.0.0.1:2003" {
		t.Fatalf("unexpected endpoints: %v", endpoints)
	}
}

func TestNewProfileDirAndDefaultDir(t *testing.T) {
	exe := fakeExecutable(t)
	profileDir := filepath.Join(t.TempDir(), "profile")

	r, err := New(Config{Executable: exe, ProfileDir: profileDir})
	if err != nil {
		t.Fatalf("New with ProfileDir: %v", err)
	}

	_ = r.Close()

	r2, err := New(Config{Executable: exe})
	if err != nil {
		t.Fatalf("New with default dir: %v", err)
	}

	_ = r2.Close()
}

func TestStartProcessLogDirError(t *testing.T) {
	dirs := workerDirs{
		profile: t.TempDir(),
		tmp:     t.TempDir(),
		logs:    filepath.Join(t.TempDir(), "nonexistent", "subdir"),
	}
	if _, err := startProcess(fakeExecutable(t), 12345, dirs); err == nil {
		t.Fatal("expected error with nonexistent log dir, got nil")
	}
}

func TestNewMkdirAllFailure(t *testing.T) {
	exe := fakeExecutable(t)

	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatalf("write file: %v", err)
	}

	invalidBase := filepath.Join(file, "sub")
	if _, err := New(Config{Executable: exe, RuntimeDir: invalidBase}); err == nil {
		t.Fatal("expected New to fail when MkdirAll fails")
	}
}

func TestSecureBaseDirNotExist(t *testing.T) {
	if err := secureBaseDir("/nonexistent/base/dir"); err == nil {
		t.Fatal("expected error for nonexistent base dir, got nil")
	}
}

func TestRuntimeStartRejectsRepeatAndClosed(t *testing.T) {
	r, newErr := New(Config{Executable: fakeExecutable(t), RuntimeDir: t.TempDir()})
	if newErr != nil {
		t.Fatalf("New: %v", newErr)
	}

	r.mu.Lock()
	r.started = true
	r.mu.Unlock()

	if err := r.Start(context.Background()); err == nil {
		t.Fatal("expected repeat Start to fail")
	}

	var wg sync.WaitGroup
	wg.Go(func() { _ = r.Endpoints() })
	wg.Go(func() { _ = r.Close() })
	wg.Wait()

	if err := r.Start(context.Background()); !errors.Is(err, errRuntimeClosed) {
		t.Fatalf("Start after Close error = %v, want %v", err, errRuntimeClosed)
	}
}

func TestStartWhileClosingReturnsClosedError(t *testing.T) {
	base := t.TempDir()

	r, newErr := New(Config{Executable: fakeExecutable(t), RuntimeDir: base})
	if newErr != nil {
		t.Fatalf("New: %v", newErr)
	}

	r.mu.Lock()
	r.closing = true
	r.mu.Unlock()

	if err := r.Start(context.Background()); !errors.Is(err, errRuntimeClosed) {
		t.Fatalf("Start while closing error = %v, want %v", err, errRuntimeClosed)
	}

	if err := r.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	if got := r.Endpoints(); len(got) != 0 {
		t.Fatalf("Endpoints after Close = %v, want empty", got)
	}

	entries, err := os.ReadDir(base)
	if err != nil || len(entries) != 0 {
		t.Fatalf("base dir entries after Close = %d (%v), want empty", len(entries), err)
	}
}

// TestStartCloseConcurrentCleanup races Start against Close and verifies that
// Close always cleans up the session directory and worker list without leaving
// a recreated directory behind. Skips Windows because the fake listener relies
// on POSIX process-group shutdown.
func TestStartCloseConcurrentCleanup(t *testing.T) {
	if stdruntime.GOOS == "windows" {
		t.Skip("relies on POSIX process-group shutdown of the fake LibreOffice listener")
	}

	exe := buildFakeLO(t)

	for i := range 8 {
		base := t.TempDir()

		r, err := New(Config{
			Executable:      exe,
			RuntimeDir:      base,
			WorkerCount:     1,
			StartupTimeout:  5 * time.Second,
			ShutdownTimeout: 2 * time.Second,
			RestartBackoff:  10 * time.Millisecond,
		})
		if err != nil {
			t.Fatalf("iteration %d: New: %v", i, err)
		}

		begin := make(chan struct{})
		startErrCh := make(chan error, 1)

		var closeErr error

		var wg sync.WaitGroup
		wg.Go(func() {
			<-begin

			startErrCh <- r.Start(context.Background())
		})
		wg.Go(func() {
			<-begin

			closeErr = r.Close()
		})
		close(begin)
		wg.Wait()

		startErr := <-startErrCh

		if closeErr != nil {
			t.Fatalf("iteration %d: Close: %v", i, closeErr)
		}

		if startErr != nil && !errors.Is(startErr, errRuntimeClosed) {
			if isSandboxNetworkErr(startErr) {
				t.Skipf("skipping: Start failed due to sandbox restriction: %v", startErr)
			}

			t.Fatalf("iteration %d: Start error = %v, want nil or %v", i, startErr, errRuntimeClosed)
		}

		r.mu.Lock()
		workers := len(r.workers)
		sessionDir := r.sessionDir
		r.mu.Unlock()

		if workers != 0 || sessionDir != "" {
			t.Fatalf("iteration %d: after Close workers=%d sessionDir=%q, want 0 and empty", i, workers, sessionDir)
		}

		if got := r.Endpoints(); len(got) != 0 {
			t.Fatalf("iteration %d: Endpoints after Close = %v, want empty", i, got)
		}

		entries, err := os.ReadDir(base)
		if err != nil || len(entries) != 0 {
			t.Fatalf("iteration %d: base dir entries after Close = %d (%v), want empty", i, len(entries), err)
		}
	}
}

func TestWithTempEnv(t *testing.T) {
	base := []string{"PATH=/usr/bin", "TMPDIR=/old1", "Temp=/old2", "TMP=/old3", "KEEP=1"}
	got := withTempEnv(base, "/worker/tmp")

	want := []string{"PATH=/usr/bin", "KEEP=1", "TMPDIR=/worker/tmp", "TEMP=/worker/tmp", "TMP=/worker/tmp"}
	if !slices.Equal(got, want) {
		t.Fatalf("withTempEnv = %v, want %v", got, want)
	}
}

// fakeExecutable writes a stand-in POSIX shell script so New's discovery and
// directory setup can be tested without launching LibreOffice. Tests that only
// exercise New or Close work on any platform; tests that run it through Start
// or restartWorker must skip Windows because the script cannot execute there.
func fakeExecutable(t *testing.T) string {
	t.Helper()

	exe := filepath.Join(t.TempDir(), "soffice")
	if err := os.WriteFile(exe, []byte("#!/bin/sh\n"), 0o700); err != nil { //nolint:gosec // G306: the stand-in needs the execute bit so discovery accepts it.
		t.Fatalf("write fake executable: %v", err)
	}

	return exe
}
