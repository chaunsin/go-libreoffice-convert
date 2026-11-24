// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package urp

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"runtime"
	"testing"
	"time"

	"github.com/chaunsin/go-libreoffice-convert/internal/unotype"
)

// M1: a claimed sequence length must not reserve memory for elements that
// cannot fit on the wire, and growth must follow decoded elements.

func TestSequenceLengthTightenedByElementSize(t *testing.T) {
	const n = 1 << 20

	buf := make([]byte, 5+n)
	buf[0] = 0xFF
	binary.BigEndian.PutUint32(buf[1:5], n)

	var before, after runtime.MemStats

	runtime.ReadMemStats(&before)

	d := newDecoder(buf, testRegistry(), &readerState{})
	_, err := d.readValue(unotype.SequenceOf(unotype.TypeLong))

	runtime.ReadMemStats(&after)

	if err == nil {
		t.Fatal("sequence length beyond the element budget accepted, want error")
	}
	// The old cap=n pre-allocation reserved 16 MiB before decoding element one.
	if grew := after.TotalAlloc - before.TotalAlloc; grew > 8<<20 {
		t.Fatalf("rejected sequence allocated %d bytes, want no large pre-allocation", grew)
	}
}

func TestSequenceManyEmptyStrings(t *testing.T) {
	const n = 100000

	buf := make([]byte, 5+n)
	buf[0] = 0xFF
	binary.BigEndian.PutUint32(buf[1:5], n)

	d := newDecoder(buf, testRegistry(), &readerState{})

	v, err := d.readValue(unotype.SequenceOf(unotype.TypeString))
	if err != nil {
		t.Fatalf("readValue: %v", err)
	}

	items, ok := v.([]any)
	if !ok || len(items) != n {
		t.Fatalf("decoded %T of length %d, want []any of length %d", v, len(items), n)
	}

	if err := d.done(); err != nil {
		t.Fatalf("done: %v", err)
	}
}

// M4: a message whose encoding fails must leave the writer caches exactly as
// they were, because the peer never sees it and resolves indices positionally.

func TestFailedRequestDoesNotPolluteCaches(t *testing.T) {
	cases := []struct {
		name  string
		bad   *Request
		third *Request
	}{
		{
			name: "tid",
			bad: &Request{
				TID: "tid-2", OID: "oid-1", Iface: unotype.TypeXInterface,
				Method: badArgMethod(), Args: []any{"not a long"},
			},
			third: queryRequest("tid-2"),
		},
		{
			name: "oid",
			bad: &Request{
				TID: "tid-1", OID: "oid-2", Iface: unotype.TypeXInterface,
				Method: badArgMethod(), Args: []any{"not a long"},
			},
			third: &Request{
				TID: "tid-1", OID: "oid-2", Iface: unotype.TypeXInterface,
				Method: unotype.MethodQueryInterface, Args: []any{unotype.TypeXInterface},
			},
		},
		{
			name: "type",
			bad: &Request{
				TID: "tid-1", OID: "oid-1", Iface: TypeXCurrentContext,
				Method: badArgMethod(), Args: []any{"not a long"},
			},
			third: &Request{
				TID: "tid-1", OID: "oid-1", Iface: TypeXCurrentContext,
				Method: unotype.MethodQueryInterface, Args: []any{unotype.TypeXInterface},
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := newWriter()
			first := writeRequestBytes(t, w, queryRequest("tid-1"))

			w.enc.buf = w.enc.buf[:0]
			if err := w.writeRequest(tc.bad); err == nil {
				t.Fatal("bad request accepted, want error")
			}

			third := writeRequestBytes(t, w, tc.third)

			// A peer that only ever received the two successful messages must
			// decode both; a polluted cache would emit a bare index the peer
			// never learned.
			r := newReader(testRegistry())

			r.startBlock(first)

			if _, err := r.readMessage(nil, false); err != nil {
				t.Fatalf("first request: %v", err)
			}

			r.startBlock(third)

			if _, err := r.readMessage(nil, false); err != nil {
				t.Fatalf("request after a failed encode: %v", err)
			}
		})
	}
}

