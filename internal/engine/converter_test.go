// Copyright (c) 2026-2027 chaunsin
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/chaunsin/go-libreoffice-convert/internal/interaction"
	"github.com/chaunsin/go-libreoffice-convert/internal/uno"
	"github.com/chaunsin/go-libreoffice-convert/internal/worker"
)

func TestConverterProcessReadyPassthrough(t *testing.T) {
	readyAddrs := make(chan string, 4)

	c, err := New(
		WithEndpoint("127.0.0.1:2002"),
		WithPoolDial(func(context.Context, string, *slog.Logger) (worker.Session, error) {
			return &scriptedSession{caps: scriptedCaps()}, nil
		}),
		WithRecycling(1, 0),
		WithProcessReady(func(_ context.Context, addr string) error {
			readyAddrs <- addr
			return nil
		}),
		WithLogger(slog.New(slog.DiscardHandler)),
	)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	defer func() { _ = c.Close() }()

	if got := len(readyAddrs); got != 0 {
		t.Fatalf("ProcessReady called %d times during startup, want 0", got)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	w, err := c.p.Acquire(ctx)
	if err != nil {
		t.Fatalf("Acquire: %v", err)
	}

	// Releasing a worker that reached MaxTasksPerWorker triggers a non-RSS
	// reconnect (restart == nil), which must pass through o.ProcessReady.
	c.p.Release(w)

	select {
	case addr := <-readyAddrs:
		if addr != "127.0.0.1:2002" {
			t.Fatalf("ProcessReady addr = %q, want 127.0.0.1:2002", addr)
		}
	case <-ctx.Done():
		t.Fatalf("ProcessReady hook not called on non-RSS reconnect: %v", ctx.Err())
	}

	// A second Acquire blocks until the reconnecting worker returns to idle.
	w2, err := c.p.Acquire(ctx)
	if err != nil {
		t.Fatalf("Acquire after reconnect: %v", err)
	}

	if w2 != w {
		t.Fatal("Acquire after reconnect returned a different worker, want the reconnected one")
	}

	if got := len(readyAddrs); got != 0 {
		t.Fatalf("ProcessReady received %d extra calls for one reconnect, want 0", got)
	}

	c.p.Release(w2)
}

func TestCheckOpenAndClosed(t *testing.T) {
	c := &Converter{}
	if c.Closed() {
		t.Fatal("initially closed")
	}

	if err := c.checkOpen(); err != nil {
		t.Fatalf("checkOpen on open converter: %v", err)
	}

	c.closed.Store(true)

	if !c.Closed() {
		t.Fatal("Closed() = false after closed.Store(true)")
	}

	if err := c.checkOpen(); !errors.Is(err, ErrClosed) {
		t.Fatalf("checkOpen on closed converter err = %v, want ErrClosed", err)
	}
}

func TestConverterClosedFailFast(t *testing.T) {
	c := &Converter{}
	c.closed.Store(true)

	ctx := context.Background()

	// Capabilities fails fast
	if _, err := c.Capabilities(ctx); !errors.Is(err, ErrClosed) {
		t.Fatalf("Capabilities on closed converter err = %v, want ErrClosed", err)
	}

	// Runtime fails fast
	if _, err := c.Runtime(ctx); !errors.Is(err, ErrClosed) {
		t.Fatalf("Runtime on closed converter err = %v, want ErrClosed", err)
	}

	// RefreshCapabilities fails fast
	if err := c.RefreshCapabilities(ctx); !errors.Is(err, ErrClosed) {
		t.Fatalf("RefreshCapabilities on closed converter err = %v, want ErrClosed", err)
	}

	// runTask fails fast
	req := Request{Source: "in.docx", Destination: "out.pdf", Format: "pdf"}

	res := c.runTask(ctx, req)
	if !errors.Is(res.Err, ErrClosed) {
		t.Fatalf("runTask on closed converter err = %v, want ErrClosed", res.Err)
	}
}

func TestTaskContext(t *testing.T) {
	t.Run("no deadlines", func(t *testing.T) {
		ctx, cancel, err := taskContext(context.Background(), Request{}, 0)
		if err != nil {
			t.Fatalf("taskContext: %v", err)
		}
		defer cancel()

		if _, ok := ctx.Deadline(); ok {
			t.Fatal("unexpected deadline set")
		}
	})

	t.Run("worker timeout sets deadline", func(t *testing.T) {
		ctx, cancel, err := taskContext(context.Background(), Request{}, 5*time.Second)
		if err != nil {
			t.Fatalf("taskContext: %v", err)
		}
		defer cancel()

		d, ok := ctx.Deadline()
		if !ok {
			t.Fatal("expected deadline")
		}

		if time.Until(d) > 5*time.Second || time.Until(d) < 4*time.Second {
			t.Fatalf("deadline unexpected: %v", time.Until(d))
		}
	})

	t.Run("request timeout stricter than worker timeout", func(t *testing.T) {
		req := Request{Timeout: 2 * time.Second}

		ctx, cancel, err := taskContext(context.Background(), req, 10*time.Second)
		if err != nil {
			t.Fatalf("taskContext: %v", err)
		}
		defer cancel()

		d, ok := ctx.Deadline()
		if !ok {
			t.Fatal("expected deadline")
		}

		if time.Until(d) > 2*time.Second || time.Until(d) < 1*time.Second {
			t.Fatalf("request timeout was not stricter: %v", time.Until(d))
		}
	})

	t.Run("caller deadline stricter than request and worker", func(t *testing.T) {
		parentCtx, parentCancel := context.WithTimeout(context.Background(), 1*time.Second)
		defer parentCancel()

		req := Request{Timeout: 10 * time.Second}

		ctx, cancel, err := taskContext(parentCtx, req, 10*time.Second)
		if err != nil {
			t.Fatalf("taskContext: %v", err)
		}
		defer cancel()

		d, ok := ctx.Deadline()
		if !ok {
			t.Fatal("expected deadline")
		}

		if time.Until(d) > 1*time.Second {
			t.Fatalf("parent deadline was not preserved: %v", time.Until(d))
		}
	})

	t.Run("already expired deadline returns DeadlineExceeded", func(t *testing.T) {
		parentCtx, parentCancel := context.WithDeadline(context.Background(), time.Now().Add(-1*time.Second))
		defer parentCancel()

		_, _, err := taskContext(parentCtx, Request{}, 0)
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("expired deadline err = %v, want context.DeadlineExceeded", err)
		}
	})
}

