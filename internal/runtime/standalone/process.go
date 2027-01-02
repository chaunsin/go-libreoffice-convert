// Copyright (c) 2026-2027 chaunsin
// SPDX-License-Identifier: Apache-2.0

package standalone

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/chaunsin/go-libreoffice-convert/internal/platform"
	"github.com/chaunsin/go-libreoffice-convert/internal/uno"
)

// ErrProcessExited reports that a launched LibreOffice process exited before
// its UNO acceptor became ready. Callers may match it with errors.Is.
var ErrProcessExited = errors.New("standalone: process exited")

type process struct {
	cmd      *exec.Cmd
	done     chan struct{}
	tree     *platform.ProcessTree
	port     int
	ready    atomic.Bool
	stopOnce sync.Once
	stopErr  error
	treeErr  error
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
	cmd.Env = withTempEnv(os.Environ(), dirs.tmp)
	cmd.Stdout = logFile
	cmd.Stderr = logFile

	tree, err := platform.StartProcessTree(cmd)
	if err != nil {
		_ = logFile.Close()
		return nil, fmt.Errorf("standalone: start soffice: %w", err)
	}

	p := &process{cmd: cmd, tree: tree, port: port, done: make(chan struct{})}
	go func() {
		_ = cmd.Wait()
		_ = logFile.Close()
		p.treeErr = tree.Close()

		close(p.done)
	}()
	return p, nil
}

// waitReady polls the loopback port until the acceptor listens. Process ready
// is not service ready: the engine's UNO handshake confirms the latter
// (design.md §6.5). timeout is the deadline for this readiness attempt; a
// shorter deadline carried by parent takes precedence.
func waitReady(parent context.Context, p *process, port int, timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()

	addr := endpoint(port)
	dialer := net.Dialer{Timeout: 200 * time.Millisecond}

	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()

	for {
		// An exited process never becomes ready; report that ahead of a dial.
		select {
		case <-p.done:
			return fmt.Errorf("%w: soffice exited before listening on %s", ErrProcessExited, addr)
		default:
		}

		conn, err := dialer.DialContext(ctx, "tcp4", addr)
		if err == nil {
			if runtime.GOOS == "windows" && p.tree != nil {
				err = p.tree.VerifyTCPPeer(conn)
			}

			_ = conn.Close()

			if err == nil {
				p.ready.Store(true)
				return nil
			}
		}

		select {
		case <-ctx.Done():
			if parent.Err() != nil {
				return parent.Err()
			}
			return fmt.Errorf("standalone: timeout waiting for %s: %w", addr, err)
		case <-p.done:
			return fmt.Errorf("%w: soffice exited before listening on %s", ErrProcessExited, addr)
		case <-ticker.C:
		}
	}
}

// readyAlive reports whether p passed its readiness check and has not exited.
// ready stays true after process exit, so done must be checked too. A nil
// receiver is not alive.
func (p *process) readyAlive() bool {
	if p == nil || !p.ready.Load() {
		return false
	}

	select {
	case <-p.done:
		return false
	default:
		return true
	}
}

// stop terminates a process the SDK started (design.md §6.7). On Unix it sends
// SIGTERM to the whole process group, waits, then sends SIGKILL to the group so
// grandchildren are reaped rather than orphaned. On Windows with a Job Object
// (windowsJob) it requests UNO termination when ready (closing the Job Object
// on timeout or when not ready); otherwise it uses platform.GracefulSignal and
// platform.KillGroup. It never signals a process it did not start. All waits
// are bounded: if the kill fails (EPERM/already reaped) or the process is
// uninterruptible, cmd.Wait may never return, so an unbounded receive here
// would hang the caller forever.
func (p *process) stop(timeout time.Duration) error {
	p.stopOnce.Do(func() { p.stopErr = p.stopTree(timeout) })
	return p.stopErr
}

func (p *process) stopTree(timeout time.Duration) error {
	// Skip signaling when the process has already exited and been reaped,
	// preventing signals from hitting a reused PID.
	select {
	case <-p.done:
		return p.treeErr
	default:
	}

	if p.cmd == nil || p.cmd.Process == nil {
		return nil
	}

	// A process that already exited cannot be signaled; p.done below is the
	// authoritative outcome, so the graceful-signal error is benign.
	windowsJob := runtime.GOOS == "windows" && p.tree != nil

	var gracefulErr error

	if windowsJob {
		if p.ready.Load() {
			ctx, cancel := context.WithTimeout(context.Background(), timeout)
			gracefulErr = p.requestExit(ctx)

			cancel()
		} else {
			gracefulErr = ErrProcessExited
		}
	} else {
		_ = platform.GracefulSignal(p.cmd.Process)
	}

	if gracefulErr == nil {
		select {
		case <-p.done:
			return p.treeErr
		case <-time.After(timeout):
		}
	}

	select {
	case <-p.done:
		return p.treeErr
	default:
	}

	var killErr error
	if windowsJob {
		killErr = p.tree.Close()
	} else {
		killErr = platform.KillGroup(p.cmd.Process)
	}

	select {
	case <-p.done:
		return p.treeErr
	case <-time.After(timeout):
	}

	if killErr != nil {
		return fmt.Errorf("standalone: kill process %d: %w; process did not exit within %s", p.cmd.Process.Pid, killErr, timeout)
	}
	return fmt.Errorf("standalone: timeout waiting for process %d to exit within %s after kill", p.cmd.Process.Pid, timeout)
}

func (p *process) requestExit(ctx context.Context) error {
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp4", endpoint(p.port))
	if err != nil {
		return err
	}

	if verifyErr := p.tree.VerifyTCPPeer(conn); verifyErr != nil {
		_ = conn.Close()
		return fmt.Errorf("standalone: verify graceful shutdown peer: %w", verifyErr)
	}

	// Verify the same connection that carries Terminate. A second dial
	// could reach a replacement listener after the original peer exits.
	session, err := uno.DialConn(ctx, conn, uno.ComponentContextName, nil)
	if err != nil {
		return err
	}
	defer func() { _ = session.Close() }()

	desktop, err := session.DesktopAccess(ctx)
	if err != nil {
		return err
	}

	defer func() { _ = desktop.Release() }()

	result, _, err := desktop.Call(ctx, uno.Terminate)
	if err != nil {
		return err
	}

	if result != true {
		return errors.New("standalone: LibreOffice declined graceful shutdown")
	}
	return nil
}

func withTempEnv(base []string, tmpDir string) []string {
	env := make([]string, 0, len(base)+3)
	for _, kv := range base {
		k, _, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}

		if strings.EqualFold(k, "TMPDIR") || strings.EqualFold(k, "TEMP") || strings.EqualFold(k, "TMP") {
			continue
		}

		env = append(env, kv)
	}

	return append(env, "TMPDIR="+tmpDir, "TEMP="+tmpDir, "TMP="+tmpDir)
}
