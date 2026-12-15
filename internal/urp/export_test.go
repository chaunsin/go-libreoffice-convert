// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package urp

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chaunsin/go-libreoffice-convert/internal/unotype"
)

// Test-exported interface: XInteractionHandler-shaped, with one method taking
// a single interface argument (handle) and one taking a string (echo).
var (
	testExportIface = &unotype.Type{Class: unotype.ClassInterface, Name: "com.sun.star.task.TestInteractionHandler"}

	methodHandle = &unotype.Method{
		Name:       "handle",
		FunctionID: 3, // XInterface contributes 0/1/2, so first own member is 3
		In:         []*unotype.Type{unotype.TypeXInterface},
		Return:     unotype.TypeVoid,
	}
	methodEcho = &unotype.Method{
		Name:       "echo",
		FunctionID: 4,
		In:         []*unotype.Type{unotype.TypeString},
		Return:     unotype.TypeString,
	}
)

// recordingObject records the decoded calls it receives and answers echo with
// the argument suffixed, exercising the async reply path.
type recordingObject struct {
	mu    sync.Mutex
	calls []*IncomingCall
}

func (o *recordingObject) Handle(call *IncomingCall) (*Reply, error) {
	o.mu.Lock()
	o.calls = append(o.calls, call)
	o.mu.Unlock()

	reply := &Reply{TID: call.TID, Method: call.Method}
	if call.Method == methodEcho {
		if s, ok := call.Args[0].(string); ok {
			reply.Return = s + "!"
		}
	}
	return reply, nil
}

func (o *recordingObject) snapshot() []*IncomingCall {
	o.mu.Lock()
	defer o.mu.Unlock()

	return slices.Clone(o.calls)
}

// TestExportCallRoundTrip proves a registered incoming method is decoded from
// the method table, dispatched to the exported object off the read loop, and
// its reply written back to the peer with the original TID and return value.
func TestExportCallRoundTrip(t *testing.T) {
	c, p := negotiatedExportPair(t)

	obj := &recordingObject{}

	oid, err := c.Export(obj)
	if err != nil {
		t.Fatalf("Export: %v", err)
	}

	if !strings.HasPrefix(oid, exportedOIDPrefix) {
		t.Fatalf("Export OID = %q, want prefix %q", oid, exportedOIDPrefix)
	}

	p.request(t, &Request{
		TID:    "call-1",
		OID:    oid,
		Iface:  testExportIface,
		Method: methodEcho,
		Args:   []any{"hello"},
	})

	// The dispatcher writes a reply; the peer tracks this request in pending,
	// so it decodes the reply and delivers it on incoming.
	msg := p.next(t)

	reply, ok := msg.(*incomingReply)
	if !ok {
		t.Fatalf("message = %T, want *incomingReply", msg)
	}

	if reply.TID != "call-1" {
		t.Fatalf("reply TID = %q, want call-1", reply.TID)
	}

	if reply.Return != "hello!" {
		t.Fatalf("reply return = %v, want hello!", reply.Return)
	}

	calls := obj.snapshot()
	if len(calls) != 1 {
		t.Fatalf("object got %d calls, want 1", len(calls))
	}

	call := calls[0]
	if call.FunctionID != methodEcho.FunctionID || call.Args[0] != "hello" {
		t.Fatalf("decoded call = %+v", call)
	}
}

// TestExportUnknownMethodRejected proves an unregistered function ID is a
// protocol error rather than a guessed decode (PRD H8). The connection fails;
// we assert it terminates instead of panicking.
func TestExportUnknownMethodRejected(t *testing.T) {
	c, p := negotiatedExportPair(t)

	obj := &recordingObject{}

	oid, err := c.Export(obj)
	if err != nil {
		t.Fatalf("Export: %v", err)
	}

	unknown := &unotype.Method{Name: "bogus", FunctionID: 99, In: []*unotype.Type{unotype.TypeString}, Return: unotype.TypeVoid}
	p.request(t, &Request{
		TID:    "call-bad",
		OID:    oid,
		Iface:  testExportIface,
		Method: unknown,
		Args:   []any{"x"},
	})

	waitValue(t, c.done, "unknown method to terminate the connection")

	// Connection torn down by the protocol error, as intended.
	err = c.failure()
	if err == nil || errors.Is(err, ErrClosed) || !errors.Is(err, ErrProtocol) {
		t.Fatalf("failure = %v, want a protocol error carrying ErrProtocol", err)
	}
}

