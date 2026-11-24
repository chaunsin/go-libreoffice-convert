// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

//go:build windows

package platform

import (
	"fmt"
	"os"
	"os/exec"
)

// SetProcessGroup is a no-op on Windows: there are no POSIX process groups.
// Only the direct child is managed; reaping a whole process tree would require
// Job Objects, which the current Windows behavior deliberately does not use.
func SetProcessGroup(_ *exec.Cmd) {}

// GracefulSignal terminates a process the SDK started. Windows has no SIGTERM
// for a detached headless process, so Kill is the graceful path here; the
// caller still waits for exit before cleaning up (design.md §6.7).
func GracefulSignal(p *os.Process) error {
	if p == nil {
		return nil
	}

	if p.Pid <= 0 {
		return fmt.Errorf("platform: invalid process pid %d", p.Pid)
	}

	return p.Kill()
}

// KillGroup mirrors GracefulSignal on Windows: without process groups only the
// direct child can be signaled, so grandchildren (if any) are not reaped.
func KillGroup(p *os.Process) error {
	return GracefulSignal(p)
}
