// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

// Package standalone implements the default run mode: the SDK discovers,
// starts and manages its own headless LibreOffice processes, one per worker,
// each on a loopback port with an independent profile (docs/design.md §6).
package standalone

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/chaunsin/go-libreoffice-convert/internal/platform"
	"github.com/chaunsin/go-libreoffice-convert/internal/runtime"
	"github.com/chaunsin/go-libreoffice-convert/transport"
)

var _ runtime.Runtime = (*Runtime)(nil)

// Config mirrors the public loconvert.StandaloneConfig (design.md §8.4).
type Config struct {
	Executable      string
	WorkerCount     int
	RuntimeDir      string
	ProfileDir      string
	StartupTimeout  time.Duration
	ShutdownTimeout time.Duration
	RestartLimit    int
	RestartBackoff  time.Duration
	// Logger receives supervision events (restart failures, limit exhaustion);
	// nil means slog.Default().
	Logger *slog.Logger
}

// Runtime starts and owns one LibreOffice process per worker.
type Runtime struct {
	cfg        Config
	exe        string
	sessionDir string
	workers    []*worker
	tr         transport.Transport

	stopCh  chan struct{} // closed by Close to stop supervision
	mu      sync.Mutex    // guards closing and each worker's proc/restarts
	closing bool
	wg      sync.WaitGroup // tracks supervision goroutines
}

type worker struct {
	id       string
	port     int
	dirs     workerDirs
	proc     *process // guarded by Runtime.mu
	restarts int      // guarded by Runtime.mu
}

// New validates the configuration and discovers the executable. It does not
// start processes; Start does (design.md §6.1).
func New(cfg Config) (*Runtime, error) {
	if cfg.WorkerCount <= 0 {
		cfg.WorkerCount = 1
	}

	if cfg.StartupTimeout <= 0 {
		cfg.StartupTimeout = 30 * time.Second
	}

	if cfg.ShutdownTimeout <= 0 {
		cfg.ShutdownTimeout = 10 * time.Second
	}

	if cfg.RestartLimit <= 0 {
		cfg.RestartLimit = 3
	}

	if cfg.RestartBackoff <= 0 {
		cfg.RestartBackoff = time.Second
	}

	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}

	exe, err := platform.DiscoverExecutable(cfg.Executable)
	if err != nil {
		return nil, err
	}

	base := cfg.RuntimeDir
	if cfg.ProfileDir != "" {
		base = cfg.ProfileDir
	}

	if base == "" {
		base = filepath.Join(os.TempDir(), "go-libreoffice-convert")
	}

	if mkErr := os.MkdirAll(base, 0o700); mkErr != nil {
		return nil, fmt.Errorf("standalone: runtime dir: %w", mkErr)
	}

	if secErr := secureBaseDir(base); secErr != nil {
		return nil, fmt.Errorf("standalone: runtime dir: %w", secErr)
	}

	sessionDir, err := os.MkdirTemp(base, "session-")
	if err != nil {
		return nil, fmt.Errorf("standalone: session dir: %w", err)
	}

	return &Runtime{
		cfg:        cfg,
		exe:        exe,
		sessionDir: sessionDir,
		tr:         transport.NewTCP(),
		stopCh:     make(chan struct{}),
	}, nil
}

// Start launches every worker and waits for its acceptor to listen, then keeps
// a supervision goroutine per worker to restart unexpected exits. A failure
// stops the workers already started so no process is leaked.
func (r *Runtime) Start(ctx context.Context) error {
	for i := range r.cfg.WorkerCount {
		id := fmt.Sprintf("worker-%03d", i+1)

		dirs, err := makeWorkerDirs(r.sessionDir, id)
		if err != nil {
			_ = r.Close()
			return err
		}

		port, err := allocPort()
		if err != nil {
			_ = r.Close()
			return err
		}

		proc, err := startProcess(r.exe, port, dirs)
		if err != nil {
			_ = r.Close()
			return err
		}

		w := &worker{id: id, port: port, dirs: dirs, proc: proc}
		r.workers = append(r.workers, w)

		if err := waitReady(ctx, proc, port, r.cfg.StartupTimeout); err != nil {
			_ = r.Close()
			return err
		}

		r.wg.Add(1)
		go r.supervise(w) //nolint:gosec // G118: supervision is runtime-scoped (stopCh), deliberately outliving the startup context.
	}

	return nil
}

// Endpoints returns one loopback endpoint per worker.
func (r *Runtime) Endpoints() []string {
	out := make([]string, 0, len(r.workers))
	for _, w := range r.workers {
		out = append(out, endpoint(w.port))
	}

	return out
}

// Transport returns the loopback TCP transport (design.md §3.3).
func (r *Runtime) Transport() transport.Transport { return r.tr }

// Close terminates only the processes this runtime started and removes the
// session directory (design.md §6.7). It first stops supervision so no worker
// is restarted during shutdown, then waits for the goroutines to exit. It is
// idempotent.
func (r *Runtime) Close() error {
	r.mu.Lock()
	if r.closing {
		r.mu.Unlock()
		return nil
	}

	r.closing = true
	r.mu.Unlock()

	close(r.stopCh)
	r.wg.Wait()

	r.mu.Lock()
	workers := r.workers
	r.workers = nil
	r.mu.Unlock()

	var errs []error

	for _, w := range workers {
		if w.proc != nil {
			if err := w.proc.stop(r.cfg.ShutdownTimeout); err != nil {
				errs = append(errs, err)
			}
		}
	}

	if r.sessionDir != "" {
		_ = os.RemoveAll(r.sessionDir)
		r.sessionDir = ""
	}

	return errors.Join(errs...)
}

// secureBaseDir forces 0700 on the base dir. MkdirAll leaves pre-existing
// permissions untouched, so a world-readable base left on a shared /tmp would
// expose profiles and logs to other users; a base owned by someone else fails
// the chmod and aborts New instead of running in an unsafe directory.
func secureBaseDir(base string) error {
	info, err := os.Stat(base)
	if err != nil {
		return err
	}

	if info.Mode().Perm() == 0o700 {
		return nil
	}

	return os.Chmod(base, 0o700) //nolint:gosec // G302: directories need the execute bit; 0700 is the private-dir contract (design.md §6.3).
}
