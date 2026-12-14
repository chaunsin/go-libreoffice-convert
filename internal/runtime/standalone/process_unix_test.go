// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package standalone

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/chaunsin/go-libreoffice-convert/internal/platform"
)

// TestStopKillsProcessGroup verifies that stopping a worker reaps grandchildren
// in its process group, not just the direct child (the orphaned soffice.bin
// scenario). Without group signaling the grandchild survives stop.
//
// This test deliberately uses a real child process: process-group membership,
// SIGKILL delivery and reaping are OS behaviors that an in-memory test double
// cannot reproduce. Other supervision tests use the same fake LO binary but
// observe process handles and done channels rather than asserting timing.
func TestStopKillsProcessGroup(t *testing.T) {
	exe := buildFakeLO(t)
	t.Setenv("FAKELLO_SPAWN_CHILD", "1")

	port, err := allocPort()
	if err != nil {
		if isSandboxNetworkErr(err) {
			t.Skipf("skipping: allocPort failed due to sandbox restriction: %v", err)
		}

		t.Fatalf("allocPort: %v", err)
	}

	dirs := workerDirs{profile: t.TempDir(), tmp: t.TempDir(), logs: t.TempDir()}

	p, err := startProcess(exe, port, dirs)
	if err != nil {
		t.Fatalf("startProcess: %v", err)
	}

	t.Cleanup(func() { _ = p.stop(2 * time.Second) })

	if err := waitReady(t.Context(), p, port, 5*time.Second); err != nil {
		if isSandboxNetworkErr(err) {
			t.Skipf("skipping: waitReady failed due to sandbox restriction: %v", err)
		}

		t.Fatalf("waitReady: %v", err)
	}

	gpid := waitGrandchildPid(t, filepath.Join(dirs.logs, "soffice.log"))

	if err := p.stop(2 * time.Second); err != nil {
		t.Fatalf("stop: %v", err)
	}

	deadline := time.Now().Add(5 * time.Second)
	for syscall.Kill(gpid, 0) == nil {
		if time.Now().After(deadline) {
			t.Fatalf("grandchild %d survived process-group stop", gpid)
		}

		time.Sleep(20 * time.Millisecond)
	}
}

func TestProcessStopGraceful(t *testing.T) {
	cmd := exec.Command("sleep", "10")
	platform.SetProcessGroup(cmd)

	if err := cmd.Start(); err != nil {
		t.Fatalf("start: %v", err)
	}

	p := &process{
		cmd:  cmd,
		done: make(chan struct{}),
	}
	go func() {
		_ = cmd.Wait()

		close(p.done)
	}()

	if err := p.stop(time.Second); err != nil {
		t.Fatalf("stop graceful failed: %v", err)
	}
}

func TestProcessStopSIGKILLFallback(t *testing.T) {
	cmd := startIgnoringTERM(t)

	p := &process{cmd: cmd, done: make(chan struct{})}
	go func() {
		_ = cmd.Wait()

		close(p.done)
	}()

	if err := p.stop(100 * time.Millisecond); err != nil {
		t.Fatalf("stop with SIGKILL fallback failed: %v", err)
	}

	status, ok := cmd.ProcessState.Sys().(syscall.WaitStatus)
	if !ok || status.Signal() != syscall.SIGKILL {
		t.Fatalf("process exit = %v, want SIGKILL", cmd.ProcessState)
	}
}

func TestProcessStopTimeoutAfterKill(t *testing.T) {
	cmd := startIgnoringTERM(t)
	defer func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}()

	// Synthetic process where p.done is never closed, even though the OS process is killed.
	p := &process{
		cmd:  cmd,
		done: make(chan struct{}),
	}

	err := p.stop(10 * time.Millisecond)
	if err == nil {
		t.Fatal("expected timeout error after kill, got nil")
	}

	if !strings.Contains(err.Error(), "process did not exit within") &&
		!strings.Contains(err.Error(), "timeout waiting for process") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestProcessStopKillGroupError(t *testing.T) {
	cmd := &exec.Cmd{Process: &os.Process{Pid: -1}}
	p := &process{
		cmd:  cmd,
		done: make(chan struct{}),
	}

	err := p.stop(10 * time.Millisecond)
	if err == nil {
		t.Fatal("expected kill error, got nil")
	}

	if !strings.Contains(err.Error(), "kill process") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestProcessStopAlreadyDoneAndNil(t *testing.T) {
	done := make(chan struct{})
	close(done)

	// Already-exited process must return nil without signaling invalid/reused PID.
	pDone := &process{
		cmd:  &exec.Cmd{Process: &os.Process{Pid: -1}},
		done: done,
	}
	if err := pDone.stop(10 * time.Millisecond); err != nil {
		t.Fatalf("stop on exited process = %v, want nil", err)
	}

	pNilCmd := &process{done: make(chan struct{})}
	if err := pNilCmd.stop(10 * time.Millisecond); err != nil {
		t.Fatalf("stop with nil cmd = %v, want nil", err)
	}

	pNilProc := &process{cmd: &exec.Cmd{}, done: make(chan struct{})}
	if err := pNilProc.stop(10 * time.Millisecond); err != nil {
		t.Fatalf("stop with nil cmd.Process = %v, want nil", err)
	}
}

// startIgnoringTERM signals readiness after installing the signal disposition.
// exec keeps the same PID and the ignored signals, with no grandchild to reap.
func startIgnoringTERM(t *testing.T) *exec.Cmd {
	t.Helper()

	cmd := exec.Command("sh", "-c", "trap '' TERM INT; printf R; exec sleep 10")
	platform.SetProcessGroup(cmd)

	ready, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}

	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}

	if _, err := io.ReadFull(ready, make([]byte, 1)); err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()

		t.Fatalf("wait for signal trap: %v", err)
	}
	return cmd
}

func waitGrandchildPid(t *testing.T, logPath string) int {
	t.Helper()

	deadline := time.Now().Add(5 * time.Second)

	for time.Now().Before(deadline) {
		data, err := os.ReadFile(logPath)
		if err == nil {
			for line := range strings.SplitSeq(string(data), "\n") {
				if pid, ok := strings.CutPrefix(line, "grandchild "); ok {
					if n, aerr := strconv.Atoi(pid); aerr == nil {
						return n
					}
				}
			}
		}

		time.Sleep(20 * time.Millisecond)
	}

	t.Fatal("grandchild pid never appeared in the worker log")
	return 0
}
