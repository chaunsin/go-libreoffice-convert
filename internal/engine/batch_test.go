// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

// scriptedExec sleeps per item and fails selected sources; it records the
// maximum concurrent executions.
type scriptedExec struct {
	mu       sync.Mutex
	failures map[string]error
	running  int
	maxRun   int
	delay    time.Duration
	started  chan string // optional: non-blocking signal of each dispatched source
}

func (s *scriptedExec) run(ctx context.Context, req Request) Result {
	s.mu.Lock()

	s.running++
	s.maxRun = max(s.running, s.maxRun)
	s.mu.Unlock()

	if s.started != nil {
		select {
		case s.started <- req.Source:
		default:
		}
	}

	select {
	case <-time.After(s.delay):
	case <-ctx.Done():
	}

	err := s.failures[req.Source]
	if err == nil {
		err = ctx.Err()
	}

	s.mu.Lock()
	s.running--
	s.mu.Unlock()

	res := Result{Source: req.Source, Destination: req.Destination, Format: req.Format}

	if err != nil {
		if ctx.Err() != nil {
			res.Err = classify(OpAcquire, req.Source, ctx.Err())
		} else {
			res.Err = err
		}
	}
	return res
}

func (s *scriptedExec) maxConcurrent() int {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.maxRun
}

func TestConvertBatchOrderAndPartialFailure(t *testing.T) {
	script := &scriptedExec{failures: map[string]error{
		"b": fmt.Errorf("%w: boom", ErrOutputInvalid),
	}}
	c := fakeConverter(3, script.run)

	results, err := c.ConvertBatch(context.Background(), reqs("a", "b", "c"))
	if err != nil {
		t.Fatalf("batch error = %v, want nil (partial failure)", err)
	}

	if len(results) != 3 {
		t.Fatalf("len = %d", len(results))
	}

	for i, source := range []string{"a", "b", "c"} {
		if results[i].Source != source {
			t.Fatalf("results[%d].Source = %q, want %q", i, results[i].Source, source)
		}
	}

	if results[0].Err != nil || results[2].Err != nil {
		t.Fatal("successful items carry errors")
	}

	if !errors.Is(results[1].Err, ErrOutputInvalid) {
		t.Fatalf("item b err = %v", results[1].Err)
	}
}

func TestConvertBatchConcurrencyCap(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		script := &scriptedExec{delay: 20 * time.Millisecond}
		c := fakeConverter(2, script.run)

		sources := make([]string, 9)
		for i := range sources {
			sources[i] = fmt.Sprintf("item-%d", i)
		}

		if _, err := c.ConvertBatch(context.Background(), reqs(sources...)); err != nil {
			t.Fatalf("batch: %v", err)
		}

		if got := script.maxConcurrent(); got > 2 {
			t.Fatalf("max concurrent = %d, want <= 2", got)
		}
	})
}

func TestConvertBatchCancelMarksUndelivered(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		started := make(chan string, 1)
		script := &scriptedExec{failures: map[string]error{}, delay: 80 * time.Millisecond, started: started}
		c := fakeConverter(1, script.run)

		ctx, cancel := context.WithCancel(context.Background())

		type batchOutcome struct {
			results []Result
			err     error
		}

		done := make(chan batchOutcome, 1)

		go func() {
			results, err := c.ConvertBatch(ctx, reqs("first", "second", "third", "fourth"))
			done <- batchOutcome{results: results, err: err}
		}()

		if src := <-started; src != "first" {
			t.Fatalf("first dispatched source = %q, want first", src)
		}

		cancel()
		synctest.Wait()                    // the pump has stopped dispatching; the in-flight task is timer-blocked
		time.Sleep(100 * time.Millisecond) // advance the fake clock past the in-flight task's delay

		out := <-done
		if out.err != nil {
			t.Fatalf("cancellation must not surface a wholesale error: %v", out.err)
		}

		results := out.results
		if results[0].Err != nil {
			t.Fatalf("completed item carries an error: %v", results[0].Err)
		}

		for i, res := range results[1:] {
			if res.Err == nil {
				t.Fatalf("item %d was neither processed nor marked", i+1)
			}

			if !errors.Is(res.Err, context.Canceled) {
				t.Fatalf("item %d err = %v, want context.Canceled chain", i+1, res.Err)
			}
		}
	})
}

