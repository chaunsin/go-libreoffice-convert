// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package loconvert

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"testing"

	"github.com/chaunsin/go-libreoffice-convert/internal/engine"
	"github.com/chaunsin/go-libreoffice-convert/internal/uno"
	"github.com/chaunsin/go-libreoffice-convert/internal/worker"
	"github.com/chaunsin/go-libreoffice-convert/transport"
)

// stubRuntime satisfies runtime.Runtime without starting any process. The
// engine is built directly in these tests, so Transport is never dialed.
type stubRuntime struct {
	closed bool
}

func (s *stubRuntime) Start(context.Context) error { return nil }

func (s *stubRuntime) Endpoints() []string { return []string{"127.0.0.1:2002"} }

func (s *stubRuntime) Transport() transport.Transport { return nil }

func (s *stubRuntime) Close() error {
	s.closed = true
	return nil
}

// stubSession is a worker.Session carrying a capability snapshot. Conversion
// requests never reach a real UNO peer in these accessor tests. When
// refreshCaps is set, RefreshCapabilities swaps it in so the engine observes a
// different runtime build without a live LibreOffice instance (A7). The mutex
// keeps that swap race-free against concurrent capability reads.
type stubSession struct {
	mu          sync.RWMutex
	caps        *uno.Capabilities
	refreshCaps *uno.Capabilities
}

func (s *stubSession) Probe(context.Context) error { return nil }

func (s *stubSession) Capabilities() *uno.Capabilities {
	s.mu.RLock()
	defer s.mu.RUnlock()

	return s.caps
}

func (s *stubSession) RefreshCapabilities(context.Context) (*uno.Capabilities, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.refreshCaps != nil {
		s.caps = s.refreshCaps
	}
	return s.caps, nil
}

func (s *stubSession) Close() error { return nil }

type discardWriter struct{}

func (discardWriter) Write(p []byte) (int, error) { return len(p), nil }

func TestConverterAccessorsAndClose(t *testing.T) {
	c, rt := newAccessorConverter(t)
	ctx := context.Background()

	if got := c.Version(); got.Major != 26 || got.Minor != 8 || got.BuildID != "build-1" {
		t.Fatalf("Version = %+v", got)
	}

	if err := c.HealthCheck(ctx); err != nil {
		t.Fatalf("HealthCheck: %v", err)
	}

	caps, err := c.Capabilities(ctx)
	if err != nil || caps == nil || caps.ProductName != "LibreOffice" {
		t.Fatalf("Capabilities = %+v, %v", caps, err)
	}

	info, err := c.Runtime(ctx)
	if err != nil || info == nil || info.Platform != "test" {
		t.Fatalf("Runtime = %+v, %v", info, err)
	}

	if err := c.RefreshCapabilities(ctx); err != nil {
		t.Fatalf("RefreshCapabilities: %v", err)
	}

	// Metrics is a zero-valued snapshot before any task; it remains readable
	// here and after Close.
	if got := c.Metrics(); got.TasksStarted != 0 {
		t.Fatalf("Metrics.TasksStarted = %d, want 0", got.TasksStarted)
	}

	if err := c.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	if err := c.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}

	if !rt.closed {
		t.Fatal("runtime was not closed")
	}

	if _, err := c.Capabilities(ctx); !isCode(err, ErrClosed) {
		t.Fatalf("Capabilities after Close = %v", err)
	}

	if _, err := c.Runtime(ctx); !isCode(err, ErrClosed) {
		t.Fatalf("Runtime after Close = %v", err)
	}

	if err := c.RefreshCapabilities(ctx); !isCode(err, ErrClosed) {
		t.Fatalf("RefreshCapabilities after Close = %v", err)
	}
}

// TestRefreshCapabilitiesUpdatesVersion checks that an explicit refresh swaps
// both Version() and Result.LibreOfficeVersion to the newly connected runtime
// instead of leaving a stale snapshot behind (A7).
func TestRefreshCapabilitiesUpdatesVersion(t *testing.T) {
	ctx := context.Background()

	initial := uno.NewCapabilities(
		uno.RuntimeInfo{ProductName: "LibreOffice", Version: "26.8.3.1", BuildID: "build-1", Platform: "test"},
		nil,
	)
	refreshed := uno.NewCapabilities(
		uno.RuntimeInfo{ProductName: "LibreOffice", Version: "27.2.1.1", BuildID: "build-2", Platform: "test"},
		nil,
	)
	session := &stubSession{caps: initial, refreshCaps: refreshed}

	eng, err := engine.NewWithContext(ctx,
		engine.WithEndpoint("127.0.0.1:2002"),
		engine.WithPoolDial(func(context.Context, string, *slog.Logger) (worker.Session, error) {
			return session, nil
		}),
		engine.WithLogger(slog.New(slog.NewTextHandler(&discardWriter{}, nil))),
	)
	if err != nil {
		t.Fatalf("engine.NewWithContext: %v", err)
	}

	c := &Converter{engine: eng, rt: &stubRuntime{}, version: parseVersion("26.8.3.1", "build-1")}
	defer func() { _ = c.Close() }()

	if got := c.Version(); got.Major != 26 || got.BuildID != "build-1" {
		t.Fatalf("initial Version = %+v", got)
	}
	// The stale snapshot must also reach results before the refresh.
	if got := c.mapResult(nil, engine.Result{}).LibreOfficeVersion.Major; got != 26 {
		t.Fatalf("initial result version major = %d, want 26", got)
	}

	if err := c.RefreshCapabilities(ctx); err != nil {
		t.Fatalf("RefreshCapabilities: %v", err)
	}

	want := parseVersion("27.2.1.1", "build-2")
	if got := c.Version(); got != want {
		t.Errorf("Version after refresh = %+v, want %+v", got, want)
	}

	if got := c.mapResult(nil, engine.Result{}).LibreOfficeVersion; got != want {
		t.Errorf("result version after refresh = %+v, want %+v", got, want)
	}
}

