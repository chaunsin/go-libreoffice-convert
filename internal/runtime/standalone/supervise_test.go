// Copyright (c) 2024-2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package standalone

import (
	"context"
	"net"
	"os/exec"
	"path/filepath"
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
}

// buildFakeLO compiles the test-only stand-in soffice (testdata/fakelo) into a
// temporary binary so supervision can be exercised without LibreOffice.
func buildFakeLO(t *testing.T) string {
	t.Helper()

	bin := filepath.Join(t.TempDir(), "fakelo")
	cmd := exec.Command("go", "build", "-o", bin, "./testdata/fakelo") //nolint:gosec // G204: building the test-only fake LO helper with the go toolchain.

	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build fake LO: %v\n%s", err, out)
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
	deadline := time.Now().Add(timeout)

	for time.Now().Before(deadline) {
		if currentProc(r, w) != old {
			return true
		}

		time.Sleep(10 * time.Millisecond)
	}

	return false
}

func waitListening(addr string, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)

	for time.Now().Before(deadline) {
		conn, err := net.DialTimeout("tcp", addr, 200*time.Millisecond)
		if err == nil {
			_ = conn.Close()
			return true
		}

		time.Sleep(20 * time.Millisecond)
	}

	return false
}

func waitNotListening(addr string, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)

	for time.Now().Before(deadline) {
		conn, err := net.DialTimeout("tcp", addr, 200*time.Millisecond)
		if err == nil {
			_ = conn.Close()
			return false
		}

		time.Sleep(20 * time.Millisecond)
	}

	return true
}