// TestUnexportStopsDispatch verifies Unexport removes the object so a later
// call on the same OID is rejected.
func TestUnexportStopsDispatch(t *testing.T) {
	c, p := negotiatedExportPair(t)
	obj := &recordingObject{}

	oid, err := c.Export(obj)
	if err != nil {
		t.Fatalf("Export: %v", err)
	}

	c.Unexport(oid)

	p.request(t, &Request{
		TID:    "call-after-unexport",
		OID:    oid,
		Iface:  testExportIface,
		Method: methodEcho,
		Args:   []any{"hello"},
	})

	waitValue(t, c.done, "call to unexported object to terminate the connection")

	if len(obj.snapshot()) != 0 {
		t.Fatal("unexported object still received a call")
	}

	err = c.failure()
	if err == nil || errors.Is(err, ErrClosed) || !errors.Is(err, ErrProtocol) {
		t.Fatalf("failure = %v, want a protocol error carrying ErrProtocol", err)
	}
}

// TestExportOIDUnique verifies two exports never share an OID.
func TestExportOIDUnique(t *testing.T) {
	c, _ := negotiatedExportPair(t)

	a, err := c.Export(&recordingObject{})
	if err != nil {
		t.Fatal(err)
	}

	b, err := c.Export(&recordingObject{})
	if err != nil {
		t.Fatal(err)
	}

	if a == b {
		t.Fatalf("two exports share OID %q", a)
	}
}

func TestExportRejectsNilObject(t *testing.T) {
	c, _ := negotiatedExportPair(t)
	if _, err := c.Export(nil); err == nil {
		t.Fatal("Export(nil) must be rejected")
	}
}

func TestSendReplyAsyncAndDroppedCounter(t *testing.T) {
	c, _ := negotiatedExportPair(t)
	if got := c.InboundDropped(); got != 0 {
		t.Fatalf("InboundDropped = %d, want 0 on a fresh connection", got)
	}

	if err := c.SendReplyAsync("deferred", methodEcho, "ok", false); err != nil {
		t.Fatalf("SendReplyAsync on a live connection: %v", err)
	}
}

func TestSendReplyAsyncOnClosedConnection(t *testing.T) {
	c, _ := negotiatedExportPair(t)
	if err := c.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	if err := c.SendReplyAsync("deferred", methodEcho, "ok", false); err == nil {
		t.Fatal("SendReplyAsync must report the stored connection error")
	}
}

// restrictedObject implements InterfaceExporter and exposes only its own test
// interface; queryInterface for anything else must return a void any.
type restrictedObject struct{ recordingObject }

func (*restrictedObject) SupportsInterface(iface *unotype.Type) bool {
	return iface != nil && iface.Name == testExportIface.Name
}

func TestExportQueryInterfaceRespectsExporter(t *testing.T) {
	c, p := negotiatedExportPair(t)

	oid, err := c.Export(&restrictedObject{})
	if err != nil {
		t.Fatalf("Export: %v", err)
	}

	p.request(t, &Request{
		TID:    "qi-unsupported",
		OID:    oid,
		Iface:  testExportIface,
		Method: unotype.MethodQueryInterface,
		Args:   []any{unotype.TypeXInterface},
	})

	msg := p.next(t)

	reply, ok := msg.(*incomingReply)
	if !ok {
		t.Fatalf("message = %T, want *incomingReply", msg)
	}

	got, ok := reply.Return.(unotype.Any)
	if !ok || got.Type != unotype.TypeVoid || got.Value != nil {
		t.Fatalf("queryInterface reply = %+v, want void any", reply.Return)
	}
}

// noMethodObject returns a Reply with no Method set, exercising the connection's
// contract to override it from the decoded request (export.go).
type noMethodObject struct{}

func (*noMethodObject) Handle(call *IncomingCall) (*Reply, error) {
	return &Reply{TID: call.TID, Return: "ok"}, nil
}

