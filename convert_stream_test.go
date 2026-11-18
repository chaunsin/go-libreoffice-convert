// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package loconvert

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/chaunsin/go-libreoffice-convert/internal/engine"
	"github.com/chaunsin/go-libreoffice-convert/internal/uno"
	"github.com/chaunsin/go-libreoffice-convert/internal/worker"
)

// fakeSession satisfies worker.Session without LibreOffice so the stream
// dispatch path can be exercised end to end. Conversions fail after request
// validation (the session is not uno-backed), which is enough to observe
// ordering, error provenance and cancellation.
type fakeSession struct{}

func (fakeSession) Probe(context.Context) error { return nil }

func (fakeSession) Capabilities() *uno.Capabilities { return &uno.Capabilities{} }

func (fakeSession) RefreshCapabilities(context.Context) (*uno.Capabilities, error) {
	return &uno.Capabilities{}, nil
}

func (fakeSession) Close() error { return nil }

// TestConvertStreamValidationErrorsVisible checks that a request rejected by
// root validation keeps its original error (not the engine's substitute) and
// still occupies its input-order slot.
func TestConvertStreamValidationErrorsVisible(t *testing.T) {
	c := newFakeEngineConverter(t)

	dir := t.TempDir()
	src := filepath.Join(dir, "in.docx")

	if err := os.WriteFile(src, []byte("not really a docx"), 0o600); err != nil {
		t.Fatalf("write fixture: %v", err)
	}

	dst := filepath.Join(dir, "out.pdf")
	reqs := []*Request{
		{InputPath: src, OutputPath: dst},                      // no format/filter: root validation
		{InputPath: src, OutputPath: dst, OutputFormat: "pdf"}, // valid root, fails in engine
		{InputPath: src, OutputPath: dst, OutputFormat: "pdf", Options: map[string]any{"bogus": true}},
	}

	in := make(chan *Request)
	out := c.ConvertStream(context.Background(), in)

	go func() {
		defer close(in)

		for _, req := range reqs {
			in <- req
		}
	}()

	var results []*Result
	for res := range out {
		results = append(results, res)
	}

	if len(results) != len(reqs) {
		t.Fatalf("got %d results, want %d", len(results), len(reqs))
	}

	for i, res := range results {
		if res.InputPath != src {
			t.Errorf("result %d InputPath = %q, want %q", i, res.InputPath, src)
		}

		if res.Err == nil {
			t.Errorf("result %d Err = nil, want a failure", i)
		}

		if res.Status != TaskFailed {
			t.Errorf("result %d Status = %s, want failed (pre-dispatch failure)", i, res.Status)
		}
	}

	if !strings.Contains(results[0].Err.Error(), "OutputFormat or Options") {
		t.Errorf("result 0 lost the original validation error: %v", results[0].Err)
	}

	if strings.Contains(results[1].Err.Error(), "OutputFormat or Options") {
		t.Errorf("result 1 carries a validation error, want the engine failure: %v", results[1].Err)
	}

	if !strings.Contains(results[2].Err.Error(), "unknown option") {
		t.Errorf("result 2 lost the original validation error: %v", results[2].Err)
	}
}

// TestConvertStreamCancelReleasesPump checks that canceling ctx releases the
// input pump even when the caller never closes the input channel (C-L4 leak).
func TestConvertStreamCancelReleasesPump(t *testing.T) {
	c := newFakeEngineConverter(t)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	in := make(chan *Request)
	out := c.ConvertStream(ctx, in)

	in <- &Request{InputPath: "in.docx", OutputPath: "out.pdf"} // invalid: no format

	if res := <-out; res.Err == nil {
		t.Fatal("invalid request yielded success")
	}

	cancel()

	for range out {
	}

	waitGoroutinesGone(t, "go-libreoffice-convert.(*Converter).ConvertStream.func1")
}

// TestConvertIterBreakCancels checks that breaking out of the iter.Seq2 loop
// cancels production and releases both the iter pump and the stream pump.
func TestConvertIterBreakCancels(t *testing.T) {
	c := newFakeEngineConverter(t)

	seq := c.ConvertIter(context.Background(), func(yield func(*Request) bool) {
		for range 5 {
			if !yield(&Request{InputPath: "in.docx", OutputPath: "out.pdf", OutputFormat: "pdf"}) {
				return
			}
		}
	})

	seen := 0

	for res, err := range seq {
		if !errors.Is(err, res.Err) {
			t.Fatalf("iter yielded error %v, want Result.Err %v", err, res.Err)
		}

		seen++

		break
	}

	if seen != 1 {
		t.Fatalf("consumed %d results, want 1", seen)
	}

	waitGoroutinesGone(t,
		"go-libreoffice-convert.(*Converter).ConvertStream.func1",
		"go-libreoffice-convert.(*Converter).ConvertIter.func1",
	)
}

// TestRuntimeMetricsRefresh exercises the FR-14 / AC-030 delegations against
// the fake engine and the SDK_CLOSED contract after Close.
func TestRuntimeMetricsRefresh(t *testing.T) {
	c := newFakeEngineConverter(t)
	ctx := context.Background()

	info, err := c.Runtime(ctx)
	if err != nil {
		t.Fatalf("Runtime: %v", err)
	}

	// M2: no stable remote source, so Platform (like BuildID) stays empty.
	if info.Platform != "" || info.BuildID != "" {
		t.Fatalf("RuntimeInfo = %+v, want empty Platform/BuildID", info)
	}

	if m := c.Metrics(); m.TasksStarted != 0 || m.TempFilesLive != 0 {
		t.Fatalf("Metrics = %+v, want zero counters", m)
	}

	if err := c.RefreshCapabilities(ctx); err != nil {
		t.Fatalf("RefreshCapabilities: %v", err)
	}

	c.closed.Store(true)

	if _, err := c.Runtime(ctx); !isCode(err, ErrClosed) {
		t.Fatalf("Runtime after Close = %v, want SDK_CLOSED", err)
	}

	if err := c.RefreshCapabilities(ctx); !isCode(err, ErrClosed) {
		t.Fatalf("RefreshCapabilities after Close = %v, want SDK_CLOSED", err)
	}
}

func newFakeEngineConverter(t *testing.T) *Converter {
	t.Helper()

	eng, err := engine.New(
		engine.WithEndpoint("127.0.0.1:2002"),
		engine.WithLogger(slog.New(slog.DiscardHandler)),
		engine.WithPoolDial(func(context.Context, string, *slog.Logger) (worker.Session, error) {
			return fakeSession{}, nil
		}),
	)
	if err != nil {
		t.Fatalf("engine.New: %v", err)
	}

	t.Cleanup(func() { _ = eng.Close() })

	return &Converter{engine: eng}
}

// waitGoroutinesGone polls the full goroutine dump until none of the named
// functions appears, failing the test if they linger past the deadline.
func waitGoroutinesGone(t *testing.T, names ...string) {
	t.Helper()

	deadline := time.Now().Add(5 * time.Second)

	for {
		buf := make([]byte, 1<<20)
		n := runtime.Stack(buf, true)
		dump := string(buf[:n])

		lingering := false

		for _, name := range names {
			if strings.Contains(dump, name) {
				lingering = true
				break
			}
		}

		if !lingering {
			return
		}

		if time.Now().After(deadline) {
			t.Fatalf("goroutines still running after cancel: %v", names)
		}

		time.Sleep(10 * time.Millisecond)
	}
}
