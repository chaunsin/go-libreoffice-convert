// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package urp

// M6 callback latency and export-table bounds (SPEC §8.1). The latency test
// uses the local net.Pipe peer, so it measures the Go-side path only:
// serve() stamps IncomingCall.ReceivedAt, and the exported object samples
// time.Since at dispatcher execution. No LibreOffice is involved.

import (
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"
)

type latencyObject struct {
	mu      sync.Mutex
	samples []time.Duration
}

func (o *latencyObject) Handle(call *IncomingCall) (*Reply, error) {
	o.mu.Lock()
	o.samples = append(o.samples, time.Since(call.ReceivedAt))
	o.mu.Unlock()

	reply := &Reply{TID: call.TID, Method: call.Method}
	if call.Method == methodEcho {
		if s, ok := call.Args[0].(string); ok {
			reply.Return = s + "!"
		}
	}
	return reply, nil
}

func (o *latencyObject) snapshot() []time.Duration {
	o.mu.Lock()
	defer o.mu.Unlock()

	return append([]time.Duration(nil), o.samples...)
}

// TestCallbackDispatchLatencyPercentiles checks the "readLoop → dispatcher"
// latency budget (p99 < 10 ms, local loopback, SPEC §8.1).
func TestCallbackDispatchLatencyPercentiles(t *testing.T) {
	c, p := negotiatedExportPair(t)
	obj := &latencyObject{}

	oid, err := c.Export(obj)
	if err != nil {
		t.Fatalf("Export: %v", err)
	}

	const n = 200
	for i := range n {
		tid := fmt.Sprintf("latency-%d", i)
		p.request(t, &Request{
			TID:    tid,
			OID:    oid,
			Iface:  testExportIface,
			Method: methodEcho,
			Args:   []any{"x"},
		})

		msg := p.next(t)
		if _, ok := msg.(*incomingReply); !ok {
			t.Fatalf("message %d = %T, want *incomingReply", i, msg)
		}
	}

	samples := obj.snapshot()
	if len(samples) != n {
		t.Fatalf("samples = %d, want %d", len(samples), n)
	}

	slices.Sort(samples)
	p50 := samples[n*50/100]
	p99 := samples[n*99/100]
	t.Logf("M6 callback dispatch latency: n=%d p50=%v p99=%v max=%v", n, p50, p99, samples[n-1])

	if p99 >= 10*time.Millisecond {
		t.Fatalf("p99 = %v, want < 10 ms", p99)
	}
}

// TestExportTableBounded verifies the exported-object table grows with the
// number of live exports and returns to zero after every Unexport (no leak
// across tasks, SPEC §8.1).
func TestExportTableBounded(t *testing.T) {
	c, _ := negotiatedExportPair(t)

	const n = 256

	oids := make([]string, 0, n)
	for range n {
		oid, err := c.Export(&recordingObject{})
		if err != nil {
			t.Fatalf("Export: %v", err)
		}

		oids = append(oids, oid)
	}

	c.mu.Lock()
	live := len(c.exported)
	c.mu.Unlock()

	if live != n {
		t.Fatalf("live exports = %d, want %d", live, n)
	}

	for _, oid := range oids {
		c.Unexport(oid)
	}

	c.mu.Lock()
	live = len(c.exported)
	c.mu.Unlock()

	if live != 0 {
		t.Fatalf("live exports after unexport = %d, want 0", live)
	}
}
