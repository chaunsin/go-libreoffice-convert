// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

//go:build windows

package platform

import (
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
}
