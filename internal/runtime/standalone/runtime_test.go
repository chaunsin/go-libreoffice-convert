// Copyright (c) 2026-2027 chaunsin
// SPDX-License-Identifier: Apache-2.0

package standalone

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	stdruntime "runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/chaunsin/go-libreoffice-convert/internal/platform"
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

func TestRecycleAboveRSSClearsPendingOnAbort(t *testing.T) {
	if stdruntime.GOOS == "windows" {
		t.Skip("RSS sampling via ps process groups is POSIX-only")
	}

	checkLoopbackAccess(t)

	setup := func(t *testing.T) (*Runtime, *worker) {
		t.Helper()

		port, err := allocPort()
		if err != nil {
			t.Fatalf("allocPort: %v", err)
		}

		cmd := exec.CommandContext(t.Context(), "sleep", "30")

		tree, err := platform.StartProcessTree(cmd)
		if err != nil {
			t.Fatalf("StartProcessTree: %v", err)
		}

		p := &process{cmd: cmd, tree: tree, done: make(chan struct{}), port: port}

		go func() {
			_ = cmd.Wait()

			close(p.done)
		}()

		t.Cleanup(func() { _ = p.stop(2 * time.Second) })

		w := &worker{id: "w1", port: port, proc: p}
		r := &Runtime{
			workers: []*worker{w},
			stopCh:  make(chan struct{}),
			cfg:     Config{ShutdownTimeout: 2 * time.Second},
		}
		return r, w
	}

	t.Run("pre-canceled restart context clears recycling", func(t *testing.T) {
		r, w := setup(t)
		addr := endpoint(w.port)

		action, err := r.RecycleAboveRSS(t.Context(), addr, 1)
		if errors.Is(err, os.ErrPermission) || errors.Is(err, syscall.EPERM) {
			t.Skipf("host sandbox prevents RSS sampling: %v", err)
		}

		if err != nil {
			t.Fatalf("RecycleAboveRSS error = %v, want nil on RSS breach", err)
		}

		if action == nil {
			t.Fatal("RecycleAboveRSS action = nil, want non-nil action on RSS breach")
		}

		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		if err := action(ctx); !errors.Is(err, context.Canceled) {
			t.Fatalf("action with pre-canceled ctx error = %v, want context.Canceled", err)
		}

		r.mu.Lock()
		pending := w.recycling
		r.mu.Unlock()

		if pending != nil {
			t.Fatal("w.recycling still set after pre-canceled action return")
		}
	})

	t.Run("stopCh abort after process stop clears recycling", func(t *testing.T) {
		r, w := setup(t)
		addr := endpoint(w.port)

		action, err := r.RecycleAboveRSS(t.Context(), addr, 1)
		if errors.Is(err, os.ErrPermission) || errors.Is(err, syscall.EPERM) {
			t.Skipf("host sandbox prevents RSS sampling: %v", err)
		}

		if err != nil {
			t.Fatalf("RecycleAboveRSS error = %v, want nil on RSS breach", err)
		}

		if action == nil {
			t.Fatal("RecycleAboveRSS action = nil, want non-nil action on RSS breach")
		}

		close(r.stopCh)

		if err := action(context.Background()); !errors.Is(err, errRuntimeClosed) {
			t.Fatalf("action after stopCh close error = %v, want errRuntimeClosed", err)
		}

		r.mu.Lock()
		pending := w.recycling
		r.mu.Unlock()

		if pending != nil {
			t.Fatal("w.recycling still set after stopCh abort")
		}
	})
}

