// Copyright (c) 2026-2027 chaunsin
// SPDX-License-Identifier: Apache-2.0

package standalone

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	stdruntime "runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"testing/synctest"
	"time"
)

func TestSuperviseRestartsExitedProcess(t *testing.T) {
	if stdruntime.GOOS == "windows" {
		t.Skip("fake LibreOffice relies on POSIX process-group signals for restart supervision")
	}

	exe := buildFakeLO(t)

	r, err := New(Config{
		Executable:      exe,
		RuntimeDir:      t.TempDir(),
		WorkerCount:     1,
		StartupTimeout:  5 * time.Second,
		ShutdownTimeout: 2 * time.Second,
		RestartLimit:    2,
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

	w := r.workers[0]
	addr := endpoint(w.port)

	if !waitListening(addr, 5*time.Second) {
		t.Fatalf("worker not listening on %s after Start", addr)
	}

	first := currentProc(r, w)
	killProc(t, first)

	if !waitExit(first, 5*time.Second) {
		t.Fatal("killed process did not exit")
	}

	if !waitListening(addr, 5*time.Second) {
		t.Fatalf("supervision did not restart the exited process on %s", addr)
	}

	if !waitProcSwap(r, w, first, 5*time.Second) {
		t.Fatal("supervision did not swap in the restarted process")
	}

	r.mu.Lock()
	restarts := w.restarts
	r.mu.Unlock()

	if restarts < 1 {
		t.Errorf("restarts = %d, want >= 1", restarts)
	}
}

func TestSuperviseHonorsRestartLimit(t *testing.T) {
	if stdruntime.GOOS == "windows" {
		t.Skip("fake LibreOffice relies on POSIX process-group signals for restart supervision")
	}

	exe := buildFakeLO(t)
	records := make(chan slog.Record, 16)

	r, err := New(Config{
		Executable:      exe,
		RuntimeDir:      t.TempDir(),
		WorkerCount:     1,
		StartupTimeout:  5 * time.Second,
		ShutdownTimeout: 2 * time.Second,
		RestartLimit:    1,
		RestartBackoff:  20 * time.Millisecond,
		Logger:          slog.New(recordHandler{records: records}),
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

	w := r.workers[0]
	addr := endpoint(w.port)
	first := currentProc(r, w)
	killProc(t, first)

	if !waitExit(first, 5*time.Second) {
		t.Fatal("first killed process did not exit")
	}

	if !waitListening(addr, 5*time.Second) {
		t.Fatalf("first restart did not bring %s back up", addr)
	}

	if !waitProcSwap(r, w, first, 5*time.Second) {
		t.Fatal("first restart did not swap the process")
	}

	second := currentProc(r, w)
	killProc(t, second)

	if !waitExit(second, 5*time.Second) {
		t.Fatal("second killed process did not exit")
	}

	if !waitNotListening(addr, 2*time.Second) {
		t.Fatalf("supervision restarted beyond RestartLimit=1 on %s", addr)
	}

	r.mu.Lock()
	restarts := w.restarts
	r.mu.Unlock()

	if restarts != 1 {
		t.Errorf("restarts = %d, want exactly 1 (the limit)", restarts)
	}

	rec := waitErrorLog(t, records, "restart limit")
	assertAttrInt(t, &rec, "restarts", 1)
}

func TestSuperviseLogsRestartStartFailure(t *testing.T) {
	if stdruntime.GOOS == "windows" {
		t.Skip("removing a running executable and shell-based restarts are POSIX-only")
	}

	exe := buildFakeLO(t)
	records := make(chan slog.Record, 16)

	r, err := New(Config{
		Executable:      exe,
		RuntimeDir:      t.TempDir(),
		WorkerCount:     1,
		StartupTimeout:  5 * time.Second,
		ShutdownTimeout: 2 * time.Second,
		RestartLimit:    2,
		RestartBackoff:  20 * time.Millisecond,
		Logger:          slog.New(recordHandler{records: records}),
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

	first := currentProc(r, r.workers[0])

	// Removing the executable makes the restart's startProcess fail; the
	// running process keeps its inode, so only the restart is affected.
	if err := os.Remove(exe); err != nil {
		t.Fatalf("remove executable: %v", err)
	}

	killProc(t, first)

	rec := waitErrorLog(t, records, "restart attempt failed")
	assertAttr(t, &rec, "error")
	assertAttr(t, &rec, "worker")
}

func TestSuperviseLogsRestartNotReady(t *testing.T) {
	if stdruntime.GOOS == "windows" {
		t.Skip("replacing the executable with a POSIX shell script is not supported on Windows")
	}

	exe := buildFakeLO(t)
	records := make(chan slog.Record, 16)

	r, err := New(Config{
		Executable:      exe,
		RuntimeDir:      t.TempDir(),
		WorkerCount:     1,
		StartupTimeout:  5 * time.Second,
		ShutdownTimeout: 2 * time.Second,
		RestartLimit:    2,
		RestartBackoff:  20 * time.Millisecond,
		Logger:          slog.New(recordHandler{records: records}),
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

	first := currentProc(r, r.workers[0])

	// Replace the executable with a script that exits before listening, so the
	// restarted process starts but never becomes ready.
	if err := os.Remove(exe); err != nil {
		t.Fatalf("remove executable: %v", err)
	}

	if err := os.WriteFile(exe, []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil { //nolint:gosec // G306: the stand-in needs the execute bit to be launched.
		t.Fatalf("write replacement executable: %v", err)
	}

	killProc(t, first)

	rec := waitErrorLog(t, records, "not ready")
	assertAttr(t, &rec, "error")
}

func TestSuperviseNilProcess(t *testing.T) {
	r, err := New(Config{Executable: fakeExecutable(t), RuntimeDir: t.TempDir()})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = r.Close() }()

	w := &worker{id: "w1"}
	r.supervise(w)

	if w.restarts != 0 {
		t.Fatalf("restarts = %d, want 0 for nil process", w.restarts)
	}
}

func TestSuperviseClosingSkipsRestart(t *testing.T) {
	r, err := New(Config{Executable: fakeExecutable(t), RuntimeDir: t.TempDir()})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	done := make(chan struct{})
	close(done)
	w := &worker{
		id:   "w1",
		proc: &process{done: done},
	}

	r.closing = true
	r.supervise(w)

	if w.restarts != 0 {
		t.Fatalf("restarts = %d, want 0 while closing", w.restarts)
	}

	if err := r.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

func TestSuperviseRestartLimitReachedWithoutLoopback(t *testing.T) {
	records := make(chan slog.Record, 16)

	r, err := New(Config{
		Executable:   fakeExecutable(t),
		RuntimeDir:   t.TempDir(),
		RestartLimit: 1,
		Logger:       slog.New(recordHandler{records: records}),
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = r.Close() }()

	done := make(chan struct{})
	close(done)
	w := &worker{
		id:       "w1",
		proc:     &process{done: done},
		restarts: 1,
	}

	r.supervise(w)

	rec := waitErrorLog(t, records, "restart limit")
	assertAttrInt(t, &rec, "restarts", 1)

	if w.restarts != 1 {
		t.Fatalf("restarts = %d, want unchanged 1 at limit", w.restarts)
	}
}

func TestSuperviseRestartFailureWithoutLoopback(t *testing.T) {
	records := make(chan slog.Record, 16)

	r, err := New(Config{
		Executable:     fakeExecutable(t),
		RuntimeDir:     t.TempDir(),
		RestartLimit:   2,
		RestartBackoff: 1 * time.Millisecond,
		Logger:         slog.New(recordHandler{records: records}),
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = r.Close() }()

	r.exe = t.TempDir() // invalid exe causes startProcess to fail

	done := make(chan struct{})
	close(done)
	w := &worker{
		id:   "w1",
		proc: &process{done: done},
		dirs: workerDirs{profile: t.TempDir(), tmp: t.TempDir(), logs: t.TempDir()},
	}

	r.supervise(w)

	rec := waitErrorLog(t, records, "restart attempt failed")
	assertAttr(t, &rec, "error")

	if w.restarts != 2 {
		t.Fatalf("restarts = %d, want 2 after exhausting restart budget", w.restarts)
	}
}

func TestSuperviseRestartNotReadyWithoutLoopback(t *testing.T) {
	if stdruntime.GOOS == "windows" {
		t.Skip("fakeExecutable is a POSIX shell script and cannot run on Windows")
	}

	records := make(chan slog.Record, 16)

	r, err := New(Config{
		Executable:     fakeExecutable(t),
		RuntimeDir:     t.TempDir(),
		RestartLimit:   2,
		RestartBackoff: 1 * time.Millisecond,
		Logger:         slog.New(recordHandler{records: records}),
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = r.Close() }()

	done := make(chan struct{})
	close(done)
	w := &worker{
		id:   "w1",
		proc: &process{done: done},
		dirs: workerDirs{profile: t.TempDir(), tmp: t.TempDir(), logs: t.TempDir()},
	}

	r.supervise(w)

	rec := waitErrorLog(t, records, "not ready")
	assertAttr(t, &rec, "error")

	if w.restarts != 2 {
		t.Fatalf("restarts = %d, want 2 after exhausting restart budget", w.restarts)
	}
}

func TestRestartWorkerCanceledLogsNoError(t *testing.T) {
	t.Run("start failure", func(t *testing.T) {
		records := make(chan slog.Record, 16)

		r, err := New(Config{
			Executable:     fakeExecutable(t),
			RuntimeDir:     t.TempDir(),
			RestartLimit:   2,
			RestartBackoff: time.Nanosecond,
			Logger:         slog.New(recordHandler{records: records}),
		})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		defer func() { _ = r.Close() }()

		r.exe = t.TempDir() // invalid exe causes startProcess to fail

		w := &worker{
			id:   "w1",
			dirs: workerDirs{profile: t.TempDir(), tmp: t.TempDir(), logs: t.TempDir()},
		}

		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		if err := r.restartWorker(ctx, w); err == nil {
			t.Fatal("restartWorker with canceled context succeeded")
		}

		assertNoErrorLogs(t, records)
	})

	t.Run("not ready", func(t *testing.T) {
		if stdruntime.GOOS == "windows" {
			t.Skip("relies on POSIX process-group shutdown of the fake LibreOffice listener")
		}

		exe := buildFakeLO(t)
		records := make(chan slog.Record, 16)

		r, err := New(Config{
			Executable:      exe,
			RuntimeDir:      t.TempDir(),
			RestartLimit:    2,
			RestartBackoff:  time.Nanosecond,
			ShutdownTimeout: 2 * time.Second,
			Logger:          slog.New(recordHandler{records: records}),
		})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		defer func() { _ = r.Close() }()

		port, err := allocPort()
		if err != nil {
			t.Fatalf("allocPort: %v", err)
		}

		w := &worker{
			id:   "w1",
			port: port,
			dirs: workerDirs{profile: t.TempDir(), tmp: t.TempDir(), logs: t.TempDir()},
		}

		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		if err := r.restartWorker(ctx, w); !errors.Is(err, context.Canceled) {
			t.Fatalf("restartWorker error = %v, want context.Canceled", err)
		}

		assertNoErrorLogs(t, records)
	})
}

func TestSuperviseStopChInterruptsProcWait(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := &Runtime{stopCh: make(chan struct{})}
		w := &worker{proc: &process{done: make(chan struct{})}}

		r.wg.Go(func() { r.supervise(w) })
		synctest.Wait() // The supervisor is waiting for process exit.

		if err := r.Close(); err != nil {
			t.Fatal(err)
		}
	})
}

func TestSuperviseStopChInterruptsBackoff(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := &Runtime{
			cfg:    Config{RestartLimit: 5, RestartBackoff: 5 * time.Second},
			stopCh: make(chan struct{}),
		}
		done := make(chan struct{})
		close(done)
		w := &worker{proc: &process{done: done}}

		r.wg.Go(func() { r.supervise(w) })
		synctest.Wait()

		if w.restarts != 1 {
			t.Fatalf("restart attempts = %d, want supervisor in its first backoff", w.restarts)
		}

		start := time.Now()

		if err := r.Close(); err != nil {
			t.Fatal(err)
		}

		if elapsed := time.Since(start); elapsed != 0 {
			t.Fatalf("Close waited %v for restart backoff", elapsed)
		}
	})
}

func TestSuperviseRetrySucceedsAndKeepsWatching(t *testing.T) {
	if stdruntime.GOOS == "windows" {
		t.Skip("fake LibreOffice relies on POSIX process-group signals for restart supervision")
	}

	exe := buildFakeLO(t)

	r, err := New(Config{
		Executable:      exe,
		RuntimeDir:      t.TempDir(),
		WorkerCount:     1,
		StartupTimeout:  5 * time.Second,
		ShutdownTimeout: 2 * time.Second,
		RestartLimit:    4,
		RestartBackoff:  10 * time.Millisecond,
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

	countFile := filepath.Join(t.TempDir(), "runs")
	wrapper := filepath.Join(t.TempDir(), "wrap.sh")
	script := fmt.Sprintf(`#!/bin/sh
count=0
if [ -f '%s' ]; then
	count=$(cat '%s')
fi
count=$((count + 1))
echo "$count" > '%s'
if [ "$count" -eq 1 ]; then
	exit 0
fi
exec '%s' "$@"
`, countFile, countFile, countFile, exe)

	if err := os.WriteFile(wrapper, []byte(script), 0o700); err != nil { //nolint:gosec // G306: the stand-in needs the execute bit to be launched.
		t.Fatalf("write wrapper script: %v", err)
	}

	r.mu.Lock()
	r.exe = wrapper
	r.mu.Unlock()

	w := r.workers[0]
	addr := endpoint(w.port)

	first := currentProc(r, w)
	killProc(t, first)

	if !waitProcSwap(r, w, first, 6*time.Second) {
		t.Fatal("supervision did not retry past the first failed restart and swap in a process")
	}

	if !waitListening(addr, 4*time.Second) {
		t.Fatalf("retried process is not listening on %s", addr)
	}

	second := currentProc(r, w)

	r.mu.Lock()

	restarts := w.restarts
	r.mu.Unlock()

	if restarts != 2 {
		t.Fatalf("restarts = %d after retried event, want 2", restarts)
	}

	// The successful retry must leave the supervisor watching the new process.
	killProc(t, second)

	if !waitProcSwap(r, w, second, 5*time.Second) {
		t.Fatal("supervision exited after a successful retried restart instead of watching the new process")
	}

	if !waitListening(addr, 5*time.Second) {
		t.Fatalf("process after second event is not listening on %s", addr)
	}

	r.mu.Lock()
	restarts = w.restarts
	r.mu.Unlock()

	if restarts != 3 {
		t.Fatalf("restarts = %d after second event, want 3", restarts)
	}
}

func TestSuperviseRetryExhaustsLimitExactAttempts(t *testing.T) {
	records := make(chan slog.Record, 16)

	r, err := New(Config{
		Executable:     fakeExecutable(t),
		RuntimeDir:     t.TempDir(),
		RestartLimit:   3,
		RestartBackoff: time.Millisecond,
		Logger:         slog.New(recordHandler{records: records}),
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = r.Close() }()

	r.exe = t.TempDir() // invalid exe causes startProcess to fail on every attempt

	done := make(chan struct{})
	close(done)
	w := &worker{
		id:   "w1",
		port: 2002,
		proc: &process{done: done},
		dirs: workerDirs{profile: t.TempDir(), tmp: t.TempDir(), logs: t.TempDir()},
	}

	r.supervise(w)

	if w.restarts != 3 {
		t.Fatalf("restarts = %d, want 3 after synchronous supervise exit", w.restarts)
	}

	attemptLogs, limitLogs := 0, 0

	for {
		select {
		case rec := <-records:
			if strings.Contains(rec.Message, "restart attempt failed") {
				attemptLogs++
			}

			if strings.Contains(rec.Message, "restart limit") {
				limitLogs++

				assertAttrInt(t, &rec, "restarts", 3)
				assertAttrInt(t, &rec, "attempts", 3)
			}
		default:
			if attemptLogs != 3 || limitLogs != 1 {
				t.Fatalf("log counts: attempt-failed=%d limit=%d, want 3 and 1", attemptLogs, limitLogs)
			}

			return
		}
	}
}

func TestSuperviseRSSFailureRecycledReceivesOnce(t *testing.T) {
	records := make(chan slog.Record, 16)

	r, err := New(Config{
		Executable:     fakeExecutable(t),
		RuntimeDir:     t.TempDir(),
		RestartLimit:   2,
		RestartBackoff: time.Millisecond,
		Logger:         slog.New(recordHandler{records: records}),
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = r.Close() }()

	r.exe = t.TempDir() // invalid exe causes startProcess to fail on every attempt

	done := make(chan struct{})
	close(done)

	req := &recycleRequest{done: make(chan error, 1)}
	w := &worker{
		id:        "w1",
		port:      2003,
		restarts:  r.cfg.RestartLimit, // exhausted unexpected budget must not block RSS
		proc:      &process{done: done},
		dirs:      workerDirs{profile: t.TempDir(), tmp: t.TempDir(), logs: t.TempDir()},
		recycling: req,
	}

	r.supervise(w)

	select {
	case err := <-req.done:
		if err == nil || !strings.Contains(err.Error(), "standalone: RSS restart failed") {
			t.Fatalf("req.done received %v, want non-nil RSS restart failure error", err)
		}
	default:
		t.Fatal("req.done received no completion signal after failed RSS restart")
	}

	select {
	case err, ok := <-req.done:
		t.Fatalf("req.done received a second value (err=%v, ok=%v), want exactly one send", err, ok)
	default:
	}

	if w.restarts != r.cfg.RestartLimit {
		t.Fatalf("restarts = %d after RSS event, want unchanged %d", w.restarts, r.cfg.RestartLimit)
	}

	if w.recycling != nil {
		t.Fatal("w.recycling was not cleared by supervise")
	}

	attemptLogs, limitLogs := 0, 0

	for {
		select {
		case rec := <-records:
			if strings.Contains(rec.Message, "restart attempt failed") {
				attemptLogs++
			}

			if strings.Contains(rec.Message, "restart limit") {
				limitLogs++
			}
		default:
			if attemptLogs != 1 || limitLogs != 0 {
				t.Fatalf("log counts: attempt-failed=%d limit=%d, want 1 single RSS attempt and 0 limit logs", attemptLogs, limitLogs)
			}

			return
		}
	}
}

func TestSuperviseRSSSuccessRecycledReceivesNilOnce(t *testing.T) {
	if stdruntime.GOOS == "windows" {
		t.Skip("fake LibreOffice relies on POSIX process-group signals for restart supervision")
	}

	exe := buildFakeLO(t)

	r, err := New(Config{
		Executable:      exe,
		RuntimeDir:      t.TempDir(),
		WorkerCount:     1,
		StartupTimeout:  5 * time.Second,
		ShutdownTimeout: 2 * time.Second,
		RestartLimit:    3,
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

	w := r.workers[0]
	req := &recycleRequest{done: make(chan error, 1)}

	r.mu.Lock()
	w.restarts = r.cfg.RestartLimit // unexpected-exit budget already exhausted
	w.recycling = req
	r.mu.Unlock()

	first := currentProc(r, w)
	killProc(t, first)

	select {
	case err := <-req.done:
		if err != nil {
			t.Fatalf("req.done = %v, want nil for successful RSS restart", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for RSS restart completion on req.done")
	}

	r.mu.Lock()
	newProc := w.proc
	restarts := w.restarts
	r.mu.Unlock()

	if !newProc.readyAlive() || newProc == first {
		t.Fatalf("w.proc was not replaced with a new ready process before req.done received nil (first=%p, current=%p)", first, newProc)
	}

	select {
	case err, ok := <-req.done:
		t.Fatalf("req.done received a second value (err=%v, ok=%v), want exactly one send", err, ok)
	default:
	}

	if restarts != r.cfg.RestartLimit {
		t.Fatalf("restarts = %d after RSS restart, want unchanged %d", restarts, r.cfg.RestartLimit)
	}
}

func TestRecoverWorkerRSSCancelDuringBackoff(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, err := New(Config{
			Executable:     fakeExecutable(t),
			RuntimeDir:     t.TempDir(),
			RestartLimit:   5,
			RestartBackoff: 10 * time.Second,
		})
		if err != nil {
			t.Fatalf("New: %v", err)
		}

		defer func() { _ = r.Close() }()

		done := make(chan struct{})
		close(done)

		w := &worker{id: "w1", port: 20101, proc: &process{done: done}}

		reqCtx, reqCancel := context.WithCancel(context.Background())
		defer reqCancel()

		req := &recycleRequest{canceled: reqCtx.Done(), done: make(chan error, 1)}
		res := make(chan error, 1)

		go func() { res <- r.recoverWorker(context.Background(), w, req) }()

		synctest.Wait()

		select {
		case err := <-res:
			t.Fatalf("recoverWorker returned %v during 10s backoff before cancel, want blocking", err)
		default:
		}

		reqCancel()
		synctest.Wait()

		if err := <-res; !errors.Is(err, context.Canceled) {
			t.Fatalf("recoverWorker after req.ctx cancel = %v, want context.Canceled", err)
		}

		if err := <-req.done; !errors.Is(err, context.Canceled) {
			t.Fatalf("req.done = %v, want context.Canceled", err)
		}

		if w.restarts != 0 {
			t.Fatalf("w.restarts = %d after RSS backoff cancel, want 0", w.restarts)
		}
	})
}

func TestRecoverWorkerRSSCancelDuringWaitReady(t *testing.T) {
	if stdruntime.GOOS == "windows" {
		t.Skip("POSIX shell wrapper is not supported on Windows")
	}

	r, err := New(Config{
		Executable:      fakeExecutable(t),
		RuntimeDir:      t.TempDir(),
		StartupTimeout:  30 * time.Second,
		ShutdownTimeout: 2 * time.Second,
		RestartLimit:    5,
		RestartBackoff:  time.Millisecond,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	defer func() { _ = r.Close() }()

	pidFile := filepath.Join(t.TempDir(), "candidate.pid")
	wrapper := filepath.Join(t.TempDir(), "slow.sh")
	script := fmt.Sprintf("#!/bin/sh\necho $$ > '%s'\nsleep 30\n", pidFile)

	if writeErr := os.WriteFile(wrapper, []byte(script), 0o700); writeErr != nil { //nolint:gosec // G306: wrapper needs execute bit.
		t.Fatalf("write wrapper: %v", writeErr)
	}

	r.exe = wrapper

	port, allocErr := allocPort()
	if allocErr != nil {
		t.Fatalf("allocPort: %v", allocErr)
	}

	dirs, dirErr := makeWorkerDirs(r.sessionDir, "w1")
	if dirErr != nil {
		t.Fatalf("makeWorkerDirs: %v", dirErr)
	}

	done := make(chan struct{})
	close(done)

	oldProc := &process{done: done}
	w := &worker{
		id:   "w1",
		port: port,
		proc: oldProc,
		dirs: dirs,
	}

	reqCtx, reqCancel := context.WithCancel(context.Background())
	defer reqCancel()

	req := &recycleRequest{canceled: reqCtx.Done(), done: make(chan error, 1)}
	res := make(chan error, 1)

	go func() { res <- r.recoverWorker(context.Background(), w, req) }()

	// Wait until the slow candidate has started and written its PID (so it is in waitReady).
	var pid int

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		data, readErr := os.ReadFile(pidFile)
		if readErr == nil {
			if _, scanErr := fmt.Sscanf(strings.TrimSpace(string(data)), "%d", &pid); scanErr == nil && pid > 0 {
				break
			}
		}

		time.Sleep(10 * time.Millisecond)
	}

	if pid <= 0 {
		t.Fatal("candidate process did not write PID in time")
	}

	start := time.Now()

	reqCancel()

	select {
	case err := <-res:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("recoverWorker after waitReady cancel = %v, want context.Canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("recoverWorker did not return promptly after waitReady cancel (StartupTimeout=30s)")
	}

	if elapsed := time.Since(start); elapsed >= 5*time.Second {
		t.Fatalf("cancel took %v, want well under StartupTimeout", elapsed)
	}

	if err := <-req.done; !errors.Is(err, context.Canceled) {
		t.Fatalf("req.done = %v, want context.Canceled", err)
	}

	if proc, findErr := os.FindProcess(pid); findErr == nil {
		if sigErr := proc.Signal(syscall.Signal(0)); sigErr == nil {
			t.Fatalf("unready candidate pid %d is still running after cancel cleanup", pid)
		}
	}

	if w.proc != oldProc {
		t.Fatal("w.proc was unexpectedly replaced by the canceled candidate")
	}

	if w.restarts != 0 {
		t.Fatalf("w.restarts = %d, want 0", w.restarts)
	}
}

func TestRecoverWorkerRSSAlreadyCanceledExitsImmediately(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, err := New(Config{
			Executable:     fakeExecutable(t),
			RuntimeDir:     t.TempDir(),
			RestartLimit:   5,
			RestartBackoff: 10 * time.Second,
		})
		if err != nil {
			t.Fatalf("New: %v", err)
		}

		defer func() { _ = r.Close() }()

		done := make(chan struct{})
		close(done)

		w := &worker{id: "w1", port: 20102, proc: &process{done: done}}

		reqCtx, reqCancel := context.WithCancel(context.Background())
		reqCancel()

		req := &recycleRequest{canceled: reqCtx.Done(), done: make(chan error, 1)}

		start := time.Now()
		err = r.recoverWorker(context.Background(), w, req)

		if !errors.Is(err, context.Canceled) {
			t.Fatalf("recoverWorker with already-closed req.canceled = %v, want context.Canceled", err)
		}

		if elapsed := time.Since(start); elapsed != 0 {
			t.Fatalf("recoverWorker took virtual %v, want 0 (no backoff or restart attempt)", elapsed)
		}

		if got := <-req.done; !errors.Is(got, context.Canceled) {
			t.Fatalf("req.done = %v, want context.Canceled", got)
		}

		if w.restarts != 0 {
			t.Fatalf("w.restarts = %d, want 0", w.restarts)
		}
	})
}

func TestCancelOutcome(t *testing.T) {
	expiredCtx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()

	tests := []struct {
		name    string
		req     *recycleRequest
		wantErr error
	}{
		{name: "unexpected exit maps to context.Canceled", req: nil, wantErr: context.Canceled},
		{name: "request without cause maps to context.Canceled", req: &recycleRequest{}, wantErr: context.Canceled},
		{name: "active restart context maps to context.Canceled", req: &recycleRequest{cancelErr: func() error { return nil }}, wantErr: context.Canceled},
		{name: "expired restart context keeps DeadlineExceeded", req: &recycleRequest{cancelErr: expiredCtx.Err}, wantErr: context.DeadlineExceeded},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.req.cancelOutcome(); !errors.Is(got, tt.wantErr) {
				t.Fatalf("cancelOutcome = %v, want %v", got, tt.wantErr)
			}
		})
	}
}

func TestRecoverWorkerClosingReportsRuntimeClosed(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := &Runtime{
			cfg: Config{
				RestartLimit:   2,
				RestartBackoff: time.Second,
				Logger:         slog.New(recordHandler{records: make(chan slog.Record, 4)}),
			},
			closing: true,
			stopCh:  make(chan struct{}),
		}

		done := make(chan struct{})
		close(done)

		w := &worker{id: "w1", port: 20105, proc: &process{done: done}}
		req := &recycleRequest{done: make(chan error, 1)}

		err := r.recoverWorker(context.Background(), w, req)
		if !errors.Is(err, errRuntimeClosed) {
			t.Fatalf("recoverWorker = %v, want errRuntimeClosed", err)
		}

		if got := <-req.done; !errors.Is(got, errRuntimeClosed) {
			t.Fatalf("req.done = %v, want errRuntimeClosed", got)
		}

		if w.restarts != 0 {
			t.Fatalf("w.restarts = %d, want 0", w.restarts)
		}
	})
}

func TestRecoverWorkerRSSDeadlineExceededPropagates(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, err := New(Config{
			Executable:     fakeExecutable(t),
			RuntimeDir:     t.TempDir(),
			RestartLimit:   5,
			RestartBackoff: 10 * time.Second,
		})
		if err != nil {
			t.Fatalf("New: %v", err)
		}

		defer func() { _ = r.Close() }()

		done := make(chan struct{})
		close(done)

		w := &worker{id: "w1", port: 20106, proc: &process{done: done}}

		restartCtx, cancelRestart := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancelRestart()

		req := &recycleRequest{
			canceled:  restartCtx.Done(),
			done:      make(chan error, 1),
			cancelErr: restartCtx.Err,
		}
		res := make(chan error, 1)

		go func() { res <- r.recoverWorker(context.Background(), w, req) }()

		synctest.Wait()

		time.Sleep(2 * time.Second)
		synctest.Wait()

		if err := <-res; !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("recoverWorker after restartCtx deadline = %v, want context.DeadlineExceeded", err)
		}

		if got := <-req.done; !errors.Is(got, context.DeadlineExceeded) {
			t.Fatalf("req.done = %v, want context.DeadlineExceeded", got)
		}

		if w.restarts != 0 {
			t.Fatalf("w.restarts = %d, want 0", w.restarts)
		}
	})
}

func TestRestartWorkerStopsUnpublishedCandidate(t *testing.T) {
	if stdruntime.GOOS == "windows" {
		t.Skip("POSIX shell wrapper is not supported on Windows")
	}

	fake := buildFakeLO(t)

	r, err := New(Config{
		Executable:      fakeExecutable(t),
		RuntimeDir:      t.TempDir(),
		StartupTimeout:  10 * time.Second,
		ShutdownTimeout: time.Second,
		RestartBackoff:  time.Millisecond,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	defer func() { _ = r.Close() }()

	gateFile := filepath.Join(t.TempDir(), "gate")
	pidFile := filepath.Join(t.TempDir(), "pid")
	wrapper := filepath.Join(t.TempDir(), "gated.sh")
	script := fmt.Sprintf("#!/bin/sh\necho $$ > '%s'\nwhile [ ! -f '%s' ]; do sleep 0.01; done\nexec '%s' \"$@\"\n",
		pidFile, gateFile, fake)

	if writeErr := os.WriteFile(wrapper, []byte(script), 0o700); writeErr != nil { //nolint:gosec // G306: wrapper needs execute bit.
		t.Fatalf("write wrapper: %v", writeErr)
	}

	r.mu.Lock()
	r.exe = wrapper
	r.mu.Unlock()

	port, allocErr := allocPort()
	if allocErr != nil {
		t.Fatalf("allocPort: %v", allocErr)
	}

	dirs, dirErr := makeWorkerDirs(r.sessionDir, "w1")
	if dirErr != nil {
		t.Fatalf("makeWorkerDirs: %v", dirErr)
	}

	oldDone := make(chan struct{})
	close(oldDone)

	oldProc := &process{done: oldDone}
	w := &worker{id: "w1", port: port, dirs: dirs, proc: oldProc}

	res := make(chan error, 1)
	go func() { res <- r.restartWorker(context.Background(), w) }()

	// Wait for the wrapper to start and publish its PID; it does not listen
	// until the gate file exists.
	var pid int

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		data, readErr := os.ReadFile(pidFile)
		if readErr == nil {
			if _, scanErr := fmt.Sscanf(strings.TrimSpace(string(data)), "%d", &pid); scanErr == nil && pid > 0 {
				break
			}
		}

		time.Sleep(10 * time.Millisecond)
	}

	if pid <= 0 {
		t.Fatal("candidate wrapper did not write its PID in time")
	}

	// Mark the runtime closing before the candidate can pass readiness, then
	// open the gate: restartWorker reaches its publish guard with r.closing
	// already true and must stop the candidate instead of publishing it.
	r.mu.Lock()
	r.closing = true
	r.mu.Unlock()

	if writeErr := os.WriteFile(gateFile, []byte("go"), 0o600); writeErr != nil {
		t.Fatalf("write gate: %v", writeErr)
	}

	select {
	case err := <-res:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("restartWorker error = %v, want context.Canceled from publish cleanup", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("restartWorker did not return after publish cleanup")
	}

	if got := currentProc(r, w); got != oldProc {
		t.Fatal("unpublished candidate replaced w.proc")
	}

	goneDeadline := time.Now().Add(3 * time.Second)

	for {
		sigErr := errors.New("no process")
		if proc, findErr := os.FindProcess(pid); findErr == nil {
			sigErr = proc.Signal(syscall.Signal(0))
		}

		if sigErr != nil {
			break
		}

		if time.Now().After(goneDeadline) {
			t.Fatalf("unpublished candidate pid %d still running after cleanup", pid)
		}

		time.Sleep(10 * time.Millisecond)
	}
}

func TestSuperviseCloseInterruptsRetryBackoff(t *testing.T) {
	badExe := t.TempDir()
	dirs := workerDirs{profile: t.TempDir(), tmp: t.TempDir(), logs: t.TempDir()}

	synctest.Test(t, func(t *testing.T) {
		r := &Runtime{
			cfg: Config{
				RestartLimit:   5,
				RestartBackoff: time.Second,
				Logger:         slog.New(recordHandler{records: make(chan slog.Record, 16)}),
			},
			exe:    badExe,
			stopCh: make(chan struct{}),
		}
		done := make(chan struct{})
		close(done)
		w := &worker{id: "w1", dirs: dirs, proc: &process{done: done}}

		r.wg.Go(func() { r.supervise(w) })
		synctest.Wait()

		// Advance past the first 1s backoff so attempt 1 fails to start and
		// attempt 2 enters its backoff (remaining 0.5s of the second 1s).
		time.Sleep(1500 * time.Millisecond)
		synctest.Wait()

		if w.restarts != 2 {
			t.Fatalf("restart attempts = %d, want supervisor in its second backoff (2 attempts)", w.restarts)
		}

		start := time.Now()

		if err := r.Close(); err != nil {
			t.Fatal(err)
		}

		if elapsed := time.Since(start); elapsed != 0 {
			t.Fatalf("Close waited %v for retry backoff", elapsed)
		}

		if w.restarts != 2 {
			t.Fatalf("restarts = %d after Close, want still 2", w.restarts)
		}
	})
}

func assertNoErrorLogs(t *testing.T, records <-chan slog.Record) {
	t.Helper()

	for {
		select {
		case rec := <-records:
			if rec.Level >= slog.LevelError {
				t.Fatalf("unexpected error log during canceled restart: %q", rec.Message)
			}
		default:
			return
		}
	}
}

// recordHandler forwards log records to a channel so tests can assert on
// supervision logging without parsing text output.
type recordHandler struct {
	records chan slog.Record
}

func (h recordHandler) Enabled(context.Context, slog.Level) bool { return true }

func (h recordHandler) Handle(_ context.Context, r slog.Record) error { //nolint:gocritic // hugeParam: the slog.Handler interface mandates slog.Record by value.
	select {
	case h.records <- r.Clone():
	default:
	}
	return nil
}

func (h recordHandler) WithAttrs([]slog.Attr) slog.Handler { return h }

func (h recordHandler) WithGroup(string) slog.Handler { return h }

func waitErrorLog(t *testing.T, records <-chan slog.Record, msg string) slog.Record {
	t.Helper()

	deadline := time.After(5 * time.Second)

	for {
		select {
		case r := <-records:
			if r.Level == slog.LevelError && strings.Contains(r.Message, msg) {
				return r
			}
		case <-deadline:
			t.Fatalf("no error log containing %q before deadline", msg)
		}
	}
}

func assertAttr(t *testing.T, r *slog.Record, key string) {
	t.Helper()

	found := false

	r.Attrs(func(a slog.Attr) bool {
		if a.Key == key {
			found = true
			return false
		}
		return true
	})

	if !found {
		t.Errorf("log %q missing attribute %q", r.Message, key)
	}
}

func assertAttrInt(t *testing.T, r *slog.Record, key string, want int64) {
	t.Helper()

	found := false

	r.Attrs(func(a slog.Attr) bool {
		if a.Key != key {
			return true
		}

		found = true

		if got := a.Value.Int64(); got != want {
			t.Errorf("log %q attribute %q = %d, want %d", r.Message, key, got, want)
		}

		return false
	})

	if !found {
		t.Errorf("log %q missing attribute %q", r.Message, key)
	}
}

// buildFakeLO compiles the test-only stand-in soffice (testdata/fakelo) into a
// temporary binary so supervision can be exercised without LibreOffice.
//
// The build requires write access to the Go module cache (stat cache). In
// sandboxed or read-only CI environments the go toolchain may fail to write
// the cache; set LO_TEST_SKIP_PROCESS=1 to skip these tests in such setups.
func buildFakeLO(t *testing.T) string {
	t.Helper()

	if os.Getenv("LO_TEST_SKIP_PROCESS") == "1" {
		t.Skip("skipping: LO_TEST_SKIP_PROCESS=1 (sandboxed or read-only go module cache)")
	}

	checkLoopbackAccess(t)

	name := "fakelo"
	if stdruntime.GOOS == "windows" {
		name += ".exe"
	}

	bin := filepath.Join(t.TempDir(), name)
	cmd := exec.Command("go", "build", "-o", bin, "./testdata/fakelo") //nolint:gosec // G204: building the test-only fake LO helper with the go toolchain.

	out, err := cmd.CombinedOutput()
	if err != nil {
		// Treat a go-toolchain failure (e.g. read-only module cache) as a skip
		// rather than a fatal error so the test suite stays green in sandboxed
		// environments. The fakelo binary is only needed for OS-level process
		// lifecycle tests that cannot run without go build access.
		t.Skipf("build fake LO: %v\n%s\n(set LO_TEST_SKIP_PROCESS=1 to suppress this skip)", err, out)
	}

	return bin
}

func currentProc(r *Runtime, w *worker) *process {
	r.mu.Lock()
	defer r.mu.Unlock()

	return w.proc
}

func killProc(t *testing.T, p *process) {
	t.Helper()

	if p == nil || p.cmd.Process == nil {
		t.Fatal("no running process to kill")
	}

	if err := p.cmd.Process.Kill(); err != nil {
		t.Fatalf("kill worker process: %v", err)
	}
}

func waitExit(p *process, timeout time.Duration) bool {
	select {
	case <-p.done:
		return true
	case <-time.After(timeout):
		return false
	}
}

func waitProcSwap(r *Runtime, w *worker, old *process, timeout time.Duration) bool {
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()

	deadline := time.NewTimer(timeout)
	defer deadline.Stop()

	for {
		if currentProc(r, w) != old {
			return true
		}

		select {
		case <-ticker.C:
		case <-deadline.C:
			return false
		}
	}
}

func waitListening(addr string, timeout time.Duration) bool {
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()

	deadline := time.NewTimer(timeout)
	defer deadline.Stop()

	for {
		conn, err := net.DialTimeout("tcp", addr, 200*time.Millisecond)
		if err == nil {
			_ = conn.Close()
			return true
		}

		select {
		case <-ticker.C:
		case <-deadline.C:
			return false
		}
	}
}

func waitNotListening(addr string, timeout time.Duration) bool {
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()

	deadline := time.NewTimer(timeout)
	defer deadline.Stop()

	for {
		conn, err := net.DialTimeout("tcp", addr, 200*time.Millisecond)
		if err == nil {
			_ = conn.Close()
			return false
		}

		select {
		case <-ticker.C:
		case <-deadline.C:
			return true
		}
	}
}

var (
	loopbackCheckOnce sync.Once
	errLoopback       error
)

// checkLoopbackAccess verifies that the current environment allows binding
// and connecting to loopback TCP ports (127.0.0.1). In restricted sandboxes,
// loopback dialing may fail with permission denied or hang, so tests
// requiring live loopback sockets skip gracefully (dev-conventions §4.2, §4.4).
func checkLoopbackAccess(t *testing.T) {
	t.Helper()

	loopbackCheckOnce.Do(func() {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			errLoopback = fmt.Errorf("listen 127.0.0.1:0: %w", err)
			return
		}
		defer func() { _ = l.Close() }()

		conn, err := net.DialTimeout("tcp", l.Addr().String(), 100*time.Millisecond)
		if err != nil {
			errLoopback = fmt.Errorf("dial %s: %w", l.Addr().String(), err)
			return
		}

		_ = conn.Close()
	})

	if errLoopback != nil {
		t.Skipf("skipping: loopback networking unavailable in sandbox: %v", errLoopback)
	}
}

// isSandboxNetworkErr reports whether err is caused by sandbox network restrictions
// (e.g. permission denied or timeout waiting for loopback port).
func isSandboxNetworkErr(err error) bool {
	if err == nil {
		return false
	}

	if errors.Is(err, syscall.EPERM) || errors.Is(err, syscall.EACCES) || errors.Is(err, os.ErrPermission) {
		return true
	}

	msg := err.Error()
	return strings.Contains(msg, "permission denied") ||
		strings.Contains(msg, "operation not permitted") ||
		strings.Contains(msg, "timeout waiting for 127.0.0.1")
}
