// Copyright (c) 2024-2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package platform

import (
	"os"
	"syscall"
)

// GracefulSignal asks a process the SDK started to exit cleanly. The caller
// waits for exit and escalates to Kill on timeout (design.md §6.7).
func GracefulSignal(p *os.Process) error {
	return p.Signal(syscall.SIGTERM)
}
