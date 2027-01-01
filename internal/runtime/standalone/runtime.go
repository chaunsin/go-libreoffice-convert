// Copyright (c) 2026-2027 chaunsin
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
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/chaunsin/go-libreoffice-convert/internal/platform"
	"github.com/chaunsin/go-libreoffice-convert/internal/runtime"
	"github.com/chaunsin/go-libreoffice-convert/transport"
)

var (
	_ runtime.Runtime = (*Runtime)(nil)

	errRuntimeClosed = errors.New("standalone: runtime closed")
)

// Config mirrors the public loconvert.StandaloneConfig (design.md §8.4).
type Config struct {
	Executable string
	// WorkerCount is the number of local LibreOffice processes; <= 0 defaults to 1.
	WorkerCount int
	// RuntimeDir is the base directory for the per-runtime session-* directory
	// holding every worker's profile, tmp and logs. When empty (and ProfileDir
	// is empty) it defaults to filepath.Join(os.TempDir(), "go-libreoffice-convert").
	RuntimeDir string
	// ProfileDir takes precedence over RuntimeDir as the base directory for the
	// per-runtime session-* directory when non-empty.
	ProfileDir string
	// StartupTimeout bounds worker startup; <= 0 defaults to 30s.
	StartupTimeout time.Duration
	// ShutdownTimeout bounds graceful shutdown waits; <= 0 defaults to 10s.
	ShutdownTimeout time.Duration
	// RestartLimit caps cumulative restarts after unexpected worker exits; <= 0
	// defaults to 3 (0 does not disable restarts).
	RestartLimit int
	// RestartBackoff is the pause before each restart attempt; <= 0 defaults to 1s.
	RestartBackoff time.Duration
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

	stopCh    chan struct{} // closed by Close to stop supervision
	mu        sync.Mutex    // guards started, closing, workers, sessionDir and each worker's proc/restarts/recycling
	started   bool
	closing   bool
	closeOnce sync.Once
	closeErr  error
	wg        sync.WaitGroup // tracks supervision goroutines
}

// workerDirs holds the per-worker private directories (design.md §6.3): an
// independent profile, temp space and log directory.
type workerDirs struct {
	profile string
	tmp     string
	logs    string
}

type worker struct {
	id        string
	port      int
	dirs      workerDirs
	proc      *process   // guarded by Runtime.mu
	restarts  int        // guarded by Runtime.mu
	recycling chan error // reports completion of an RSS-driven restart; guarded by Runtime.mu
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
	r.mu.Lock()
	if r.closing {
		r.mu.Unlock()
		return errRuntimeClosed
	}

	if r.started {
		r.mu.Unlock()
		return errors.New("standalone: runtime already started")
	}

	r.started = true
	r.mu.Unlock()

	for i := range r.cfg.WorkerCount {
		id := fmt.Sprintf("worker-%03d", i+1)

		// Hold the lock across creation and publication so Close cannot finish
		// its cleanup between starting a process and recording it. Otherwise
		// Close could miss the process, remove the session directory, and this
		// loop would recreate it afterwards while losing the stop error.
		r.mu.Lock()
		if r.closing {
			r.mu.Unlock()
			return errRuntimeClosed
		}

		dirs, err := makeWorkerDirs(r.sessionDir, id)
		if err != nil {
			r.mu.Unlock()
			_ = r.Close()
			return err
		}

		port, err := allocPort()
		if err != nil {
			r.mu.Unlock()
			_ = r.Close()
			return err
		}

		proc, err := startProcess(r.exe, port, dirs)
		if err != nil {
			r.mu.Unlock()
			_ = r.Close()
			return err
		}

		w := &worker{id: id, port: port, dirs: dirs, proc: proc}
		r.workers = append(r.workers, w)
		r.mu.Unlock()

		if err := waitReady(ctx, proc, port, r.cfg.StartupTimeout); err != nil {
			// Close may have stopped the process while waitReady was polling.
			// Wait for that cleanup and report the close instead of a
			// misleading readiness error.
			r.mu.Lock()
			closing := r.closing
			r.mu.Unlock()

			_ = r.Close()

			if closing {
				return errRuntimeClosed
			}
			return err
		}

		r.mu.Lock()
		if r.closing {
			r.mu.Unlock()
			_ = r.Close()
			return errRuntimeClosed
		}

		r.wg.Go(func() {
			r.supervise(w)
		})
		r.mu.Unlock()
	}

	return nil
}

// Endpoints returns one loopback endpoint per worker.
func (r *Runtime) Endpoints() []string {
	r.mu.Lock()
	defer r.mu.Unlock()

	out := make([]string, 0, len(r.workers))
	for _, w := range r.workers {
		out = append(out, endpoint(w.port))
	}

	return out
}