func TestFailedResult(t *testing.T) {
	req := Request{
		Source:      "src.docx",
		Destination: "dst.pdf",
		Format:      "PDF",
	}
	err := &Error{Code: CodeInvalidRequest}
	res := failedResult(req, err)

	if res.Source != "src.docx" || res.Destination != "dst.pdf" || res.Format != "pdf" {
		t.Fatalf("unexpected fields in failedResult: %#v", res)
	}

	if !errors.Is(res.Err, err) {
		t.Fatalf("res.Err = %v, want %v", res.Err, err)
	}

	if res.Status != StatusFailed {
		t.Fatalf("res.Status = %s, want failed", res.Status)
	}

	canceled := failedResult(req, classify(OpAcquire, req.Source, context.Canceled))
	if canceled.Status != StatusCanceled {
		t.Fatalf("canceled res.Status = %s, want canceled", canceled.Status)
	}

	deadline := failedResult(req, classify(OpAcquire, req.Source, context.DeadlineExceeded))
	if deadline.Status != StatusFailed {
		t.Fatalf("deadline res.Status = %s, want failed", deadline.Status)
	}
}

func TestRunTaskContextCanceledInQueue(t *testing.T) {
	c := &Converter{
		sem:   make(chan struct{}, 1),
		queue: make(chan struct{}, 1),
		opts:  defaultOptions(),
	}

	// Fill the running slot, but leave queue slot open
	c.sem <- struct{}{}

	ctx, cancel := context.WithCancel(context.Background())
	cancel() // Cancel before waiting

	req := Request{Source: "doc.docx", Destination: "doc.pdf", Format: "pdf"}
	res := c.runTask(ctx, req)

	if !errors.Is(res.Err, context.Canceled) {
		t.Fatalf("res.Err = %v, want context.Canceled", res.Err)
	}

	if res.Status != StatusCanceled {
		t.Fatalf("res.Status = %s, want canceled", res.Status)
	}

	// The queue slot must have been released
	if len(c.queue) != 0 {
		t.Fatalf("queue slot was leaked: len=%d", len(c.queue))
	}
}

