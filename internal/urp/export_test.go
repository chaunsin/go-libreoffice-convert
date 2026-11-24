// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package urp

import (
	"fmt"
	"net"
	"slices"
	"strings"
	"sync"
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

	return append([]*IncomingCall(nil), o.calls...)
}

func exportRegistry() *unotype.Registry { //nolint:funcorder // M6 helpers are grouped by protocol stage / test subject
	r := NewRegistry()
	r.Register(testExportIface)
	r.RegisterMethod(testExportIface, methodHandle)
	r.RegisterMethod(testExportIface, methodEcho)
	return r
}

// newExportPeer builds a fake peer that shares the export-aware registry so it
// can decode the replies our dispatcher writes back.
func newExportPeer(nc net.Conn) *fakePeer { //nolint:funcorder // M6 helpers are grouped by protocol stage / test subject
	p := &fakePeer{
		nc:       nc,
		w:        newWriter(),
		pending:  make(map[string]*Request),
		rd:       newReader(exportRegistry()),
		incoming: make(chan any, 32),
		failed:   make(chan error, 1),
	}
	go p.loop()
	return p
}

// negotiatedExportPair returns a negotiated Conn and peer, both using the
// export-aware registry.
func negotiatedExportPair(t *testing.T) (*Conn, *fakePeer) { //nolint:funcorder // M6 helpers are grouped by protocol stage / test subject
	t.Helper()

	client, server := net.Pipe()
	p := newExportPeer(server)
	c := NewConn(client, exportRegistry())

	t.Cleanup(func() {
		_ = c.Close()
		_ = server.Close()
	})

	done := handshakeAsync(c)
	req := p.nextRequest(t)
	p.reply(t, &Reply{TID: req.TID, Method: MethodRequestChange, Return: int32(1)})
	commit := p.nextRequest(t)
	p.reply(t, &Reply{TID: commit.TID, Method: MethodCommitChange})
	waitHandshake(t, done)
	p.setCurrentContext()
	return c, p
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

// TestServeInboundQueueFullDegrades verifies the read loop never blocks on a
// full inbound queue and still attempts a void MUSTREPLY answer. A bare Conn is
// used so the dispatch loop does not drain the queue concurrently.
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

	if len(c.queue) != 1 {
		t.Fatalf("outbound queue = %d, want 1 void reply", len(c.queue))
	}
}

func TestServeInboundQueueFullVoidReplyForNonVoidMethod(t *testing.T) {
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

	if got := len(c.queue); got != 1 {
		t.Fatalf("outbound queue = %d, want 1 void reply", got)
	}
}

// M6 callback latency and export-table bounds (SPEC §8.1). The latency test
// uses the local net.Pipe peer, so it measures the Go-side path only:
// serve() stamps IncomingCall.ReceivedAt, and the exported object samples
// time.Since at dispatcher execution. No LibreOffice is involved.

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