func TestExportReplyMethodOverridden(t *testing.T) {
	c, p := negotiatedExportPair(t)

	oid, err := c.Export(&noMethodObject{})
	if err != nil {
		t.Fatalf("Export: %v", err)
	}

	p.request(t, &Request{
		TID:    "reply-no-method",
		OID:    oid,
		Iface:  testExportIface,
		Method: methodEcho,
		Args:   []any{"hi"},
	})

	msg := p.next(t)

	reply, ok := msg.(*incomingReply)
	if !ok {
		t.Fatalf("message = %T, want *incomingReply", msg)
	}

	if reply.TID != "reply-no-method" {
		t.Fatalf("reply TID = %q, want reply-no-method", reply.TID)
	}
}

// failingObject exercises the dispatcher's failure contract: a configured panic
// or returned error must degrade to a RuntimeException exception reply without
// killing the dispatcher.
type failingObject struct {
	panicValue any
	err        error
}

func (o *failingObject) Handle(*IncomingCall) (*Reply, error) {
	if o.panicValue != nil {
		panic(o.panicValue)
	}
	return nil, o.err
}

// TestExportHandleFailureDegradesToExceptionReply proves that a panicking or
// failing strategy does not break the dispatcher, the connection or reply
// decoding: for void and non-void methods alike the peer receives a
// RuntimeException exception reply with the original TID, and later callbacks
// still round-trip.
func TestExportHandleFailureDegradesToExceptionReply(t *testing.T) {
	tests := []struct {
		name   string
		obj    ExportedObject
		method *unotype.Method
		args   []any
	}{
		{
			name:   "void panic",
			obj:    &failingObject{panicValue: "strategy exploded"},
			method: methodHandle,
			args:   []any{unotype.Interface{OID: "req"}},
		},
		{
			name:   "void error",
			obj:    &failingObject{err: errors.New("strategy failed")},
			method: methodHandle,
			args:   []any{unotype.Interface{OID: "req"}},
		},
		{
			name:   "non-void panic",
			obj:    &failingObject{panicValue: "strategy exploded"},
			method: methodEcho,
			args:   []any{"payload"},
		},
		{
			name:   "non-void error",
			obj:    &failingObject{err: errors.New("strategy failed")},
			method: methodEcho,
			args:   []any{"payload"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, p := negotiatedExportPair(t)

			badOID, err := c.Export(tt.obj)
			if err != nil {
				t.Fatalf("Export failing object: %v", err)
			}

			p.request(t, &Request{
				TID:    "call-fail",
				OID:    badOID,
				Iface:  testExportIface,
				Method: tt.method,
				Args:   tt.args,
			})

			requireRuntimeExceptionReply(t, p.next(t), "call-fail")

			if got := c.ReplyFailed(); got != 0 {
				t.Fatalf("ReplyFailed = %d, want 0", got)
			}

			// The dispatcher and connection must keep serving callbacks after the
			// failed Handle: a panic must not kill the dispatcher goroutine.
			goodOID, err := c.Export(&recordingObject{})
			if err != nil {
				t.Fatalf("Export after failure: %v", err)
			}

			p.request(t, &Request{
				TID:    "call-after",
				OID:    goodOID,
				Iface:  testExportIface,
				Method: methodEcho,
				Args:   []any{"still-alive"},
			})

			msg := p.next(t)

			reply, ok := msg.(*incomingReply)
			if !ok {
				t.Fatalf("message after failure = %T, want *incomingReply", msg)
			}

			if reply.TID != "call-after" || reply.Return != "still-alive!" {
				t.Fatalf("reply after failure = %+v, want TID call-after and return still-alive!", reply)
			}
		})
	}
}

// silentObject returns nil, nil: the deferred/one-way contract writes nothing
// back immediately.
type silentObject struct{}

func (*silentObject) Handle(*IncomingCall) (*Reply, error) {
	return nil, nil //nolint:nilnil // nil, nil is the deferred/one-way contract: no immediate reply is written
}

