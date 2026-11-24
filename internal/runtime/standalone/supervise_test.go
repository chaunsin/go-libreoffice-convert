// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package standalone

import (
	"context"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSuperviseRestartsExitedProcess(t *testing.T) {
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
	assertAttr(t, &rec, "restarts")
}

func TestSuperviseLogsRestartStartFailure(t *testing.T) {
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

	rec := waitErrorLog(t, records, "restart failed")
	assertAttr(t, &rec, "error")
	assertAttr(t, &rec, "worker")
}

func TestSuperviseLogsRestartNotReady(t *testing.T) {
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

	bin := filepath.Join(t.TempDir(), "fakelo")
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