func TestRunTaskQueueSlotReleasedOnExecution(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := &Converter{
			opts:  defaultOptions(),
			sem:   make(chan struct{}, 1),
			queue: make(chan struct{}, 1),
			log:   testLogger(),
		}

		c.sem <- struct{}{} // occupy the running slot

		req := Request{Source: "in.docx", Destination: "out.pdf", Format: "pdf", AutoDetectFilter: true}

		done := make(chan Result, 1)
		go func() { done <- c.runTask(context.Background(), req) }()

		synctest.Wait() // task is durably blocked waiting in queue

		if len(c.queue) != 1 {
			t.Fatalf("task did not enter queue, len=%d", len(c.queue))
		}

		// Release the running slot so the waiting task acquires it
		<-c.sem

		synctest.Wait() // task acquires sem, releases queue slot, and completes

		if len(c.queue) != 0 {
			t.Fatalf("queue slot was not released upon acquisition: len=%d", len(c.queue))
		}

		<-done
	})
}

func TestConverterConvertClosed(t *testing.T) {
	c := &Converter{opts: defaultOptions()}
	c.closed.Store(true)

	req := Request{
		Source:      "in.docx",
		Destination: "out.pdf",
		Format:      "pdf",
	}

	res, err := c.Convert(context.Background(), req)
	if !errors.Is(err, ErrClosed) {
		t.Fatalf("Convert on closed converter err = %v, want ErrClosed", err)
	}

	if !errors.Is(res.Err, ErrClosed) {
		t.Fatalf("res.Err = %v, want ErrClosed", res.Err)
	}

	if res.Status != StatusFailed {
		t.Fatalf("res.Status = %s, want failed", res.Status)
	}
}

// TestNewWithContextCancelsStartup verifies A1: a caller-supplied context bounds
// and cancels startup. With a dial that blocks until ctx.Done, an already
// canceled context and a short deadline both abort NewWithContext promptly
// instead of hanging on the default DialTimeout.
func TestNewWithContextCancelsStartup(t *testing.T) {
	dial := func(ctx context.Context, _ string, _ *slog.Logger) (worker.Session, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}

	opts := []Option{
		WithEndpoints([]string{"127.0.0.1:2002"}),
		WithPoolDial(dial),
		WithLogger(slog.New(slog.DiscardHandler)),
	}

	t.Run("already canceled", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		start := time.Now()

		_, err := NewWithContext(ctx, opts...)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("NewWithContext err = %v, want context.Canceled", err)
		}

		if elapsed := time.Since(start); elapsed > time.Second {
			t.Fatalf("startup took %v despite a canceled context", elapsed)
		}
	})

	t.Run("deadline bounds startup", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
		defer cancel()

		start := time.Now()

		_, err := NewWithContext(ctx, opts...)
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("NewWithContext err = %v, want context.DeadlineExceeded", err)
		}

		if elapsed := time.Since(start); elapsed > time.Second {
			t.Fatalf("startup took %v despite a 40ms caller deadline", elapsed)
		}
	})
}

// TestQueueFull verifies the bounded waiting queue (design.md §10.4): with the
// only running slot occupied and the queue full, a further task fails fast with
// QUEUE_FULL instead of queueing without bound. The occupying slot is held by
// hand so no LibreOffice or pool is needed; the queued waiter is released by
// cancellation before it can reach the conversion path.
func TestQueueFull(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := &Converter{
			opts:  defaultOptions(),
			sem:   make(chan struct{}, 1),
			queue: make(chan struct{}, 1),
			log:   testLogger(),
		}
		c.sem <- struct{}{} // occupy the only running slot

		req := Request{Source: "in.docx", Destination: "out.pdf", Format: "pdf", AutoDetectFilter: true}

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		done := make(chan Result, 1)
		go func() { done <- c.runTask(ctx, req) }()

		synctest.Wait() // the first waiter is durably blocked in the bounded queue

		if len(c.queue) != 1 {
			t.Fatal("first waiter did not enter the bounded queue")
		}

		res := c.runTask(context.Background(), req)

		if cerr, ok := errors.AsType[*Error](res.Err); !ok || cerr.Code != CodeQueueFull {
			t.Fatalf("err = %v, want CodeQueueFull", res.Err)
		}

		if !errors.Is(res.Err, ErrQueueFull) {
			t.Fatalf("err = %v, want ErrQueueFull in chain", res.Err)
		}

		if res.Status != StatusFailed {
			t.Fatalf("res.Status = %s, want failed", res.Status)
		}

		cancel()
		<-done
	})
}