func TestDispatchWritesNothingWithoutReply(t *testing.T) {
	tests := []struct {
		name string
		obj  ExportedObject
		call *IncomingCall
	}{
		{
			name: "nil reply nil error keeps deferred semantics",
			obj:  &silentObject{},
			call: &IncomingCall{TID: "deferred", Method: methodEcho},
		},
		{
			name: "failure without method skips degraded reply",
			obj:  &failingObject{err: errors.New("boom")},
			call: &IncomingCall{TID: "no-method"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := &Conn{w: newWriter(), done: make(chan struct{})}
			c.outCond = sync.NewCond(&c.mu)

			c.dispatch(&incomingCallTask{obj: tt.obj, call: tt.call})

			if got := c.ReplyFailed(); got != 0 {
				t.Fatalf("ReplyFailed = %d, want 0", got)
			}

			if len(c.queue) != 0 {
				t.Fatalf("outbound queue = %d, want 0", len(c.queue))
			}
		})
	}
}

// TestServeInboundQueueFullDegrades verifies the read loop never blocks on a
// full inbound queue and still attempts a RuntimeException MUSTREPLY answer. A
// bare Conn is used so the dispatch loop does not drain the queue concurrently.
func TestServeInboundQueueFullDegrades(t *testing.T) {
	c := &Conn{
		w:        newWriter(),
		exported: map[string]ExportedObject{"oid": &recordingObject{}},
		inbound:  make(chan *incomingCallTask, 1),
	}
	c.outCond = sync.NewCond(&c.mu)

	call := func(tid string) *incomingRequest {
		return &incomingRequest{
			TID: tid, OID: "oid", Iface: testExportIface,
			Method: methodHandle, FunctionID: methodHandle.FunctionID,
			Args: []any{unotype.Interface{OID: "req"}},
		}
	}

	if err := c.serve(call("first")); err != nil {
		t.Fatalf("serve(first): %v", err)
	}

	if err := c.serve(call("overflow")); err != nil {
		t.Fatalf("serve(overflow): %v", err)
	}

	if got := c.InboundDropped(); got != 1 {
		t.Fatalf("InboundDropped = %d, want 1", got)
	}

	requireRuntimeExceptionReply(t, decodeQueuedReply(t, c, "overflow", methodHandle), "overflow")
}

func TestServeInboundQueueFullExceptionReplyForNonVoidMethod(t *testing.T) {
	c := &Conn{
		w:        newWriter(),
		exported: map[string]ExportedObject{"oid": &recordingObject{}},
		inbound:  make(chan *incomingCallTask), // unbuffered: every call overflows
	}
	c.outCond = sync.NewCond(&c.mu)

	req := &incomingRequest{
		TID: "tid-1", OID: "oid", Iface: testExportIface,
		Method: methodEcho, FunctionID: methodEcho.FunctionID,
		Args: []any{"payload"},
	}
	if err := c.serve(req); err != nil {
		t.Fatalf("serve: %v", err)
	}

	if got := c.InboundDropped(); got != 1 {
		t.Fatalf("InboundDropped = %d, want 1", got)
	}

	requireRuntimeExceptionReply(t, decodeQueuedReply(t, c, "tid-1", methodEcho), "tid-1")
}

// M6 callback latency and export-table bounds (SPEC §8.1). The latency test
// uses the local net.Pipe peer, so it measures the Go-side path only:
// serve() stamps IncomingCall.ReceivedAt, and the exported object samples
// time.Since at dispatcher execution. No LibreOffice is involved.

type latencyObject struct {
	mu      sync.Mutex
	calls   []string
	samples []time.Duration
}

func (o *latencyObject) Handle(call *IncomingCall) (*Reply, error) {
	d := time.Since(call.ReceivedAt)

	o.mu.Lock()
	o.calls = append(o.calls, call.TID)
	o.samples = append(o.samples, d)
	o.mu.Unlock()

	reply := &Reply{TID: call.TID, Method: call.Method}
	if call.Method == methodEcho {
		if s, ok := call.Args[0].(string); ok {
			reply.Return = s + "!"
		}
	}
	return reply, nil
}

func (o *latencyObject) snapshot() ([]string, []time.Duration) {
	o.mu.Lock()
	defer o.mu.Unlock()

	return slices.Clone(o.calls), slices.Clone(o.samples)
}