func TestFailedReplyDoesNotPolluteTIDCache(t *testing.T) {
	w := newWriter()
	first := writeReplyBytes(t, w, &Reply{TID: "tid-1", Method: MethodRequestChange, Return: int32(1)})

	w.enc.buf = w.enc.buf[:0]
	if err := w.writeReply(&Reply{TID: "tid-2", Method: MethodRequestChange, Return: "not a long"}); err == nil {
		t.Fatal("bad reply accepted, want error")
	}

	third := writeReplyBytes(t, w, &Reply{TID: "tid-2", Method: MethodRequestChange, Return: int32(2)})

	r := newReader(testRegistry())
	pending := map[string]*Request{
		"tid-1": {TID: "tid-1", Method: MethodRequestChange},
		"tid-2": {TID: "tid-2", Method: MethodRequestChange},
	}

	r.startBlock(first)

	if _, err := r.readMessage(pending, false); err != nil {
		t.Fatalf("first reply: %v", err)
	}

	r.startBlock(third)

	if _, err := r.readMessage(pending, false); err != nil {
		t.Fatalf("reply after a failed encode: %v", err)
	}
}

func TestFailedRequestRollsBackEviction(t *testing.T) {
	w := newWriter()
	for i := range cacheSize {
		writeRequestBytes(t, w, &Request{
			TID: fmt.Sprintf("tid-%d", i), OID: "oid-1", Iface: unotype.TypeXInterface,
			Method: unotype.MethodQueryInterface, Args: []any{unotype.TypeXInterface},
		})
	}

	w.enc.buf = w.enc.buf[:0]

	bad := &Request{
		TID: "tid-new", OID: "oid-1", Iface: unotype.TypeXInterface,
		Method: badArgMethod(), Args: []any{"not a long"},
	}
	if err := w.writeRequest(bad); err == nil {
		t.Fatal("bad request accepted, want error")
	}

	if want := fmt.Sprintf("tid-%d", cacheSize-1); w.lastTID != want {
		t.Fatalf("lastTID = %q after a failed encode, want %q", w.lastTID, want)
	}

	buf := writeRequestBytes(t, w, &Request{
		TID: "tid-new", OID: "oid-1", Iface: unotype.TypeXInterface,
		Method: unotype.MethodQueryInterface, Args: []any{unotype.TypeXInterface},
	})
	// Without rollback the failed encode leaves tid-new cached, so this
	// request would reference an index the peer associates with tid-0.
	if buf[0]&flagNewTID == 0 || !bytes.Contains(buf, []byte("tid-new")) {
		t.Fatalf("TID referenced by bare index after a failed encode: %v", buf)
	}
}

// L1: timed-out calls keep their pending entry for a late reply, but only for
// a bounded grace period; Close releases everything immediately.

func TestCallTimeoutPendingSweptAfterTTL(t *testing.T) {
	c, p := negotiatedPair(t)
	ctx, cancel := context.WithCancel(context.Background())
	ch := make(chan error, 1)

	go func() {
		_, _, err := c.Call(ctx, "oid-1", unotype.TypeXInterface, unotype.MethodQueryInterface, []any{unotype.TypeXInterface})
		ch <- err
	}()

	req := p.nextRequest(t)

	cancel()

	if err := <-ch; !errors.Is(err, context.Canceled) {
		t.Fatalf("Call error = %v, want context.Canceled", err)
	}

	c.mu.Lock()
	_, kept := c.pending[req.TID]
	_, stamped := c.expired[req.TID]
	c.mu.Unlock()

	if !kept || !stamped {
		t.Fatalf("pending kept = %v, expired stamped = %v, want both true", kept, stamped)
	}

	// Age the entry past the TTL without waiting for it.
	c.mu.Lock()
	c.expired[req.TID] = time.Now().Add(-time.Second)
	c.mu.Unlock()

	ch2 := make(chan error, 1)

	go func() {
		_, _, err := c.Call(context.Background(), "oid-2", unotype.TypeXInterface, unotype.MethodQueryInterface, []any{unotype.TypeXInterface})
		ch2 <- err
	}()

	req2 := p.nextRequest(t)
	p.reply(t, &Reply{TID: req2.TID, Method: unotype.MethodQueryInterface, Return: unotype.Any{Type: unotype.TypeVoid}})

	if err := <-ch2; err != nil {
		t.Fatalf("Call after sweep: %v", err)
	}

	c.mu.Lock()
	_, still := c.pending[req.TID]
	n := len(c.pending)
	c.mu.Unlock()

	if still || n != 0 {
		t.Fatalf("expired pending entry survived: still = %v, pending = %d", still, n)
	}
}