// TestConvertBatchCallerDeadlineBoundsInFlight verifies B3: in-flight tasks are
// detached from batch cancellation, but the caller's deadline still bounds them.
// With no Request.Timeout or WorkerTimeout, a task whose work outlasts the caller
// deadline must fail with DeadlineExceeded instead of running to completion.
func TestConvertBatchCallerDeadlineBoundsInFlight(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		script := &scriptedExec{delay: 300 * time.Millisecond}
		c := fakeConverter(1, script.run)
		c.opts.WorkerTimeout = 0 // isolate the caller deadline as the only budget

		ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
		defer cancel()

		start := time.Now()

		results, err := c.ConvertBatch(ctx, reqs("only"))
		if err != nil {
			t.Fatalf("deadline must not surface a wholesale error: %v", err)
		}

		if elapsed := time.Since(start); elapsed != 40*time.Millisecond {
			t.Fatalf("batch ran %v; caller deadline did not bound the in-flight task", elapsed)
		}

		if len(results) != 1 {
			t.Fatalf("len = %d", len(results))
		}

		if !errors.Is(results[0].Err, context.DeadlineExceeded) {
			t.Fatalf("in-flight task err = %v, want context.DeadlineExceeded (caller deadline lost)", results[0].Err)
		}
	})
}

func TestConvertBatchOverallUnavailable(t *testing.T) {
	script := &scriptedExec{failures: map[string]error{
		"a": fmt.Errorf("%w: gone", ErrWorkerUnavailable),
		"b": fmt.Errorf("%w: gone", ErrWorkerUnavailable),
	}}
	c := fakeConverter(2, script.run)

	_, err := c.ConvertBatch(context.Background(), reqs("a", "b"))
	if !errors.Is(err, ErrWorkerUnavailable) {
		t.Fatalf("all-failed batch error = %v, want ErrWorkerUnavailable", err)
	}

	// One healthy item makes it a partial failure instead.
	script2 := &scriptedExec{failures: map[string]error{"a": fmt.Errorf("%w: gone", ErrWorkerUnavailable)}}

	c2 := fakeConverter(2, script2.run)
	if _, err := c2.ConvertBatch(context.Background(), reqs("a", "b")); err != nil {
		t.Fatalf("partial batch error = %v, want nil", err)
	}
}

func TestConvertStreamOrderAndSingleFailure(t *testing.T) {
	script := &scriptedExec{failures: map[string]error{"c": fmt.Errorf("%w: no", ErrUnsupportedFormat)}}
	c := fakeConverter(2, script.run)

	in := make(chan Request, 5)
	for _, r := range reqs("a", "b", "c", "d", "e") {
		in <- r
	}

	close(in)

	var got []string
	for res := range c.ConvertStream(context.Background(), in) {
		got = append(got, res.Source)
		switch res.Source {
		case "c":
			if !errors.Is(res.Err, ErrUnsupportedFormat) {
				t.Fatalf("c err = %v", res.Err)
			}
		default:
			if res.Err != nil {
				t.Fatalf("%s err = %v", res.Source, res.Err)
			}
		}
	}

	if want := []string{"a", "b", "c", "d", "e"}; !slices.Equal(got, want) {
		t.Fatalf("stream order = %v, want %v", got, want)
	}
}

// FR-19 / AC-027: completed results waiting for a slow predecessor still
// occupy the prefetch window, even when another worker is free to run.
func TestConvertStreamSlowFirstRequest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		c := fakeConverter(2, func(_ context.Context, req Request) Result {
			if req.Source == "first" {
				<-release
			}
			return Result{Source: req.Source, Status: StatusSucceeded}
		})
		c.opts.StreamPrefetch = 1
		requests := reqs("first", "b", "c", "d", "e", "f")

		in := make(chan Request, len(requests))
		for _, req := range requests {
			in <- req
		}

		close(in)

		out := c.ConvertStream(t.Context(), in)

		synctest.Wait()

		if got := len(requests) - len(in); got != 3 {
			t.Errorf("read %d inputs while first result blocked, want 2 workers + 1 prefetched", got)
		}

		close(release)

		for _, req := range requests {
			if res, ok := <-out; !ok || res.Source != req.Source {
				t.Fatalf("got %q, open=%v, want %q", res.Source, ok, req.Source)
			}
		}

		if _, ok := <-out; ok {
			t.Fatal("unexpected extra result")
		}
	})
}

