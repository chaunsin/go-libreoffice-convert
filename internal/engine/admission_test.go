// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"testing"
)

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

type failingTransport struct{ err error }

func (f failingTransport) DialContext(context.Context, string, string) (net.Conn, error) {
	return nil, f.err
}

func TestWithTransportDialWiresFailure(t *testing.T) {
	want := errors.New("dial failed")
	o := defaultOptions()
	WithTransportDial(failingTransport{err: want})(&o)

	if o.PoolDial == nil {
		t.Fatal("WithTransportDial did not install a pool dial")
	}

	_, err := o.PoolDial(context.Background(), "127.0.0.1:2002", slog.Default())
	if !errors.Is(err, want) {
		t.Fatalf("PoolDial error = %v, want %v", err, want)
	}
}