func TestRepeatedTimeoutsBounded(t *testing.T) {
	c, p := negotiatedPair(t)

	const n = 50

	for range n {
		ctx, cancel := context.WithCancel(context.Background())
		ch := make(chan error, 1)

		go func() {
			_, _, err := c.Call(ctx, "oid-1", unotype.TypeXInterface, unotype.MethodQueryInterface, []any{unotype.TypeXInterface})
			ch <- err
		}()

		p.nextRequest(t)
		cancel()

		if err := <-ch; !errors.Is(err, context.Canceled) {
			t.Fatalf("Call error = %v, want context.Canceled", err)
		}
	}

	c.mu.Lock()
	if len(c.pending) != n || len(c.expired) != n {
		c.mu.Unlock()
		t.Fatalf("pending = %d, expired = %d, want %d each", len(c.pending), len(c.expired), n)
	}

	for tid := range c.expired {
		c.expired[tid] = time.Now().Add(-time.Second)
	}
	c.mu.Unlock()

	ch := make(chan error, 1)

	go func() {
		_, _, err := c.Call(context.Background(), "oid-1", unotype.TypeXInterface, unotype.MethodQueryInterface, []any{unotype.TypeXInterface})
		ch <- err
	}()

	req := p.nextRequest(t)
	p.reply(t, &Reply{TID: req.TID, Method: unotype.MethodQueryInterface, Return: unotype.Any{Type: unotype.TypeVoid}})

	if err := <-ch; err != nil {
		t.Fatalf("Call after sweep: %v", err)
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	if len(c.pending) != 0 || len(c.expired) != 0 {
		t.Fatalf("pending = %d, expired = %d after sweep, want 0", len(c.pending), len(c.expired))
	}
}

func TestLateReplyAfterTTLFailsConnection(t *testing.T) {
	c, p := negotiatedPair(t)
	ctx, cancel := context.WithCancel(context.Background())
	ch := make(chan error, 1)

	go func() {
		_, _, err := c.Call(ctx, "oid-1", unotype.TypeXInterface, unotype.MethodQueryInterface, []any{unotype.TypeXInterface})
		ch <- err
	}()

	req := p.nextRequest(t)

	cancel()

	if err := <-ch; !errors.Is(err, context.Canceled) {
		t.Fatalf("Call error = %v, want context.Canceled", err)
	}

	c.mu.Lock()
	c.expired[req.TID] = time.Now().Add(-time.Second)
	c.mu.Unlock()

	ch2 := make(chan error, 1)

	go func() {
		_, _, err := c.Call(context.Background(), "oid-2", unotype.TypeXInterface, unotype.MethodQueryInterface, []any{unotype.TypeXInterface})
		ch2 <- err
	}()

	// The new call sweeps the aged entry; the late reply then arrives for a
	// TID the connection no longer knows, which is a protocol error.
	p.nextRequest(t)
	p.reply(t, &Reply{TID: req.TID, Method: unotype.MethodQueryInterface, Return: unotype.Any{Type: unotype.TypeVoid}})

	waitValue(t, c.done, "late reply after the TTL to terminate the connection")

	if err := <-ch2; err == nil {
		t.Fatal("Call survived the protocol error")
	}
}

func TestCloseClearsPending(t *testing.T) {
	c, p := negotiatedPair(t)
	ch := make(chan error, 1)

	go func() {
		_, _, err := c.Call(context.Background(), "oid-1", unotype.TypeXInterface, unotype.MethodQueryInterface, []any{unotype.TypeXInterface})
		ch <- err
	}()

	p.nextRequest(t)

	if err := c.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	if err := <-ch; err == nil {
		t.Fatal("Call survived Close")
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	if len(c.pending) != 0 || len(c.waiters) != 0 || len(c.expired) != 0 {
		t.Fatalf("tables not cleared: pending=%d waiters=%d expired=%d", len(c.pending), len(c.waiters), len(c.expired))
	}
}

// L2: a stalled peer must produce backpressure instead of unbounded queue
// growth, and the connection must recover once the peer drains.

func TestWriteQueueBackpressure(t *testing.T) {
	c, p := negotiatedPair(t)

	// The peer stops reading once its incoming buffer is full, so writeLoop
	// blocks on the socket and the queue fills up.
	sent := 0

	var fullErr error

	for range maxQueueLen + 64 {
		err := c.Release("oid-1", unotype.TypeXInterface)
		if err != nil {
			fullErr = err
			break
		}

		sent++
	}

	if !errors.Is(fullErr, ErrQueueFull) {
		t.Fatalf("Release error = %v, want ErrQueueFull", fullErr)
	}

	c.mu.Lock()
	connErr := c.err
	c.mu.Unlock()

	if connErr != nil {
		t.Fatalf("backpressure failed the connection: %v", connErr)
	}

	for range sent {
		p.nextRequest(t)
	}

	if err := c.Release("oid-1", unotype.TypeXInterface); err != nil {
		t.Fatalf("Release after drain: %v", err)
	}

	p.nextRequest(t)
}

// M2: the initial dial must fail within a bounded time on a blackhole
// endpoint and must respect the caller's context.

func TestDialBlackholeFailsWithinTimeout(t *testing.T) {
	old := dialTimeout
	dialTimeout = 200 * time.Millisecond

	t.Cleanup(func() { dialTimeout = old })

	done := make(chan error, 1)

	go func() {
		_, err := Dial(context.Background(), "10.255.255.1:9", NewRegistry())
		done <- err
	}()

	select {
	case err := <-done:
		if err == nil {
			t.Fatal("dial to a blackhole address succeeded, want error")
		}
	case <-time.After(6 * time.Second):
		err := <-done // let the dial finish before restoring dialTimeout
		t.Fatalf("dial did not fail within the timeout (eventual error: %v)", err)
	}
}

func TestDialRespectsContext(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()

	start := time.Now()

	_, err := Dial(ctx, "10.255.255.1:9", NewRegistry())
	if err == nil {
		t.Fatal("dial to a blackhole address succeeded, want error")
	}

	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("dial took %v, want it to respect the context deadline", elapsed)
	}
}

func TestDialLocalAcceptor(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}

	t.Cleanup(func() { _ = ln.Close() })

	type result struct {
		c   *Conn
		err error
	}

	ch := make(chan result, 1)

	go func() {
		conn, dialErr := Dial(context.Background(), ln.Addr().String(), testRegistry())
		ch <- result{conn, dialErr}
	}()

	nc, err := ln.Accept()
	if err != nil {
		t.Fatalf("accept: %v", err)
	}

	t.Cleanup(func() { _ = nc.Close() })

	p := newFakePeer(nc)

	req := p.nextRequest(t)
	p.reply(t, &Reply{TID: req.TID, Method: MethodRequestChange, Return: int32(1)})

	commit := p.nextRequest(t)
	p.reply(t, &Reply{TID: commit.TID, Method: MethodCommitChange})

	got := waitValue(t, ch, "Dial")
	if got.err != nil {
		t.Fatalf("Dial: %v", got.err)
	}

	t.Cleanup(func() { _ = got.c.Close() })

	if !got.c.CurrentContextMode() {
		t.Fatal("CurrentContext mode off after the Dial handshake")
	}
}

func badArgMethod() *unotype.Method {
	return &unotype.Method{Name: "bad", FunctionID: 3, In: []*unotype.Type{unotype.TypeLong}, Return: unotype.TypeVoid}
}

func writeReplyBytes(t *testing.T, w *writer, r *Reply) []byte {
	t.Helper()

	w.enc.buf = w.enc.buf[:0]
	if err := w.writeReply(r); err != nil {
		t.Fatalf("writeReply: %v", err)
	}

	return append([]byte(nil), w.enc.buf...)
}