// TestCallbackDispatchLatencyPercentiles exercises 200 sequential callback
// round trips over a local net.Pipe peer and verifies that every callback is
// dispatched in order and answered with the expected TID and return value.
//
// Dispatch latency is logged for observation only: wall-clock samples vary
// with CI load and the race detector, so the SPEC §8.1 p99 < 10 ms budget is
// not enforced as a hard failure here. Use BenchmarkCallbackDispatch for
// repeatable numbers. Percentiles use the nearest-rank definition: index
// ceil(p*n)-1 in the sorted samples (n=200 makes p99 the 198th sample).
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

		reply, ok := msg.(*incomingReply)
		if !ok {
			t.Fatalf("message %d = %T, want *incomingReply", i, msg)
		}

		if reply.TID != tid {
			t.Fatalf("reply %d TID = %q, want %q", i, reply.TID, tid)
		}

		if reply.Return != "x!" {
			t.Fatalf("reply %d return = %v, want x!", i, reply.Return)
		}
	}

	calls, samples := obj.snapshot()
	if len(calls) != n || len(samples) != n {
		t.Fatalf("calls = %d, samples = %d, want %d each", len(calls), len(samples), n)
	}

	for i, tid := range calls {
		if want := fmt.Sprintf("latency-%d", i); tid != want {
			t.Fatalf("call %d TID = %q, want %q", i, tid, want)
		}
	}

	if got := c.ReplyFailed(); got != 0 {
		t.Fatalf("ReplyFailed = %d, want 0", got)
	}

	if got := c.InboundDropped(); got != 0 {
		t.Fatalf("InboundDropped = %d, want 0", got)
	}

	slices.Sort(samples)

	p50 := samples[int(math.Ceil(0.50*float64(n)))-1]
	p99 := samples[int(math.Ceil(0.99*float64(n)))-1]
	t.Logf("M6 callback dispatch latency (observed only): n=%d p50=%v p99=%v max=%v", n, p50, p99, samples[n-1])
}

// benchObject records only the most recent dispatch latency so the benchmark
// reports the in-process readLoop → dispatcher latency without retaining one
// sample per iteration.
type benchObject struct {
	last atomic.Int64
}

func (o *benchObject) Handle(call *IncomingCall) (*Reply, error) {
	o.last.Store(int64(time.Since(call.ReceivedAt)))

	reply := &Reply{TID: call.TID, Method: call.Method}
	if call.Method == methodEcho {
		if s, ok := call.Args[0].(string); ok {
			reply.Return = s + "!"
		}
	}
	return reply, nil
}

