// Copyright (c) 2024-2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"context"
	"errors"
	"testing"
	"time"
)

// TestQueueFull verifies the bounded waiting queue (design.md §10.4): with the
// only running slot occupied and the queue full, a further task fails fast with
// QUEUE_FULL instead of queueing without bound. The occupying slot is held by
// hand so no LibreOffice or pool is needed; the queued waiter is released by
// cancellation before it can reach the conversion path.
func TestQueueFull(t *testing.T) {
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

	deadline := time.Now().Add(time.Second)
	for len(c.queue) == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}

	if len(c.queue) != 1 {
		t.Fatal("first waiter did not enter the bounded queue")
	}

	res := c.runTask(context.Background(), req)

	var cerr *Error
	if !errors.As(res.Err, &cerr) || cerr.Code != CodeQueueFull {
		t.Fatalf("err = %v, want CodeQueueFull", res.Err)
	}

	if !errors.Is(res.Err, ErrQueueFull) {
		t.Fatalf("err = %v, want ErrQueueFull in chain", res.Err)
	}

	cancel()
	<-done
}
