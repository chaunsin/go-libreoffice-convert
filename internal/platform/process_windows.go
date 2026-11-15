// Copyright (c) 2024-2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

//go:build windows

package platform

import "os"

// GracefulSignal terminates a process the SDK started. Windows has no SIGTERM
// for a detached headless process, so Kill is the graceful path here; the
// caller still waits for exit before cleaning up (design.md §6.7).
func GracefulSignal(p *os.Process) error {
	return p.Kill()
}
