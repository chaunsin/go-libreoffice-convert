// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

//go:build windows

package platform

import (
	"fmt"
	"os"
	"os/exec"
)

// SetProcessGroup is a no-op on Windows: process trees are owned by the Job
// Object created in StartProcessTree (process_tree_windows.go), not by POSIX
// process groups.
func SetProcessGroup(_ *exec.Cmd) {}

// GracefulSignal terminates a process the SDK started. Windows has no SIGTERM
// for a detached headless process, so Kill is the graceful path here; the
// caller still waits for exit before cleaning up (design.md §6.7). Standalone
// workers use the Job Object and UNO terminate path instead; this remains the
// fallback when no tree handle exists.
func GracefulSignal(p *os.Process) error {
	if p == nil {
		return nil
	}

	if p.Pid <= 0 {
		return fmt.Errorf("platform: invalid process pid %d", p.Pid)
	}

	return p.Kill()
}

// KillGroup mirrors GracefulSignal on Windows: a tree started through
// StartProcessTree is closed as a Job Object, so this fallback only signals the
// direct child when no tree handle exists.
func KillGroup(p *os.Process) error {
	return GracefulSignal(p)
}