// BenchmarkCallbackDispatch measures one full callback round trip per
// iteration over a local net.Pipe peer, reusing the negotiated export pair.
// The framework ns/op covers request encoding, pipe transport, serve() decode,
// dispatcher wake-up, reply encoding and peer decode; "dispatch-ns/op" reports
// the separate in-process dispatcher latency averaged over iterations
// (time.Since(ReceivedAt) at Handle entry, not a percentile).
func BenchmarkCallbackDispatch(b *testing.B) {
	c, p := negotiatedExportPair(b)
	obj := &benchObject{}

	oid, err := c.Export(obj)
	if err != nil {
		b.Fatalf("Export: %v", err)
	}

	var (
		iterations    int
		dispatchTotal time.Duration
	)

	b.ReportAllocs()

	for b.Loop() {
		tid := "bench-" + strconv.Itoa(iterations)
		iterations++

		p.request(b, &Request{
			TID:    tid,
			OID:    oid,
			Iface:  testExportIface,
			Method: methodEcho,
			Args:   []any{"x"},
		})

		msg := p.next(b)

		reply, ok := msg.(*incomingReply)
		if !ok {
			b.Fatalf("message = %T, want *incomingReply", msg)
		}

		if reply.TID != tid || reply.Return != "x!" {
			b.Fatalf("reply = %+v, want TID %q and return x!", reply, tid)
		}

		dispatchTotal += time.Duration(obj.last.Load())
	}

	if iterations > 0 {
		b.ReportMetric(float64(dispatchTotal.Nanoseconds())/float64(iterations), "dispatch-ns/op")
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

func exportRegistry() *unotype.Registry {
	r := NewRegistry()
	r.Register(testExportIface)
	r.RegisterMethod(testExportIface, methodHandle)
	r.RegisterMethod(testExportIface, methodEcho)
	return r
}

// negotiatedExportPair returns a negotiated Conn and peer, both using the
// export-aware registry.
func negotiatedExportPair(tb testing.TB) (*Conn, *fakePeer) {
	tb.Helper()

	client, server := net.Pipe()
	p := newFakePeerWithRegistry(server, exportRegistry())
	c := NewConn(client, exportRegistry())

	tb.Cleanup(func() {
		_ = c.Close()
		_ = server.Close()
	})

	done := handshakeAsync(c)
	req := p.nextRequest(tb)
	p.reply(tb, &Reply{TID: req.TID, Method: MethodRequestChange, Return: int32(1)})
	commit := p.nextRequest(tb)
	p.reply(tb, &Reply{TID: commit.TID, Method: MethodCommitChange})
	waitHandshake(tb, done)
	p.setCurrentContext()
	return c, p
}

// requireRuntimeExceptionReply asserts that a decoded reply is an exception
// carrying a RuntimeException with a non-empty message and null context.
func requireRuntimeExceptionReply(tb testing.TB, msg any, wantTID string) *incomingReply {
	tb.Helper()

	reply, ok := msg.(*incomingReply)
	if !ok {
		tb.Fatalf("message = %T, want *incomingReply", msg)
	}

	if reply.TID != wantTID {
		tb.Fatalf("reply TID = %q, want %q", reply.TID, wantTID)
	}

	if !reply.Exception {
		tb.Fatalf("reply is not an exception: %+v", reply)
	}

	exc, ok := reply.Return.(unotype.Any)
	if !ok || exc.Type != unotype.TypeRuntimeException {
		tb.Fatalf("exception return = %#v, want RuntimeException any", reply.Return)
	}

	st, ok := exc.Value.(*unotype.Struct)
	if !ok || st == nil || st.Type != unotype.TypeRuntimeException {
		tb.Fatalf("exception value = %#v, want RuntimeException struct", exc.Value)
	}

	if len(st.Values) != 2 {
		tb.Fatalf("RuntimeException values = %d, want 2", len(st.Values))
	}

	if message, ok := st.Values[0].(string); !ok || message == "" {
		tb.Fatalf("RuntimeException Message = %#v, want non-empty string", st.Values[0])
	}

	if ctx, ok := st.Values[1].(unotype.Interface); !ok || ctx.OID != "" {
		tb.Fatalf("RuntimeException Context = %#v, want null interface (empty OID)", st.Values[1])
	}
	return reply
}

// decodeQueuedReply decodes the single framed reply queued on a bare Conn as
// the peer would for the pending method, consuming the block body exactly.
func decodeQueuedReply(t *testing.T, c *Conn, tid string, method *unotype.Method) *incomingReply {
	t.Helper()

	if len(c.queue) != 1 {
		t.Fatalf("outbound queue = %d, want 1 reply", len(c.queue))
	}

	data := c.queue[0].data
	if len(data) < frameHeaderSize {
		t.Fatalf("queued frame length = %d, want >= %d", len(data), frameHeaderSize)
	}

	size, count := binary.BigEndian.Uint32(data[0:4]), binary.BigEndian.Uint32(data[4:8])
	if int(size) != len(data)-frameHeaderSize || count != 1 {
		t.Fatalf("frame header = size %d count %d, want size %d count 1", size, count, len(data)-frameHeaderSize)
	}

	rd := newReader(exportRegistry())
	rd.startBlock(data[frameHeaderSize:])

	msg, err := rd.readMessage(map[string]*Request{tid: {TID: tid, Method: method}}, true)
	if err != nil {
		t.Fatalf("decode queued reply: %v", err)
	}

	if err := rd.dec.done(); err != nil {
		t.Fatalf("decode queued reply trailing bytes: %v", err)
	}

	reply, ok := msg.(*incomingReply)
	if !ok {
		t.Fatalf("decoded message = %T, want *incomingReply", msg)
	}
	return reply
}