func TestRecycleActionLifecycle(t *testing.T) {
	startRuntime := func(t *testing.T, exe string, startupTimeout time.Duration) (*Runtime, *worker) {
		t.Helper()

		r, err := New(Config{
			Executable:      exe,
			RuntimeDir:      t.TempDir(),
			WorkerCount:     1,
			StartupTimeout:  startupTimeout,
			ShutdownTimeout: 2 * time.Second,
			RestartLimit:    3,
			RestartBackoff:  50 * time.Millisecond,
		})
		if err != nil {
			t.Fatalf("New: %v", err)
		}

		if startErr := r.Start(context.Background()); startErr != nil {
			_ = r.Close()

			if isSandboxNetworkErr(startErr) {
				t.Skipf("skipping: Start failed due to sandbox restriction: %v", startErr)
			}

			t.Fatalf("Start: %v", startErr)
		}

		t.Cleanup(func() { _ = r.Close() })

		return r, r.workers[0]
	}

	t.Run("action built but never invoked leaves no recycling marker", func(t *testing.T) {
		if stdruntime.GOOS == "windows" {
			t.Skip("fake LibreOffice relies on POSIX process-group signals")
		}

		r, w := startRuntime(t, buildFakeLO(t), 5*time.Second)
		current := currentProc(r, w)

		_ = r.newRecycleAction(w, current)

		r.mu.Lock()
		pending := w.recycling
		r.mu.Unlock()

		if pending != nil {
			t.Fatal("w.recycling set before action was invoked")
		}
	})

	t.Run("successful RSS restart keeps process supervised and restarts untouched", func(t *testing.T) {
		if stdruntime.GOOS == "windows" {
			t.Skip("fake LibreOffice relies on POSIX process-group signals")
		}

		r, w := startRuntime(t, buildFakeLO(t), 5*time.Second)
		current := currentProc(r, w)
		action := r.newRecycleAction(w, current)

		if err := action(t.Context()); err != nil {
			t.Fatalf("action = %v, want nil", err)
		}

		replacement := currentProc(r, w)
		if replacement == current || !replacement.readyAlive() {
			t.Fatalf("w.proc not replaced with ready process (old=%p new=%p)", current, replacement)
		}

		r.mu.Lock()
		restarts := w.restarts
		pending := w.recycling
		supervising := w.supervising
		r.mu.Unlock()

		if restarts != 0 || pending != nil || !supervising {
			t.Fatalf("after RSS success: restarts=%d pending=%v supervising=%v, want 0/nil/true", restarts, pending, supervising)
		}

		// Supervision must still watch the replacement process after RSS success.
		killProc(t, replacement)

		if !waitProcSwap(r, w, replacement, 6*time.Second) {
			t.Fatal("supervision did not restart replacement after RSS recycle")
		}

		if !waitListening(endpoint(w.port), 5*time.Second) {
			t.Fatal("replacement process not listening after subsequent crash")
		}
	})

	t.Run("process exited before action runs delegates to supervision", func(t *testing.T) {
		if stdruntime.GOOS == "windows" {
			t.Skip("fake LibreOffice relies on POSIX process-group signals")
		}

		r, w := startRuntime(t, buildFakeLO(t), 5*time.Second)
		current := currentProc(r, w)

		killProc(t, current)

		if !waitExit(current, 4*time.Second) {
			t.Fatal("current process did not exit")
		}

		action := r.newRecycleAction(w, current)
		if err := action(t.Context()); err != nil {
			t.Fatalf("action after early process exit = %v, want nil via WaitProcessReady", err)
		}

		replacement := currentProc(r, w)
		if replacement == current || !replacement.readyAlive() {
			t.Fatalf("supervision did not provide ready replacement (old=%p new=%p)", current, replacement)
		}

		r.mu.Lock()
		pending := w.recycling
		r.mu.Unlock()

		if pending != nil {
			t.Fatal("w.recycling left set after delegated wait")
		}
	})

	t.Run("duplicate action registration is rejected without stopping process or clearing owner", func(t *testing.T) {
		r, err := New(Config{Executable: fakeExecutable(t), RuntimeDir: t.TempDir()})
		if err != nil {
			t.Fatalf("New: %v", err)
		}

		defer func() { _ = r.Close() }()

		current := &process{done: make(chan struct{})}
		existing := &recycleRequest{done: make(chan error, 1)}
		w := &worker{id: "w1", port: 20102, proc: current, recycling: existing}

		action := r.newRecycleAction(w, current)
		if err := action(t.Context()); err == nil || !strings.Contains(err.Error(), "already in progress") {
			t.Fatalf("duplicate action error = %v, want already in progress error", err)
		}

		r.mu.Lock()
		pending := w.recycling
		r.mu.Unlock()

		if pending != existing {
			t.Fatal("rejected action cleared or replaced the existing w.recycling marker")
		}

		select {
		case <-current.done:
			t.Fatal("rejected duplicate action stopped the running process")
		default:
		}
	})

	t.Run("stopCh close before supervise claims wakes action and clears marker", func(t *testing.T) {
		r, err := New(Config{
			Executable:      fakeExecutable(t),
			RuntimeDir:      t.TempDir(),
			ShutdownTimeout: time.Second,
		})
		if err != nil {
			t.Fatalf("New: %v", err)
		}

		defer func() { _ = r.Close() }()

		port, allocErr := allocPort()
		if allocErr != nil {
			t.Fatalf("allocPort: %v", allocErr)
		}

		cmd := exec.CommandContext(t.Context(), "sleep", "30")

		tree, treeErr := platform.StartProcessTree(cmd)
		if treeErr != nil {
			t.Fatalf("StartProcessTree: %v", treeErr)
		}

		current := &process{cmd: cmd, tree: tree, done: make(chan struct{}), port: port}

		go func() {
			_ = cmd.Wait()

			close(current.done)
		}()

		t.Cleanup(func() { _ = current.stop(time.Second) })

		w := &worker{id: "w1", port: port, proc: current}
		action := r.newRecycleAction(w, current)

		// Close stopCh after current.stop so action reaches the select on req.done/r.stopCh.
		res := make(chan error, 1)
		go func() { res <- action(context.Background()) }()

		// Wait until the action registered its request and current.stop finished
		// (current.done closed), so it is waiting on req.done/r.stopCh.
		waitDeadline := time.Now().Add(5 * time.Second)

	waitLoop:
		for {
			r.mu.Lock()
			registered := w.recycling != nil
			r.mu.Unlock()

			select {
			case <-current.done:
				if registered {
					break waitLoop
				}
			default:
			}

			if time.Now().After(waitDeadline) {
				t.Fatal("action did not register and stop the process before Close")
			}

			time.Sleep(5 * time.Millisecond)
		}

		if closeErr := r.Close(); closeErr != nil {
			t.Fatalf("Close: %v", closeErr)
		}

		select {
		case err := <-res:
			if !errors.Is(err, errRuntimeClosed) {
				t.Fatalf("action after stopCh close = %v, want errRuntimeClosed", err)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("action did not return after stopCh close")
		}

		r.mu.Lock()
		pending := w.recycling
		r.mu.Unlock()

		if pending != nil {
			t.Fatal("w.recycling not cleared after stopCh abort")
		}
	})

	t.Run("restartCtx cancel interrupts recovery and stops supervision without extra attempts", func(t *testing.T) {
		if stdruntime.GOOS == "windows" {
			t.Skip("POSIX shell wrapper is not supported on Windows")
		}

		exe := buildFakeLO(t)
		r, w := startRuntime(t, exe, 30*time.Second)
		current := currentProc(r, w)

		countFile := filepath.Join(t.TempDir(), "count")
		pidFile := filepath.Join(t.TempDir(), "candidate.pid")
		wrapper := filepath.Join(t.TempDir(), "stuck.sh")
		script := fmt.Sprintf(`#!/bin/sh
n=0
if [ -f '%s' ]; then n=$(cat '%s'); fi
n=$((n + 1))
echo "$n" > '%s'
echo $$ > '%s'
sleep 30
`, countFile, countFile, countFile, pidFile)

		if writeErr := os.WriteFile(wrapper, []byte(script), 0o700); writeErr != nil { //nolint:gosec // G306: wrapper needs execute bit.
			t.Fatalf("write wrapper: %v", writeErr)
		}

		r.mu.Lock()
		r.exe = wrapper
		r.mu.Unlock()

		action := r.newRecycleAction(w, current)

		restartCtx, cancelRestart := context.WithCancel(context.Background())
		defer cancelRestart()

		res := make(chan error, 1)
		go func() { res <- action(restartCtx) }()

		// Wait for the first (and only) stuck candidate to start and enter waitReady.
		deadline := time.Now().Add(5 * time.Second)
		started := false

		for time.Now().Before(deadline) {
			if data, readErr := os.ReadFile(countFile); readErr == nil && strings.TrimSpace(string(data)) == "1" {
				started = true
				break
			}

			time.Sleep(10 * time.Millisecond)
		}

		if !started {
			t.Fatal("stuck candidate never started")
		}

		start := time.Now()

		cancelRestart()

		select {
		case err := <-res:
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("action after restartCtx cancel = %v, want context.Canceled", err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("action did not return promptly after restartCtx cancel")
		}

		// Supervision must exit and broadcast supervising=false per RSS cancel contract.
		waitDeadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(waitDeadline) {
			r.mu.Lock()
			supervising := w.supervising
			r.mu.Unlock()

			if !supervising {
				break
			}

			time.Sleep(10 * time.Millisecond)
		}

		r.mu.Lock()
		supervising := w.supervising
		pending := w.recycling
		restarts := w.restarts
		r.mu.Unlock()

		if supervising || pending != nil || restarts != 0 {
			t.Fatalf("after RSS cancel: supervising=%v pending=%v restarts=%d, want false/nil/0", supervising, pending, restarts)
		}

		if elapsed := time.Since(start); elapsed >= 5*time.Second {
			t.Fatalf("cancellation handling took %v, want < 5s", elapsed)
		}

		// Supervision has exited (supervising=false was observed above), so no
		// further restart attempt can start after cancel.
		if data, readErr := os.ReadFile(countFile); readErr != nil || strings.TrimSpace(string(data)) != "1" {
			t.Fatalf("wrapper invocation count after cancel = %q (err=%v), want 1", string(data), readErr)
		}

		if pidData, readErr := os.ReadFile(pidFile); readErr == nil {
			var pid int
			if _, scanErr := fmt.Sscanf(strings.TrimSpace(string(pidData)), "%d", &pid); scanErr == nil && pid > 0 {
				if proc, findErr := os.FindProcess(pid); findErr == nil {
					if sigErr := proc.Signal(syscall.Signal(0)); sigErr == nil {
						t.Fatalf("stuck candidate pid %d still running after cancel", pid)
					}
				}
			}
		}
	})

	t.Run("stop failure keeps recycle marker and late exit stops supervision without restart", func(t *testing.T) {
		if stdruntime.GOOS == "windows" {
			t.Skip("fake LibreOffice relies on POSIX process-group signals")
		}

		r, w := startRuntime(t, buildFakeLO(t), 5*time.Second)
		current := currentProc(r, w)

		stopErr := errors.New("injected stop failure")

		current.stopOnce.Do(func() { current.stopErr = stopErr })

		action := r.newRecycleAction(w, current)
		if err := action(t.Context()); !errors.Is(err, stopErr) {
			t.Fatalf("action with failing stop = %v, want %v", err, stopErr)
		}

		r.mu.Lock()
		pending := w.recycling
		supervising := w.supervising
		r.mu.Unlock()

		if pending == nil {
			t.Fatal("w.recycling cleared after current.stop failure, want kept for a late exit")
		}

		if !supervising {
			t.Fatal("supervision exited before the stopped process exited")
		}

		// The late exit must be claimed as the failed recycle so supervision stops
		// instead of restarting a worker the pool has already removed.
		killProc(t, current)

		deadline := time.Now().Add(4 * time.Second)
		for time.Now().Before(deadline) {
			r.mu.Lock()
			supervising = w.supervising
			r.mu.Unlock()

			if !supervising {
				break
			}

			time.Sleep(10 * time.Millisecond)
		}

		r.mu.Lock()
		supervising = w.supervising
		pending = w.recycling
		restarts := w.restarts
		proc := w.proc
		r.mu.Unlock()

		if supervising || pending != nil || restarts != 0 || proc != current {
			t.Fatalf("after late exit: supervising=%v pending=%v restarts=%d procReplaced=%v, want false/nil/0/false",
				supervising, pending, restarts, proc != current)
		}
	})

	t.Run("restartCtx deadline is preserved through stop and late exit", func(t *testing.T) {
		if stdruntime.GOOS == "windows" {
			t.Skip("POSIX shell and sleep processes are not used on Windows")
		}

		r, err := New(Config{
			Executable:      fakeExecutable(t),
			RuntimeDir:      t.TempDir(),
			ShutdownTimeout: 200 * time.Millisecond,
			RestartBackoff:  10 * time.Millisecond,
		})
		if err != nil {
			t.Fatalf("New: %v", err)
		}

		defer func() { _ = r.Close() }()

		port, allocErr := allocPort()
		if allocErr != nil {
			t.Fatalf("allocPort: %v", allocErr)
		}

		// Ignore SIGTERM and report readiness only after the trap is installed,
		// so stop waits out ShutdownTimeout before SIGKILL and restartCtx can
		// expire while current.stop is still running.
		readyFile := filepath.Join(t.TempDir(), "ready")
		script := fmt.Sprintf("trap '' TERM\necho ready > '%s'\nwhile :; do sleep 1; done\n", readyFile)
		cmd := exec.CommandContext(t.Context(), "sh", "-c", script) //nolint:gosec // G204: the test shell stand-in needs a dynamic trap script.

		tree, treeErr := platform.StartProcessTree(cmd)
		if treeErr != nil {
			t.Fatalf("StartProcessTree: %v", treeErr)
		}

		current := &process{cmd: cmd, tree: tree, done: make(chan struct{}), port: port}

		go func() {
			_ = cmd.Wait()

			close(current.done)
		}()

		t.Cleanup(func() { _ = current.stop(time.Second) })

		readyDeadline := time.Now().Add(4 * time.Second)
		ready := false

		for time.Now().Before(readyDeadline) {
			if _, statErr := os.Stat(readyFile); statErr == nil {
				ready = true
				break
			}

			time.Sleep(5 * time.Millisecond)
		}

		if !ready {
			t.Fatal("shell process did not install the SIGTERM trap in time")
		}

		w := &worker{id: "w1", port: port, proc: current}

		r.mu.Lock()
		r.workers = append(r.workers, w)
		r.mu.Unlock()

		r.wg.Go(func() { r.supervise(w) })

		deadline := time.Now().Add(4 * time.Second)
		supervising := false

		for time.Now().Before(deadline) {
			r.mu.Lock()
			supervising = w.supervising
			r.mu.Unlock()

			if supervising {
				break
			}

			time.Sleep(5 * time.Millisecond)
		}

		if !supervising {
			t.Fatal("supervision did not start in time")
		}

		restartCtx, cancelRestart := context.WithTimeout(context.Background(), 50*time.Millisecond)
		defer cancelRestart()

		action := r.newRecycleAction(w, current)
		if err := action(restartCtx); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("action after restartCtx deadline = %v, want context.DeadlineExceeded", err)
		}

		deadline = time.Now().Add(4 * time.Second)
		for time.Now().Before(deadline) {
			r.mu.Lock()
			supervising = w.supervising
			r.mu.Unlock()

			if !supervising {
				break
			}

			time.Sleep(5 * time.Millisecond)
		}

		r.mu.Lock()
		supervising = w.supervising
		pending := w.recycling
		restarts := w.restarts
		proc := w.proc
		r.mu.Unlock()

		if supervising || pending != nil || restarts != 0 || proc != current {
			t.Fatalf("after deadline abort: supervising=%v pending=%v restarts=%d procReplaced=%v, want false/nil/0/false",
				supervising, pending, restarts, proc != current)
		}
	})

	t.Run("closing runtime rejects action without registering or stopping", func(t *testing.T) {
		current := &process{done: make(chan struct{})}
		w := &worker{id: "w1", port: 20103, proc: current}
		r := &Runtime{closing: true, stopCh: make(chan struct{})}
		action := r.newRecycleAction(w, current)

		if err := action(t.Context()); !errors.Is(err, errRuntimeClosed) {
			t.Fatalf("action on closing runtime = %v, want errRuntimeClosed", err)
		}

		r.mu.Lock()
		pending := w.recycling
		r.mu.Unlock()

		if pending != nil {
			t.Fatal("w.recycling set by action on closing runtime")
		}

		select {
		case <-current.done:
			t.Fatal("closing runtime action stopped the process")
		default:
		}
	})

	t.Run("pre-canceled restart context returns before registration", func(t *testing.T) {
		current := &process{done: make(chan struct{})}
		w := &worker{id: "w1", port: 20104, proc: current}
		r := &Runtime{stopCh: make(chan struct{})}
		action := r.newRecycleAction(w, current)

		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		if err := action(ctx); !errors.Is(err, context.Canceled) {
			t.Fatalf("action with pre-canceled restartCtx = %v, want context.Canceled", err)
		}

		r.mu.Lock()
		pending := w.recycling
		r.mu.Unlock()

		if pending != nil {
			t.Fatal("w.recycling set by pre-canceled action")
		}

		select {
		case <-current.done:
			t.Fatal("pre-canceled action stopped the process")
		default:
		}
	})
}

func TestClearRecyclingKeepsDifferentRequest(t *testing.T) {
	other := &recycleRequest{done: make(chan error, 1)}
	req := &recycleRequest{done: make(chan error, 1)}
	w := &worker{id: "w1", recycling: other}
	r := &Runtime{}

	r.clearRecycling(w, req)

	if w.recycling != other {
		t.Fatal("clearRecycling cleared a different request than its own")
	}

	r.clearRecycling(w, other)

	if w.recycling != nil {
		t.Fatal("clearRecycling did not clear its own request")
	}
}

func TestWaitProcessReady(t *testing.T) {
	makeProc := func(ready, exited bool) *process {
		p := &process{done: make(chan struct{})}
		if ready {
			p.ready.Store(true)
		}

		if exited {
			close(p.done)
		}

		return p
	}

	t.Run("alive and ready returns immediately", func(t *testing.T) {
		w := &worker{port: 2101, proc: makeProc(true, false), supervising: true}
		r := &Runtime{workers: []*worker{w}, stopCh: make(chan struct{})}

		if err := r.WaitProcessReady(context.Background(), endpoint(w.port)); err != nil {
			t.Fatalf("WaitProcessReady = %v, want nil immediately", err)
		}
	})

	t.Run("ready flag set but process exited waits for replacement", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			w := &worker{port: 2102, proc: makeProc(true, true), supervising: true}
			r := &Runtime{workers: []*worker{w}, stopCh: make(chan struct{})}
			res := make(chan error, 1)

			go func() { res <- r.WaitProcessReady(context.Background(), endpoint(w.port)) }()

			synctest.Wait()

			select {
			case err := <-res:
				t.Fatalf("WaitProcessReady returned %v while proc.done was closed, want blocking", err)
			default:
			}

			r.mu.Lock()
			w.proc = makeProc(true, false)
			r.signalWorkerLocked(w)
			r.mu.Unlock()

			synctest.Wait()

			if err := <-res; err != nil {
				t.Fatalf("WaitProcessReady after replacement = %v, want nil", err)
			}
		})
	})

	t.Run("dead process wakes on replacement with lazy changed init", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			w := &worker{port: 2103, proc: makeProc(false, true), supervising: true}
			r := &Runtime{workers: []*worker{w}, stopCh: make(chan struct{})}
			res := make(chan error, 1)

			go func() { res <- r.WaitProcessReady(context.Background(), endpoint(w.port)) }()

			synctest.Wait()

			if w.changed == nil {
				t.Fatal("w.changed was not lazily initialized by WaitProcessReady")
			}

			select {
			case err := <-res:
				t.Fatalf("WaitProcessReady returned %v before replacement, want blocking", err)
			default:
			}

			r.mu.Lock()
			w.proc = makeProc(true, false)
			r.signalWorkerLocked(w)
			r.mu.Unlock()

			synctest.Wait()

			if err := <-res; err != nil {
				t.Fatalf("WaitProcessReady after replacement = %v, want nil", err)
			}
		})
	})

	t.Run("not supervising returns errSupervisionStopped immediately", func(t *testing.T) {
		w := &worker{port: 2104, proc: makeProc(false, true), supervising: false}
		r := &Runtime{workers: []*worker{w}, stopCh: make(chan struct{})}

		if err := r.WaitProcessReady(context.Background(), endpoint(w.port)); !errors.Is(err, errSupervisionStopped) {
			t.Fatalf("WaitProcessReady error = %v, want errSupervisionStopped", err)
		}
	})

	t.Run("supervision stops while blocked wakes with errSupervisionStopped", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			w := &worker{port: 2105, proc: makeProc(false, true), supervising: true}
			r := &Runtime{workers: []*worker{w}, stopCh: make(chan struct{})}
			res := make(chan error, 1)

			go func() { res <- r.WaitProcessReady(context.Background(), endpoint(w.port)) }()

			synctest.Wait()

			r.mu.Lock()
			w.supervising = false
			r.signalWorkerLocked(w)
			r.mu.Unlock()

			synctest.Wait()

			if err := <-res; !errors.Is(err, errSupervisionStopped) {
				t.Fatalf("WaitProcessReady error = %v, want errSupervisionStopped", err)
			}
		})
	})

	t.Run("context deadline expires on schedule", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			w := &worker{port: 2106, proc: makeProc(false, true), supervising: true}
			r := &Runtime{workers: []*worker{w}, stopCh: make(chan struct{})}

			ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
			defer cancel()

			start := time.Now()
			err := r.WaitProcessReady(ctx, endpoint(w.port))
			elapsed := time.Since(start)

			if !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("WaitProcessReady error = %v, want context.DeadlineExceeded", err)
			}

			if elapsed != 50*time.Millisecond {
				t.Fatalf("virtual elapsed = %v, want exactly 50ms", elapsed)
			}
		})
	})

	t.Run("runtime Close wakes with errRuntimeClosed", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			w := &worker{port: 2107, proc: makeProc(false, true), supervising: true}
			r := &Runtime{workers: []*worker{w}, stopCh: make(chan struct{}), cfg: Config{ShutdownTimeout: time.Second}}
			res := make(chan error, 1)

			go func() { res <- r.WaitProcessReady(context.Background(), endpoint(w.port)) }()

			synctest.Wait()

			start := time.Now()

			if err := r.Close(); err != nil {
				t.Fatalf("Close: %v", err)
			}

			if elapsed := time.Since(start); elapsed != 0 {
				t.Fatalf("Close took virtual %v, want 0", elapsed)
			}

			synctest.Wait()

			if err := <-res; !errors.Is(err, errRuntimeClosed) {
				t.Fatalf("WaitProcessReady after Close = %v, want errRuntimeClosed", err)
			}
		})
	})

	t.Run("unknown address returns error without blocking", func(t *testing.T) {
		r := &Runtime{workers: []*worker{{port: 2108}}, stopCh: make(chan struct{})}
		if err := r.WaitProcessReady(context.Background(), "127.0.0.1:9999"); err == nil {
			t.Fatal("WaitProcessReady with unknown endpoint = nil, want error")
		}
	})

	t.Run("pre-canceled context returns ctx.Err immediately", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		r := &Runtime{workers: []*worker{{port: 2109}}, stopCh: make(chan struct{})}
		if err := r.WaitProcessReady(ctx, endpoint(2109)); !errors.Is(err, context.Canceled) {
			t.Fatalf("WaitProcessReady error = %v, want context.Canceled", err)
		}
	})

	t.Run("stopCh close wakes blocked waiter with errRuntimeClosed", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			w := &worker{port: 2110, proc: makeProc(false, true), supervising: true}
			r := &Runtime{workers: []*worker{w}, stopCh: make(chan struct{})}
			res := make(chan error, 1)

			go func() { res <- r.WaitProcessReady(context.Background(), endpoint(w.port)) }()

			synctest.Wait()

			close(r.stopCh)
			synctest.Wait()

			if err := <-res; !errors.Is(err, errRuntimeClosed) {
				t.Fatalf("WaitProcessReady after stopCh close = %v, want errRuntimeClosed", err)
			}
		})
	})
}

