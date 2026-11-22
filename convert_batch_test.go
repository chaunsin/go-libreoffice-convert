// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package loconvert

import (
	"context"
	"testing"
)

func TestConvertBatchClosed(t *testing.T) {
	c := &Converter{}
	c.closed.Store(true)

	if _, err := c.ConvertBatch(context.Background(), nil); !isCode(err, ErrClosed) {
		t.Fatalf("ConvertBatch after Close = %v, want SDK_CLOSED", err)
	}
}

func TestConvertStreamClosed(t *testing.T) {
	c := &Converter{}
	c.closed.Store(true)

	out := c.ConvertStream(context.Background(), make(chan *Request))

	res, ok := <-out
	if !ok {
		t.Fatal("ConvertStream after Close yielded no result, want one SDK_CLOSED result")
	}

	if !isCode(res.Err, ErrClosed) {
		t.Fatalf("ConvertStream after Close Err = %v, want SDK_CLOSED", res.Err)
	}

	if res.Status != TaskFailed {
		t.Fatalf("ConvertStream after Close Status = %s, want failed", res.Status)
	}

	if _, ok := <-out; ok {
		t.Fatal("ConvertStream after Close yielded a second result, want a closed channel")
	}
}

func TestConvertIterClosed(t *testing.T) {
	c := &Converter{}
	c.closed.Store(true)

	count := 0
	for _, err := range c.ConvertIter(context.Background(), func(yield func(*Request) bool) {}) {
		count++

		if !isCode(err, ErrClosed) {
			t.Errorf("ConvertIter after Close yielded %v, want SDK_CLOSED", err)
		}
	}

	if count != 1 {
		t.Fatalf("ConvertIter after Close yielded %d results, want 1", count)
	}
}

// TestConvertBatchInvalidItems exercises the per-item error path without
// LibreOffice: every request fails root validation, so the batch short-circuits
// before touching the engine and each Result carries INVALID_CONFIG in order.
func TestConvertBatchInvalidItems(t *testing.T) {
	c := &Converter{}

	results, err := c.ConvertBatch(context.Background(), []*Request{
		{InputPath: "", OutputPath: "x.pdf", OutputFormat: "pdf"},
		nil,
	})
	if err != nil {
		t.Fatalf("ConvertBatch aggregate err = %v, want nil", err)
	}

	if len(results) != 2 {
		t.Fatalf("got %d results, want 2", len(results))
	}

	for i, res := range results {
		if !isCode(res.Err, ErrInvalidConfig) {
			t.Errorf("result %d Err = %v, want INVALID_CONFIG", i, res.Err)
		}

		if res.Status != TaskFailed {
			t.Errorf("result %d Status = %s, want failed (never dispatched)", i, res.Status)
		}
	}
}
