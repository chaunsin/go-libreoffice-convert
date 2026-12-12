// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package platform

import (
	"bufio"
	"errors"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
	"testing"
	"time"
)

// TestProcessHelper is a subprocess entry point invoked by tests to test signal
// handling and process group behavior.
func TestProcessHelper(t *testing.T) {
	mode := os.Getenv("GO_WANT_PLATFORM_HELPER")
	if mode == "" {
		return
	}

	switch mode {
	case "sleep":
		sigChan := make(chan os.Signal, 1)
		signal.Notify(sigChan, syscall.SIGTERM, syscall.SIGINT)

		// Signal readiness to parent.
		_, _ = os.Stdout.WriteString("READY\n")

		<-sigChan

		os.Exit(0)

	case "ignore-term":
		sigChan := make(chan os.Signal, 10)
		signal.Notify(sigChan, syscall.SIGTERM)

		// Signal readiness to parent.
		_, _ = os.Stdout.WriteString("READY\n")

		// Ignore SIGTERM until timeout.
		timeout := time.After(10 * time.Second)

		for {
			select {
			case <-sigChan:
				// Dropped SIGTERM intentionally.
			case <-timeout:
				os.Exit(0)
			}
		}
	}
}

func TestSetProcessGroupNilSysProcAttr(t *testing.T) {
	cmd := &exec.Cmd{}
	if cmd.SysProcAttr != nil {
		t.Fatal("expected nil SysProcAttr initially")
	}

	SetProcessGroup(cmd)

	if cmd.SysProcAttr == nil {
		t.Fatal("SysProcAttr is nil after SetProcessGroup")
	}

	if !cmd.SysProcAttr.Setpgid {
		t.Error("Setpgid is false, want true")
	}
}

func TestManagedProcessTreeRSS(t *testing.T) {
	cmd := exec.Command(os.Args[0], "-test.run=^TestProcessHelper$") //nolint:gosec // Only starts this test binary with a fixed helper pattern.

	cmd.Env = append(os.Environ(), "GO_WANT_PLATFORM_HELPER=sleep")

	tree, err := StartProcessTree(cmd)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = KillGroup(cmd.Process)
		_ = cmd.Wait()
		_ = tree.Close()
	}()

	rss, err := tree.ResidentBytes(t.Context())
	if errors.Is(err, os.ErrPermission) || errors.Is(err, syscall.EPERM) {
		t.Skipf("host sandbox prevents RSS sampling: %v", err)
	}

	if err != nil || rss <= 0 {
		t.Fatalf("owned process RSS = %d, %v", rss, err)
	}
}

func TestSetProcessGroupExistingSysProcAttr(t *testing.T) {
	cmd := &exec.Cmd{
		SysProcAttr: &syscall.SysProcAttr{},
	}

	SetProcessGroup(cmd)

	if !cmd.SysProcAttr.Setpgid {
		t.Error("Setpgid is false, want true")
	}
}

func TestProcessGroupLeaderPID(t *testing.T) {
	cmd := startHelper(t, "sleep")

	t.Cleanup(func() {
		if cmd.Process != nil {
			_ = KillGroup(cmd.Process)
			_ = cmd.Wait()
		}
	})

	pgid, err := syscall.Getpgid(cmd.Process.Pid)
	if err != nil {
		t.Fatalf("Getpgid(%d): %v", cmd.Process.Pid, err)
	}

	if pgid != cmd.Process.Pid {
		t.Errorf("pgid = %d, want %d (must be group leader)", pgid, cmd.Process.Pid)
	}

	if err := GracefulSignal(cmd.Process); err != nil {
		t.Fatalf("GracefulSignal: %v", err)
	}

	_ = cmd.Wait()
}

func TestGracefulSignal(t *testing.T) {
	cmd := startHelper(t, "sleep")

	done := make(chan error, 1)

	go func() {
		done <- cmd.Wait()
	}()

	if err := GracefulSignal(cmd.Process); err != nil {
		t.Fatalf("GracefulSignal: %v", err)
	}

	select {
	case err := <-done:
		if err != nil {
			t.Logf("process exited as expected: %v", err)
		}
	case <-time.After(3 * time.Second):
		_ = KillGroup(cmd.Process)

		t.Fatal("process did not exit within timeout after GracefulSignal")
	}
}

func TestKillGroup(t *testing.T) {
	cmd := startHelper(t, "ignore-term")

	done := make(chan error, 1)

	go func() {
		done <- cmd.Wait()
	}()

	// SIGTERM should be ignored.
	if err := GracefulSignal(cmd.Process); err != nil {
		t.Fatalf("GracefulSignal: %v", err)
	}

	select {
	case waitErr := <-done:
		t.Fatalf("process exited unexpectedly on GracefulSignal despite ignoring SIGTERM: %v", waitErr)
	case <-time.After(200 * time.Millisecond):
		// Process is still running, as expected.
	}

	// Escalate to KillGroup.
	if err := KillGroup(cmd.Process); err != nil {
		t.Fatalf("KillGroup: %v", err)
	}

	select {
	case waitErr := <-done:
		if waitErr != nil {
			t.Logf("process terminated as expected: %v", waitErr)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("process did not exit after KillGroup")
	}
}

func TestSignalInvalidProcess(t *testing.T) {
	if err := GracefulSignal(nil); err != nil {
		t.Errorf("GracefulSignal(nil) = %v, want nil", err)
	}

	if err := KillGroup(nil); err != nil {
		t.Errorf("KillGroup(nil) = %v, want nil", err)
	}

	// A fake process with an impossible or already dead PID.
	fakeProc := &os.Process{Pid: 9999999}

	if err := GracefulSignal(fakeProc); err == nil {
		t.Error("GracefulSignal on dead PID expected error, got nil")
	}

	if err := KillGroup(fakeProc); err == nil {
		t.Error("KillGroup on dead PID expected error, got nil")
	}
}

func TestSetProcessGroupNilCmd(t *testing.T) {
	SetProcessGroup(nil)
}

func TestSignalNonPositivePID(t *testing.T) {
	for _, pid := range []int{0, -1} {
		proc := &os.Process{Pid: pid}
		if err := GracefulSignal(proc); err == nil {
			t.Errorf("GracefulSignal(pid=%d) = nil, want error", pid)
		}

		if err := KillGroup(proc); err == nil {
			t.Errorf("KillGroup(pid=%d) = nil, want error", pid)
		}
	}
}

func startHelper(t *testing.T, mode string) *exec.Cmd {
	t.Helper()

	//nolint:gosec // G204: invoking test binary itself with fixed args is safe for test helper process.
	cmd := exec.Command(os.Args[0], "-test.run=TestProcessHelper", "--")

	cmd.Env = append(os.Environ(), "GO_WANT_PLATFORM_HELPER="+mode)

	SetProcessGroup(cmd)

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("stdout pipe: %v", err)
	}

	if startErr := cmd.Start(); startErr != nil {
		t.Fatalf("start helper (%s): %v", mode, startErr)
	}

	reader := bufio.NewReader(stdout)

	line, err := reader.ReadString('\n')
	if err != nil || line != "READY\n" {
		t.Fatalf("failed waiting for helper readiness: %v", err)
	}

	return cmd
}