// scriptedSession is a worker.Session for pool-level tests that do not need a
// UNO conversion.
type scriptedSession struct {
	caps       *uno.Capabilities
	probeErr   error
	refreshErr error
	closeErr   error
	onClose    func()
}

func (s *scriptedSession) Probe(context.Context) error { return s.probeErr }

func (s *scriptedSession) Capabilities() *uno.Capabilities { return s.caps }

func (s *scriptedSession) RefreshCapabilities(context.Context) (*uno.Capabilities, error) {
	if s.refreshErr != nil {
		return nil, s.refreshErr
	}
	return s.caps, nil
}

func (s *scriptedSession) Close() error {
	if s.onClose != nil {
		s.onClose()
	}
	return s.closeErr
}

func TestNewAndCloseOwnedTempDir(t *testing.T) {
	c, err := New(
		WithEndpoint("127.0.0.1:2002"),
		WithPoolDial(func(context.Context, string, *slog.Logger) (worker.Session, error) {
			return &scriptedSession{caps: scriptedCaps()}, nil
		}),
		WithLogger(testLogger()),
	)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	staging := c.temp.dir
	if !c.ownsTemp {
		t.Fatal("New without TempDir did not own its staging directory")
	}

	if c.Closed() {
		t.Fatal("New returned a closed converter")
	}

	if err := c.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	if !c.Closed() {
		t.Fatal("Close did not mark the converter closed")
	}

	if _, err := os.Stat(staging); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("owned staging dir survived Close: %v", err)
	}

	if err := c.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
}

func TestCloseJoinsSessionError(t *testing.T) {
	sess := &scriptedSession{caps: scriptedCaps(), closeErr: errors.New("scripted close failure")}

	c, err := New(
		WithEndpoint("127.0.0.1:2002"),
		WithPoolDial(func(context.Context, string, *slog.Logger) (worker.Session, error) {
			return sess, nil
		}),
		WithLogger(testLogger()),
	)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	if err := c.Close(); err == nil {
		t.Fatal("Close swallowed the session error")
	}
}

// TestCloseMarksClosedBeforePoolClose verifies B16: once Close starts, new
// tasks must be rejected even while session cleanup is still running.
func TestCloseMarksClosedBeforePoolClose(t *testing.T) {
	var (
		c          *Converter
		closedAt   atomic.Bool
		closeCalls atomic.Int32
	)

	sess := &scriptedSession{
		caps: scriptedCaps(),
		onClose: func() {
			closeCalls.Add(1)
			closedAt.Store(c.Closed())
		},
	}

	var err error

	c, err = New(
		WithEndpoint("127.0.0.1:2002"),
		WithPoolDial(func(context.Context, string, *slog.Logger) (worker.Session, error) {
			return sess, nil
		}),
		WithLogger(testLogger()),
	)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	if err := c.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	if !closedAt.Load() {
		t.Fatal("Closed() was false while the pool was closing")
	}

	if got := closeCalls.Load(); got != 1 {
		t.Fatalf("session Close calls = %d, want 1", got)
	}
}

// TestCloseCachesError verifies repeated Close calls report the same shutdown
// result instead of re-running the pool close (B16).
func TestCloseCachesError(t *testing.T) {
	wantErr := errors.New("scripted close failure")

	var closeCalls atomic.Int32

	sess := &scriptedSession{
		caps:     scriptedCaps(),
		closeErr: wantErr,
		onClose:  func() { closeCalls.Add(1) },
	}

	c, err := New(
		WithEndpoint("127.0.0.1:2002"),
		WithPoolDial(func(context.Context, string, *slog.Logger) (worker.Session, error) {
			return sess, nil
		}),
		WithLogger(testLogger()),
	)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	first := c.Close()
	second := c.Close()

	if first == nil || !errors.Is(first, wantErr) {
		t.Fatalf("first Close = %v, want %v", first, wantErr)
	}

	if !errors.Is(second, first) {
		t.Fatalf("second Close = %v, want the cached %v", second, first)
	}

	if got := closeCalls.Load(); got != 1 {
		t.Fatalf("session Close calls = %d, want 1", got)
	}
}

func TestCapabilitiesWithoutSnapshot(t *testing.T) {
	c := newPoolConverter(t, &scriptedSession{})

	if _, err := c.Capabilities(context.Background()); !errors.Is(err, ErrWorkerUnavailable) {
		t.Fatalf("Capabilities err = %v, want ErrWorkerUnavailable", err)
	}
}

