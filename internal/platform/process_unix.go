// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package platform

import (
	"os"
	"os/exec"
	"syscall"
)

// SetProcessGroup puts the child in its own process group (pgid == pid) so
// termination can reap the whole soffice→oosplash→soffice.bin chain instead of
// orphaning grandchildren (design.md §6.7).
func SetProcessGroup(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}

	cmd.SysProcAttr.Setpgid = true
}

// GracefulSignal asks the process group the SDK started to exit cleanly. p must
// have been started with SetProcessGroup. The caller waits for exit and
// escalates to KillGroup on timeout (design.md §6.7).
func GracefulSignal(p *os.Process) error {
	if p == nil {
		return nil
	}

	return syscall.Kill(-p.Pid, syscall.SIGTERM)
}

// KillGroup force-kills the process group the SDK started, reaping members that
// ignored SIGTERM. p must have been started with SetProcessGroup.
func KillGroup(p *os.Process) error {
	if p == nil {
		return nil
	}

	return syscall.Kill(-p.Pid, syscall.SIGKILL)
}