func TestConvertRejectsInvalidRequest(t *testing.T) {
	c, _ := newAccessorConverter(t)
	defer func() { _ = c.Close() }()

	if _, err := c.Convert(context.Background(), nil); err == nil {
		t.Fatal("Convert accepted a nil request")
	}

	res, err := c.Convert(context.Background(), &Request{
		InputPath:    "input.docx",
		OutputFormat: "pdf",
	})
	if err == nil {
		t.Fatal("Convert accepted a request without an output path")
	}

	if res != nil && res.Status != TaskFailed {
		t.Fatalf("Convert = %+v, %v", res, err)
	}
}

func TestConvertBatchAllInvalid(t *testing.T) {
	c, _ := newAccessorConverter(t)
	defer func() { _ = c.Close() }()

	results, err := c.ConvertBatch(context.Background(), []*Request{
		nil,
		{InputPath: "in.docx"},
	})
	if err != nil {
		t.Fatalf("ConvertBatch: %v", err)
	}

	if len(results) != 2 || results[0].Err == nil || results[1].Err == nil {
		t.Fatalf("results = %+v", results)
	}
}

func TestConvertStreamOnClosedConverter(t *testing.T) {
	c, _ := newAccessorConverter(t)
	if err := c.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	var count int
	for res := range c.ConvertStream(context.Background(), nil) {
		count++

		if res.Err == nil || res.Status != TaskFailed {
			t.Fatalf("result = %+v", res)
		}
	}

	if count != 1 {
		t.Fatalf("results = %d, want 1", count)
	}
}

func TestConvertIterAllInvalid(t *testing.T) {
	c, _ := newAccessorConverter(t)
	defer func() { _ = c.Close() }()

	in := func(yield func(*Request) bool) {
		yield(&Request{InputPath: "in.docx"})
	}

	var count int
	for res, err := range c.ConvertIter(context.Background(), in) {
		count++

		if err == nil || res.Status != TaskFailed {
			t.Fatalf("result = %+v, err = %v", res, err)
		}
	}

	if count != 1 {
		t.Fatalf("results = %d, want 1", count)
	}
}

// TestConverterCloseErrors checks that Close joins the engine and runtime
// errors, returns the first error to every subsequent caller, and shares that
// first error across concurrent callers (the close is idempotent).
func TestConverterCloseErrors(t *testing.T) {
	want := errors.New("runtime close failed")

	newConverter := func(t *testing.T) *Converter {
		t.Helper()

		eng, err := engine.NewWithContext(context.Background(),
			engine.WithEndpoint("127.0.0.1:2002"),
			engine.WithPoolDial(func(context.Context, string, *slog.Logger) (worker.Session, error) {
				return &stubSession{}, nil
			}),
		)
		if err != nil {
			t.Fatalf("engine.NewWithContext: %v", err)
		}
		return &Converter{engine: eng, rt: &closeErrorRuntime{err: want}}
	}

	t.Run("joins engine and runtime errors", func(t *testing.T) {
		c := newConverter(t)
		if got := c.Close(); !errors.Is(got, want) {
			t.Fatalf("Close = %v, want %v", got, want)
		}
	})

	t.Run("repeats first error", func(t *testing.T) {
		c := newConverter(t)

		first := c.Close()
		second := c.Close()

		if !errors.Is(first, want) {
			t.Errorf("first Close = %v, want wrapped %v", first, want)
		}

		if !errors.Is(second, want) {
			t.Errorf("second Close = %v, want wrapped %v", second, want)
		}
	})

	t.Run("concurrent callers share first error", func(t *testing.T) {
		c := newConverter(t)

		const n = 8

		errs := make([]error, n)

		var wg sync.WaitGroup
		for i := range errs {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()

				errs[i] = c.Close()
			}(i)
		}

		wg.Wait()

		for i, got := range errs {
			if !errors.Is(got, want) {
				t.Errorf("Close call %d = %v, want wrapped %v", i, got, want)
			}
		}
	})
}

type closeErrorRuntime struct {
	stubRuntime

	err error
}

func (s *closeErrorRuntime) Close() error {
	s.closed = true
	return s.err
}

func newAccessorConverter(t *testing.T) (*Converter, *stubRuntime) {
	t.Helper()

	caps := uno.NewCapabilities(
		uno.RuntimeInfo{ProductName: "LibreOffice", Version: "26.8.3.1", BuildID: "build-1", Platform: "test"},
		[]uno.Filter{{Name: "writer_pdf_Export", Extensions: []string{"pdf"}}},
	)

	eng, err := engine.NewWithContext(context.Background(),
		engine.WithEndpoint("127.0.0.1:2002"),
		engine.WithPoolDial(func(context.Context, string, *slog.Logger) (worker.Session, error) {
			return &stubSession{caps: caps}, nil
		}),
		engine.WithLogger(slog.New(slog.NewTextHandler(&discardWriter{}, nil))),
	)
	if err != nil {
		t.Fatalf("engine.NewWithContext: %v", err)
	}

	rt := &stubRuntime{}

	return &Converter{
		engine:  eng,
		rt:      rt,
		version: parseVersion("26.8.3.1", "build-1"),
	}, rt
}