func TestConvertStreamSlowConsumerBackpressure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		script := &scriptedExec{delay: 5 * time.Millisecond}
		c := fakeConverter(2, script.run)
		c.opts.StreamPrefetch = 2

		in := make(chan Request)
		go func() {
			defer close(in)

			for _, r := range reqs("a", "b", "c", "d", "e", "f", "g", "h") {
				select {
				case in <- r:
				case <-time.After(2 * time.Second):
					t.Error("producer blocked: no backpressure")
					return
				}
			}
		}()

		results := c.ConvertStream(context.Background(), in)

		consumed := 0
		for range results {
			consumed++

			time.Sleep(15 * time.Millisecond) // slower than production; fake clock under synctest
		}

		if consumed != 8 {
			t.Fatalf("consumed = %d", consumed)
		}

		if got := script.maxConcurrent(); got > 2 {
			t.Fatalf("max concurrent = %d, want <= 2", got)
		}
	})
}

func TestConvertStreamCanceledBeforeRead(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	in := make(chan Request, 1)
	in <- Request{Source: "untouched"}

	c := fakeConverter(1, (&scriptedExec{}).run)
	if _, ok := <-c.ConvertStream(ctx, in); ok || len(in) != 1 {
		t.Fatal("a pre-canceled stream consumed input or produced a result")
	}
}

func TestConvertStreamCancelStopsInput(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		script := &scriptedExec{delay: 200 * time.Millisecond}
		c := fakeConverter(1, script.run)

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		produced := atomic.Int64{}
		in := make(chan Request)

		producerDone := make(chan struct{})
		go func() {
			defer close(producerDone)
			defer close(in)

			for i := range 100 {
				select {
				case in <- Request{Source: fmt.Sprintf("s-%d", i), Format: "pdf"}:
					produced.Add(1)
				case <-ctx.Done():
					return
				}
			}
		}()

		consumed := 0
		for res := range c.ConvertStream(ctx, in) {
			consumed++
			if res.Err == nil && consumed > 2 {
				t.Fatalf("task %s finished after cancellation", res.Source)
			}

			if consumed == 2 {
				cancel()
			}
		}

		synctest.Wait()

		select {
		case <-producerDone:
		default:
			t.Fatal("producer goroutine leaked")
		}

		if got := produced.Load(); got > int64(consumed+c.workerLimit()+c.prefetch()) {
			t.Fatalf("produced %d inputs for %d results, exceeded the stream window", got, consumed)
		}
	})
}

func TestConvertIterBreakCancelsProduction(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		script := &scriptedExec{delay: 50 * time.Millisecond}
		c := fakeConverter(1, script.run)

		in := func(yield func(Request) bool) {
			for i := range 1000 {
				if !yield(Request{Source: fmt.Sprintf("i-%d", i), Format: "pdf", AutoDetectFilter: true}) {
					return
				}
			}
		}

		seen := 0

		for _, err := range c.ConvertIter(context.Background(), in) {
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			seen++
			if seen == 3 {
				break // must cancel the production below
			}
		}

		if seen != 3 {
			t.Fatalf("seen = %d", seen)
		}
	})
}

func TestValidateRequest(t *testing.T) {
	dir := t.TempDir()

	c := &Converter{opts: defaultOptions()}
	_ = os.WriteFile(filepath.Join(dir, "in.docx"), []byte("x"), 0o600)
	c.log = testLogger()

	good := Request{Source: dir + "/in.docx", Destination: dir + "/out.pdf", Format: "pdf", AutoDetectFilter: true}
	if _, err := c.validateRequestWithSource(good); err != nil {
		t.Fatalf("valid request rejected: %v", err)
	}

	cases := []Request{
		{Source: dir + "/in.docx", Destination: dir + "/out.pdf", Format: "  .PDF ", AutoDetectFilter: true},
		{Source: dir + "/in.docx", Destination: dir + "/out.pdf", FilterName: "writer_pdf_Export"},
	}
	for i, r := range cases {
		if _, err := c.validateRequestWithSource(r); err != nil {
			t.Fatalf("case %d rejected: %v", i, err)
		}
	}

	bad := []struct {
		name string
		req  Request
	}{
		{"no format", Request{Source: dir + "/in.docx", Destination: dir + "/out", AutoDetectFilter: true}},
		{"no autodetect", Request{Source: dir + "/in.docx", Destination: dir + "/out", Format: "pdf"}},
		{"both sources", Request{Source: dir + "/in.docx", SourceReader: strings.NewReader("x"), Destination: dir + "/out", Format: "pdf", AutoDetectFilter: true}},
		{"neither source", Request{Destination: dir + "/out", Format: "pdf", AutoDetectFilter: true}},
		{"both destinations", Request{Source: dir + "/in.docx", Destination: dir + "/out", DestinationWriter: io.Discard, Format: "pdf", AutoDetectFilter: true}},
		{"neither destination", Request{Source: dir + "/in.docx", Format: "pdf", AutoDetectFilter: true}},
		{"missing file", Request{Source: dir + "/nope.docx", Destination: dir + "/out", Format: "pdf", AutoDetectFilter: true}},
	}
	for _, tc := range bad {
		t.Run(tc.name, func(t *testing.T) {
			_, err := c.validateRequestWithSource(tc.req)
			if !errors.Is(err, ErrInvalidRequest) {
				t.Fatalf("err = %v, want ErrInvalidRequest chain", err)
			}
		})
	}

	// Whitelisted path enforcement.
	c.opts.Limits.AllowedDirs = []string{dir}
	c.allowedDirs = resolveAllowedDirs(c.opts.Limits.AllowedDirs)

	if _, err := c.validateRequestWithSource(good); err != nil {
		t.Fatalf("inside whitelist rejected: %v", err)
	}

	bad2 := Request{Source: "/etc/passwd", Destination: dir + "/out", Format: "pdf", AutoDetectFilter: true}
	if _, err := c.validateRequestWithSource(bad2); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("outside whitelist err = %v", err)
	}
}