func TestRefreshCapabilities(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		c := newPoolConverter(t, &scriptedSession{caps: scriptedCaps()})

		if err := c.RefreshCapabilities(context.Background()); err != nil {
			t.Fatalf("RefreshCapabilities: %v", err)
		}
	})

	t.Run("failure", func(t *testing.T) {
		c := newPoolConverter(t, &scriptedSession{caps: scriptedCaps(), refreshErr: errors.New("scripted refresh failure")})

		if err := c.RefreshCapabilities(context.Background()); err == nil {
			t.Fatal("RefreshCapabilities swallowed the refresh error")
		}
	})
}

func TestCapabilitiesView(t *testing.T) {
	if got := capabilitiesView("127.0.0.1:2002", time.Now(), nil); got != nil {
		t.Fatalf("capabilitiesView(nil) = %v, want nil", got)
	}

	if got := capabilitiesView("worker", time.Time{}, nil); got != nil {
		t.Fatalf("capabilitiesView(nil) = %+v", got)
	}

	caps := uno.NewCapabilities(uno.RuntimeInfo{
		ProductName: "LibreOffice",
		Version:     "26.8",
		BuildID:     "build",
		Platform:    "linux",
	}, []uno.Filter{
		{
			Name:            "writer_pdf_Export",
			UIName:          "PDF",
			DocumentService: "com.sun.star.text.TextDocument",
			Type:            "writer_pdf_Export",
			Flags:           uno.FilterImport | uno.FilterExport | uno.FilterDefault,
			Extensions:      []string{"pdf"},
		},
	})

	now := time.Now()

	view := capabilitiesView("127.0.0.1:2002", now, caps)
	if view == nil || view.ProductName != "LibreOffice" || view.Endpoint != "127.0.0.1:2002" || !view.ConnectedAt.Equal(now) {
		t.Fatalf("view = %+v", view)
	}

	if len(view.Filters) != 1 {
		t.Fatalf("filters = %+v", view.Filters)
	}

	f := view.Filters[0]
	if !f.Import || !f.Export || !f.Default || f.Extensions[0] != "pdf" {
		t.Fatalf("filter = %+v", f)
	}
}

func TestWithInteractionHandlerOption(t *testing.T) {
	policy := interaction.PolicyFunc(func(context.Context, interaction.Event) interaction.Response {
		return interaction.Response{Choice: interaction.ChoiceAbort}
	})

	o := defaultOptions()
	WithInteractionHandler(policy)(&o)

	if o.InteractionHandler == nil {
		t.Fatal("WithInteractionHandler did not set the policy")
	}
}

func TestCapabilitiesCanceledContext(t *testing.T) {
	c := newPoolConverter(t, &scriptedSession{caps: scriptedCaps()})

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := c.Capabilities(ctx)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Capabilities(canceled) err = %v, want context.Canceled", err)
	}

	cerr, ok := errors.AsType[*Error](err)
	if !ok || cerr.Code != CodeTimeout {
		t.Fatalf("Capabilities(canceled) classified as %+v, want CodeTimeout", cerr)
	}
}

func scriptedCaps() *uno.Capabilities {
	return uno.NewCapabilities(uno.RuntimeInfo{
		ProductName: "LibreOffice",
		Version:     "26.8.0.0",
	}, []uno.Filter{
		{
			Name:            "writer_pdf_Export",
			DocumentService: "com.sun.star.text.TextDocument",
			Type:            "writer_pdf_Export",
			Flags:           uno.FilterExport | uno.FilterDefault,
			Extensions:      []string{"pdf"},
		},
	})
}

func newPoolConverter(t *testing.T, sess worker.Session) *Converter {
	t.Helper()

	p, err := worker.New(context.Background(), []string{"127.0.0.1:2002"},
		worker.WithDial(func(context.Context, string, *slog.Logger) (worker.Session, error) {
			return sess, nil
		}),
		worker.WithLogger(testLogger()),
	)
	if err != nil {
		t.Fatalf("worker.New: %v", err)
	}

	t.Cleanup(func() { _ = p.Close() })

	c := &Converter{
		opts:  defaultOptions(),
		p:     p,
		sem:   make(chan struct{}, 1),
		queue: make(chan struct{}, 1),
		log:   testLogger(),
	}
	c.exec = c.runAdmitted
	return c
}