func TestWaitProcessReadySupervisionExhaustion(t *testing.T) {
	if stdruntime.GOOS == "windows" {
		t.Skip("replacing the executable with a POSIX shell script is not supported on Windows")
	}

	exe := buildFakeLO(t)

	r, err := New(Config{
		Executable:      exe,
		RuntimeDir:      t.TempDir(),
		WorkerCount:     1,
		StartupTimeout:  5 * time.Second,
		ShutdownTimeout: 2 * time.Second,
		RestartLimit:    1,
		RestartBackoff:  20 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	if startErr := r.Start(context.Background()); startErr != nil {
		if isSandboxNetworkErr(startErr) {
			t.Skipf("skipping: Start failed due to sandbox restriction: %v", startErr)
		}

		t.Fatalf("Start: %v", startErr)
	}

	defer func() { _ = r.Close() }()

	// Replace the executable so the single allowed restart exits before listening.
	if rmErr := os.Remove(exe); rmErr != nil {
		t.Fatalf("remove executable: %v", rmErr)
	}

	if writeErr := os.WriteFile(exe, []byte("#!/bin/sh\nexit 0\n"), 0o700); writeErr != nil { //nolint:gosec // G306: the stand-in needs the execute bit to be launched.
		t.Fatalf("write replacement executable: %v", writeErr)
	}

	w := r.workers[0]
	first := currentProc(r, w)
	killProc(t, first)

	if !waitExit(first, 4*time.Second) {
		t.Fatal("killed process did not exit before WaitProcessReady")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	start := time.Now()
	err = r.WaitProcessReady(ctx, endpoint(w.port))
	elapsed := time.Since(start)

	if !errors.Is(err, errSupervisionStopped) {
		t.Fatalf("WaitProcessReady error = %v (elapsed %v), want errSupervisionStopped after restart budget exhaustion", err, elapsed)
	}

	if elapsed >= 5*time.Second {
		t.Fatalf("WaitProcessReady blocked until context timeout (%v) instead of waking on supervision stop", elapsed)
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