func TestPrefetchIsIndependentOfWorkerLimit(t *testing.T) {
	c := &Converter{
		sem:  make(chan struct{}, 1),
		opts: defaultOptions(),
	}

	if got := c.prefetch(); got != defaultStreamPrefetch {
		t.Fatalf("prefetch = %d, want %d", got, defaultStreamPrefetch)
	}

	c.maxWorkers = 4
	if got := c.workerLimit(); got != 4 {
		t.Fatalf("workerLimit = %d, want 4", got)
	}

	c.opts.StreamPrefetch = 9
	if got := c.prefetch(); got != 9 {
		t.Fatalf("configured prefetch = %d, want 9", got)
	}
}

// TestConvertBatchSkipsInvalidTaskContexts guards the process-killing panic
// where a request rejected by the pre-loop was still dispatched with a nil
// context. It must use the production executor; a scripted exec that ignores
// its context would mask the bug.
func TestConvertBatchSkipsInvalidTaskContexts(t *testing.T) {
	c := newPoolConverter(t, &scriptedSession{caps: scriptedCaps()})
	c.temp = newTempSpace(t.TempDir(), 1<<20)
	c.exec = c.runAdmitted

	results, err := c.ConvertBatch(context.Background(), []Request{
		{Source: "expired-a", Timeout: time.Nanosecond},
		{Source: "expired-b", Timeout: time.Nanosecond},
	})
	if err != nil {
		t.Fatalf("ConvertBatch: %v", err)
	}

	if len(results) != 2 {
		t.Fatalf("results len = %d, want 2", len(results))
	}

	for i, res := range results {
		if res.Err == nil {
			t.Fatalf("result %d: got success, want a per-item deadline failure", i)
		}
	}
}

func TestConvertIterBreakDrainsAndCancels(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var inStopped atomic.Bool

		c := fakeConverter(1, func(ctx context.Context, req Request) Result {
			return Result{Source: req.Source, Status: StatusSucceeded}
		})

		in := func(yield func(Request) bool) {
			defer inStopped.Store(true)

			for i := range 100 {
				if !yield(Request{Source: fmt.Sprintf("doc-%d", i), Format: "pdf", AutoDetectFilter: true}) {
					return
				}
			}
		}

		seen := 0

		for _, err := range c.ConvertIter(context.Background(), in) {
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			seen++
			if seen == 1 {
				break
			}
		}

		synctest.Wait()

		if !inStopped.Load() {
			t.Fatal("producer did not stop after ConvertIter early break")
		}
	})
}

// fakeConverter builds a Converter whose executor is scripted, so batch and
// stream dispatch semantics are testable without LibreOffice.
func fakeConverter(workers int, exec Executor) *Converter {
	c := &Converter{
		opts: defaultOptions(),
		sem:  make(chan struct{}, workers),
		log:  testLogger(),
	}
	c.exec = exec
	return c
}

func testLogger() *slog.Logger {
	return slog.New(slog.DiscardHandler)
}

// reqs builds one simple PDF request per source path.
func reqs(sources ...string) []Request {
	out := make([]Request, len(sources))
	for i, s := range sources {
		out[i] = Request{Source: s, Destination: s + ".out", Format: "pdf", AutoDetectFilter: true}
	}
	return out
}