// Transport returns the loopback TCP transport (design.md §3.3).
func (r *Runtime) Transport() transport.Transport { return r.tr }

// RecycleAboveRSS samples RSS while the endpoint is drained. On a breach it
// returns the action that stops the current process and waits for the supervisor
// to publish its replacement. The sampling deadline only applies to RSS.
//
//nolint:nilnil // A nil action reports that the endpoint requires no restart.
func (r *Runtime) RecycleAboveRSS(ctx context.Context, addr string, limit int64) (func(context.Context) error, error) {
	r.mu.Lock()

	var w *worker

	for _, candidate := range r.workers {
		if endpoint(candidate.port) == addr {
			w = candidate
			break
		}
	}

	if w == nil || w.proc == nil || r.closing {
		r.mu.Unlock()
		return nil, nil
	}

	current := w.proc
	r.mu.Unlock()

	rss, err := current.tree.ResidentBytes(ctx)
	if err != nil || rss <= limit {
		return nil, err
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	if r.closing || w.proc != current || w.recycling != nil {
		return nil, nil
	}

	select {
	case <-current.done:
		return nil, nil
	default:
	}

	if err := ctx.Err(); err != nil {
		return nil, err
	}

	ready := make(chan error, 1)
	w.recycling = ready

	return func(restartCtx context.Context) error {
		if err := restartCtx.Err(); err != nil {
			return err
		}

		if err := current.stop(r.cfg.ShutdownTimeout); err != nil {
			r.mu.Lock()
			if w.recycling == ready {
				w.recycling = nil
			}
			r.mu.Unlock()
			return err
		}

		select {
		case <-restartCtx.Done():
			return restartCtx.Err()
		case <-r.stopCh:
			return context.Canceled
		case err := <-ready:
			return err
		}
	}, nil
}

// Close terminates only the processes this runtime started and removes the
// session directory (design.md §6.7). It first stops supervision so no worker
// is restarted during shutdown, then waits for the goroutines to exit. It is
// idempotent.
func (r *Runtime) Close() error {
	r.closeOnce.Do(func() {
		r.mu.Lock()
		r.closing = true
		r.mu.Unlock()

		if r.stopCh != nil {
			close(r.stopCh)
		}

		r.wg.Wait()

		r.mu.Lock()
		workers := r.workers
		r.workers = nil
		sessionDir := r.sessionDir
		r.sessionDir = ""
		r.mu.Unlock()

		var errs []error

		for _, w := range workers {
			if w.proc != nil {
				if err := w.proc.stop(r.cfg.ShutdownTimeout); err != nil {
					errs = append(errs, err)
				}
			}
		}

		if sessionDir != "" {
			if err := os.RemoveAll(sessionDir); err != nil {
				errs = append(errs, fmt.Errorf("standalone: remove session dir: %w", err))
			}
		}

		r.closeErr = errors.Join(errs...)
	})

	return r.closeErr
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

func makeWorkerDirs(sessionDir, id string) (workerDirs, error) {
	base := filepath.Join(sessionDir, id)

	d := workerDirs{
		profile: filepath.Join(base, "profile"),
		tmp:     filepath.Join(base, "tmp"),
		logs:    filepath.Join(base, "logs"),
	}
	for _, p := range []string{d.profile, d.tmp, d.logs} {
		if err := os.MkdirAll(p, 0o700); err != nil {
			return workerDirs{}, fmt.Errorf("standalone: create %s: %w", p, err)
		}
	}
	return d, nil
}

// allocPort reserves a free loopback port by briefly listening on 127.0.0.1:0
// and reading the kernel-assigned port. The listener must be closed before
// soffice can bind, leaving a TOCTOU window between that close and soffice's
// bind in which a local process able to bind loopback can seize the port and
// answer in LibreOffice's place.
//
// This is an accepted residual risk on shared hosts. LibreOffice opens its own
// acceptor, so the live listener cannot be handed over (no fd passing, and
// SO_REUSEPORT load-balances rather than transfers ownership), and TCP loopback
// exposes no peer credentials that would prove which PID is listening.
// Detection comes later from the engine's UNO handshake: waitReady only proves
// something is listening, whereas URP negotiation and resolution of the
// StarOffice.ComponentContext fail against a squatter that does not speak URP.
// A local attacker that implements URP can still impersonate LibreOffice
// (design.md §6.6).
func allocPort() (int, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, fmt.Errorf("standalone: allocate port: %w", err)
	}
	defer func() { _ = l.Close() }()

	addr, ok := l.Addr().(*net.TCPAddr)
	if !ok {
		return 0, fmt.Errorf("standalone: allocate port: unexpected address type %T", l.Addr())
	}

	return addr.Port, nil
}

func endpoint(port int) string {
	return fmt.Sprintf("127.0.0.1:%d", port)
}
