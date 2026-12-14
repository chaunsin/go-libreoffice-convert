// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

//go:build windows

package platform

import (
	"os"
	"os/exec"
	"testing"
)

func TestSetProcessGroupWindows(t *testing.T) {
	cmd := &exec.Cmd{}
	// On Windows, SetProcessGroup is a documented no-op.
	SetProcessGroup(cmd)

	if cmd.SysProcAttr != nil {
		t.Error("expected nil SysProcAttr on Windows")
	}
}

func TestGracefulSignalAndKillGroupWindows(t *testing.T) {
	cmd := exec.Command("cmd", "/c", "timeout", "/t", "5")
	if err := cmd.Start(); err != nil {
		t.Fatalf("start cmd: %v", err)
	}

	if err := GracefulSignal(cmd.Process); err != nil {
		t.Fatalf("GracefulSignal: %v", err)
	}

	_ = cmd.Wait()

	// Calling GracefulSignal or KillGroup on an already terminated process.
	_ = GracefulSignal(cmd.Process)
	_ = KillGroup(cmd.Process)

	// Calling on nil process returns nil error without panicking.
	if err := GracefulSignal(nil); err != nil {
		t.Errorf("GracefulSignal(nil) = %v, want nil", err)
	}

	if err := KillGroup(nil); err != nil {
		t.Errorf("KillGroup(nil) = %v, want nil", err)
	}
}

func TestSignalNonPositivePIDWindows(t *testing.T) {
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
