// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"

	"github.com/chaunsin/go-libreoffice-convert/internal/worker"
)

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

func TestRunTaskQueueFull(t *testing.T) {
	c := &Converter{
		sem:   make(chan struct{}, 1),
		queue: make(chan struct{}, 1),
		opts:  defaultOptions(),
	}

	// Fill the running slot and the queue slot
	c.sem <- struct{}{}

	c.queue <- struct{}{}

	req := Request{Source: "doc.docx", Destination: "doc.pdf", Format: "pdf"}
	res := c.runTask(context.Background(), req)

	if !errors.Is(res.Err, ErrQueueFull) {
		t.Fatalf("res.Err = %v, want ErrQueueFull", res.Err)
	}

	if res.Status != StatusFailed {
		t.Fatalf("res.Status = %s, want failed", res.Status)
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
