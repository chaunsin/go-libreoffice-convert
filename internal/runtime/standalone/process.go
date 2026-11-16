// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package standalone

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/chaunsin/go-libreoffice-convert/internal/platform"
	"github.com/chaunsin/go-libreoffice-convert/internal/uno"
)

type process struct {
	cmd  *exec.Cmd
	done chan struct{}
}

// startProcess launches one headless LibreOffice worker bound to a loopback
// port with its own profile (design.md §6.4). Standalone never listens on
// 0.0.0.0.
func startProcess(exe string, port int, dirs workerDirs) (*process, error) {
	profileURL, err := uno.FileURL(dirs.profile)
	if err != nil {
		return nil, err
	}

	logPath := filepath.Join(dirs.logs, "soffice.log")

	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, fmt.Errorf("standalone: open log: %w", err)
	}

	args := []string{
		"--headless", "--nologo", "--nodefault", "--norestore", "--nofirststartwizard",
		"-env:UserInstallation=" + profileURL,
		fmt.Sprintf("--accept=socket,host=127.0.0.1,port=%d;urp;StarOffice.ComponentContext", port),
	}
	cmd := exec.Command(exe, args...) //nolint:gosec // G204: launching the discovered LibreOffice executable is the Standalone runtime's purpose (design.md §6.4).
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	// Own process group so stop can reap the soffice→oosplash→soffice.bin chain.
	platform.SetProcessGroup(cmd)

	if err := cmd.Start(); err != nil {
		_ = logFile.Close()
		return nil, fmt.Errorf("standalone: start soffice: %w", err)
	}

	p := &process{cmd: cmd, done: make(chan struct{})}
	go func() {
		_ = cmd.Wait()
		_ = logFile.Close()

		close(p.done)
	}()
	return p, nil
}

// waitReady polls the loopback port until the acceptor listens. Process ready
// is not service ready: the engine's UNO handshake confirms the latter
// (design.md §6.5).
func waitReady(ctx context.Context, p *process, port int, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	addr := endpoint(port)

	for {
		if err := ctx.Err(); err != nil {
			return err
		}

		select {
		case <-p.done:
			return fmt.Errorf("standalone: soffice exited before listening on %s", addr)
		default:
		}

		conn, err := net.DialTimeout("tcp", addr, 200*time.Millisecond)
		if err == nil {
			_ = conn.Close()
			return nil
		}

		if time.Now().After(deadline) {
			return fmt.Errorf("standalone: timeout waiting for %s: %w", addr, err)
		}

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// stop terminates a process the SDK started: graceful signal to the whole
// process group, wait, then group kill (design.md §6.7). Group-wide signaling
// reaps grandchildren that would otherwise be orphaned. It never signals a
// process it did not start.
func (p *process) stop(timeout time.Duration) {
	_ = platform.GracefulSignal(p.cmd.Process)
	select {
	case <-p.done:
		return
	case <-time.After(timeout):
	}

	_ = platform.KillGroup(p.cmd.Process)
	<-p.done
}
