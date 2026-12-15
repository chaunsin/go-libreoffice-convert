// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package urp

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/chaunsin/go-libreoffice-convert/internal/unotype"
)

// testWaitTimeout bounds waits for asynchronous test signals. These tests use
// in-memory pipes, so hitting it means a real regression rather than slow I/O.
const testWaitTimeout = 5 * time.Second

// fakePeer plays the LibreOffice side of a connection. It reuses the codec but
// keeps its own caches and last-type/OID/TID state, so a framing or cache bug on
// either side shows up as a decode failure.
type fakePeer struct {
	nc net.Conn

	mu      sync.Mutex
	w       *writer
	pending map[string]*Request

	rd       *reader
	incoming chan any
	failed   chan error
}

func (p *fakePeer) loop() {
	var hdr [8]byte

	for {
		if _, err := io.ReadFull(p.nc, hdr[:]); err != nil {
			p.failed <- err
			return
		}

		size := binary.BigEndian.Uint32(hdr[0:4])

		body := make([]byte, size)
		if _, err := io.ReadFull(p.nc, body); err != nil {
			p.failed <- err
			return
		}

		p.mu.Lock()
		p.rd.startBlock(body)
		msg, err := p.rd.readMessage(p.pending, p.w.currentContextOn)
		p.mu.Unlock()

		if err != nil {
			p.failed <- err
			return
		}

		p.incoming <- msg
	}
}

func (p *fakePeer) next(tb testing.TB) any {
	tb.Helper()

	select {
	case msg := <-p.incoming:
		return msg
	case err := <-p.failed:
		tb.Fatalf("peer read failed: %v", err)
	case <-time.After(testWaitTimeout):
		tb.Fatal("timed out waiting for a message")
	}

	return nil
}

func (p *fakePeer) nextRequest(tb testing.TB) *incomingRequest {
	tb.Helper()

	msg := p.next(tb)

	req, ok := msg.(*incomingRequest)
	if !ok {
		tb.Fatalf("message = %T, want *incomingRequest", msg)
	}

	return req
}

func (p *fakePeer) reply(tb testing.TB, r *Reply) {
	tb.Helper()

	p.mu.Lock()

	p.w.enc.buf = p.w.enc.buf[:0]
	if err := p.w.writeReply(r); err != nil {
		p.mu.Unlock()
		tb.Fatalf("peer writeReply: %v", err)
	}

	msg, err := frame(p.w.enc.buf)
	p.mu.Unlock()

	if err != nil {
		tb.Fatalf("peer frame: %v", err)
	}

	if _, err := p.nc.Write(msg.data); err != nil {
		tb.Fatalf("peer write: %v", err)
	}
}

func (p *fakePeer) request(tb testing.TB, r *Request) {
	tb.Helper()

	p.mu.Lock()
	p.pending[r.TID] = r

	p.w.enc.buf = p.w.enc.buf[:0]
	if err := p.w.writeRequest(r); err != nil {
		p.mu.Unlock()
		tb.Fatalf("peer writeRequest: %v", err)
	}

	msg, err := frame(p.w.enc.buf)
	p.mu.Unlock()

	if err != nil {
		tb.Fatalf("peer frame: %v", err)
	}

	if _, err := p.nc.Write(msg.data); err != nil {
		tb.Fatalf("peer write: %v", err)
	}
}

func (p *fakePeer) setCurrentContext() {
	p.mu.Lock()
	p.w.currentContextOn = true
	p.mu.Unlock()
}

// The client wins the random comparison, so it commits CurrentContext itself.
func TestHandshakeClientCommits(t *testing.T) {
	c, p := pipePair(t)
	done := handshakeAsync(c)

	req := p.nextRequest(t)
	if req.OID != ProtocolPropertiesOID || req.FunctionID != FuncRequestChange {
		t.Fatalf("first message = %+v, want requestChange", req)
	}

	if req.TID != ProtocolPropertiesTID {
		t.Fatalf("TID = %q, want %q", req.TID, ProtocolPropertiesTID)
	}

	if _, ok := req.Args[0].(int32); !ok {
		t.Fatalf("requestChange argument = %#v, want long", req.Args[0])
	}

	p.reply(t, &Reply{TID: req.TID, Method: MethodRequestChange, Return: int32(1)})

	commit := p.nextRequest(t)
	if commit.FunctionID != FuncCommitChange {
		t.Fatalf("second message = %+v, want commitChange", commit)
	}

	props, ok := commit.Args[0].([]any)
	if !ok || len(props) != 1 {
		t.Fatalf("commitChange argument = %#v, want one property", commit.Args[0])
	}

	prop, ok := props[0].(*unotype.Struct)
	if !ok {
		t.Fatalf("property = %T, want *unotype.Struct", props[0])
	}

	if prop.Values[0] != CurrentContextProperty {
		t.Fatalf("property = %#v, want CurrentContext", prop.Values[0])
	}

	p.reply(t, &Reply{TID: commit.TID, Method: MethodCommitChange})

	waitHandshake(t, done)

	if !c.CurrentContextMode() {
		t.Fatal("CurrentContext mode off after a successful commitChange")
	}
}

// The peer rejects CurrentContext, so negotiation still succeeds but the writer
// must not emit a current context.
func TestHandshakeCurrentContextRejected(t *testing.T) {
	c, p := pipePair(t)
	done := handshakeAsync(c)

	req := p.nextRequest(t)
	p.reply(t, &Reply{TID: req.TID, Method: MethodRequestChange, Return: int32(1)})

	commit := p.nextRequest(t)
	p.reply(t, &Reply{
		TID:       commit.TID,
		Method:    MethodCommitChange,
		Exception: true,
		Return:    invalidProtocolChange(nil),
	})

	waitHandshake(t, done)

	if c.CurrentContextMode() {
		t.Fatal("CurrentContext mode on after InvalidProtocolChangeException")
	}
}

// The peer wins the comparison: it answers 0 to our requestChange, sends its own
// requestChange, then commits. We must reply 1 and accept its commit.
func TestHandshakePeerCommits(t *testing.T) {
	c, p := pipePair(t)
	done := handshakeAsync(c)

	ours := p.nextRequest(t)

	random, ok := ours.Args[0].(int32)
	if !ok {
		t.Fatalf("requestChange argument = %T, want int32", ours.Args[0])
	}

	if random == int32(^uint32(0)>>1) {
		t.Skip("client drew the maximum int32; peer cannot outrank it")
	}

	p.request(t, &Request{
		TID: ProtocolPropertiesTID, OID: ProtocolPropertiesOID, Iface: TypeXProtocolProps,
		Method: MethodRequestChange, Args: []any{random + 1},
	})

	ourReply := p.next(t)
	if r, ok := ourReply.(*incomingReply); !ok || r.Return != int32(1) {
		t.Fatalf("our requestChange reply = %#v, want long 1", ourReply)
	}

	p.reply(t, &Reply{TID: ours.TID, Method: MethodRequestChange, Return: int32(0)})

	p.request(t, &Request{
		TID: ProtocolPropertiesTID, OID: ProtocolPropertiesOID, Iface: TypeXProtocolProps,
		Method: MethodCommitChange,
		Args:   []any{[]any{&unotype.Struct{Type: TypeProtocolProperty, Values: []any{CurrentContextProperty, unotype.Any{Type: unotype.TypeVoid}}}}},
	})

	commitReply := p.next(t)
	if r, ok := commitReply.(*incomingReply); !ok || r.Exception {
		t.Fatalf("our commitChange reply = %#v, want success", commitReply)
	}

	p.setCurrentContext()

	waitHandshake(t, done)

	if !c.CurrentContextMode() {
		t.Fatal("CurrentContext mode off after the peer committed it")
	}
}

// Equal random numbers force both sides to draw again.
func TestHandshakeEqualRandomRetries(t *testing.T) {
	c, p := pipePair(t)
	done := handshakeAsync(c)

	ours := p.nextRequest(t)

	random, ok := ours.Args[0].(int32)
	if !ok {
		t.Fatalf("requestChange argument = %T, want int32", ours.Args[0])
	}

	p.request(t, &Request{
		TID: ProtocolPropertiesTID, OID: ProtocolPropertiesOID, Iface: TypeXProtocolProps,
		Method: MethodRequestChange, Args: []any{random},
	})

	msg := p.next(t)

	r, ok := msg.(*incomingReply)
	if !ok {
		t.Fatalf("message = %T, want *incomingReply", msg)
	}

	if r.Return != int32(-1) {
		t.Fatalf("reply to equal random = %#v, want -1", r)
	}

	p.reply(t, &Reply{TID: ours.TID, Method: MethodRequestChange, Return: int32(-1)})

	retry := p.nextRequest(t)
	if retry.FunctionID != FuncRequestChange {
		t.Fatalf("after a tie = %+v, want a fresh requestChange", retry)
	}

	p.reply(t, &Reply{TID: retry.TID, Method: MethodRequestChange, Return: int32(1)})

	commit := p.nextRequest(t)
	p.reply(t, &Reply{TID: commit.TID, Method: MethodCommitChange})

	waitHandshake(t, done)
}

// A peer that predates protocol properties answers RuntimeException; the bridge
// must fall back to no CurrentContext instead of failing (bridge.cxx:634-648).
func TestHandshakeLegacyPeer(t *testing.T) {
	c, p := pipePair(t)
	done := handshakeAsync(c)

	req := p.nextRequest(t)
	p.reply(t, &Reply{
		TID: req.TID, Method: MethodRequestChange, Exception: true,
		Return: unotype.Any{Type: unotype.TypeRuntimeException, Value: &unotype.Struct{
			Type: unotype.TypeRuntimeException, Values: []any{"unsupported", unotype.Interface{}},
		}},
	})

	waitHandshake(t, done)

	if c.CurrentContextMode() {
		t.Fatal("CurrentContext mode on for a legacy peer")
	}
}

func TestCallRoundTrip(t *testing.T) {
	c, p := negotiatedPair(t)
	want := unotype.Any{Type: unotype.TypeXInterface, Value: unotype.Interface{OID: "remote-1", Type: unotype.TypeXInterface}}

	type result struct {
		ret any
		err error
	}

	ch := make(chan result, 1)

	go func() {
		ret, _, err := c.Call(context.Background(), "oid-1", unotype.TypeXInterface, unotype.MethodQueryInterface, []any{unotype.TypeXInterface})
		ch <- result{ret, err}
	}()

	req := p.nextRequest(t)
	if req.OID != "oid-1" || req.FunctionID != unotype.FuncQueryInterface {
		t.Fatalf("request = %+v", req)
	}

	if req.Args[0] != unotype.TypeXInterface {
		t.Fatalf("argument = %#v, want XInterface type", req.Args[0])
	}

	p.reply(t, &Reply{TID: req.TID, Method: unotype.MethodQueryInterface, Return: want})

	got := waitValue(t, ch, "Call")
	if got.err != nil {
		t.Fatalf("Call: %v", got.err)
	}

	if got.ret != want {
		t.Fatalf("return = %#v, want %#v", got.ret, want)
	}
}

func TestCallRemoteException(t *testing.T) {
	c, p := negotiatedPair(t)
	ch := make(chan error, 1)

	go func() {
		_, _, err := c.Call(context.Background(), "oid-1", unotype.TypeXInterface, unotype.MethodQueryInterface, []any{unotype.TypeXInterface})
		ch <- err
	}()

	req := p.nextRequest(t)
	p.reply(t, &Reply{
		TID: req.TID, Method: unotype.MethodQueryInterface, Exception: true,
		Return: unotype.Any{Type: unotype.TypeRuntimeException, Value: &unotype.Struct{
			Type: unotype.TypeRuntimeException, Values: []any{"no such object", unotype.Interface{}},
		}},
	})

	err := waitValue(t, ch, "Call")

	re, ok := errors.AsType[*RemoteError](err)
	if !ok {
		t.Fatalf("error = %v, want *RemoteError", err)
	}

	if re.Type != unotype.TypeRuntimeException || re.Message != "no such object" {
		t.Fatalf("RemoteError = %+v", re)
	}
}

func TestCallContextCancel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, p := negotiatedPair(t)
		ctx, cancel := context.WithCancel(context.Background())
		ch := make(chan error, 1)

		go func() {
			_, _, err := c.Call(ctx, "oid-1", unotype.TypeXInterface, unotype.MethodQueryInterface, []any{unotype.TypeXInterface})
			ch <- err
		}()

		req := p.nextRequest(t)

		cancel()

		err := waitValue(t, ch, "cancelled Call")
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("error = %v, want context.Canceled", err)
		}

		// A late reply must still be decodable and then dropped, not kill the
		// connection or be mistaken for a new call's answer. Writing to the peer
		// pipe only hands off the bytes; the reader processes them asynchronously,
		// so wait for the wait tables to settle before asserting.
		p.reply(t, &Reply{TID: req.TID, Method: unotype.MethodQueryInterface, Return: unotype.Any{Type: unotype.TypeVoid}})

		synctest.Wait()

		if err := c.TerminalError(); err != nil {
			t.Fatalf("late reply killed the connection: %v", err)
		}

		c.mu.Lock()
		waiters := len(c.waiters)
		expired := len(c.expired)
		c.mu.Unlock()

		if waiters != 0 {
			t.Fatalf("waiters = %d after a late reply, want 0", waiters)
		}

		if expired != 0 {
			t.Fatalf("expired = %d after a late reply, want 0", expired)
		}

		// The connection must still serve new calls.
		ch2 := make(chan error, 1)

		go func() {
			_, _, err := c.Call(context.Background(), "oid-2", unotype.TypeXInterface, unotype.MethodQueryInterface, []any{unotype.TypeXInterface})
			ch2 <- err
		}()

		req2 := p.nextRequest(t)
		p.reply(t, &Reply{TID: req2.TID, Method: unotype.MethodQueryInterface, Return: unotype.Any{Type: unotype.TypeVoid}})

		if err := <-ch2; err != nil {
			t.Fatalf("Call after a late reply: %v", err)
		}
	})
}

func TestCallBeforeHandshake(t *testing.T) {
	c, _ := pipePair(t)
	if _, _, err := c.Call(context.Background(), "o", unotype.TypeXInterface, unotype.MethodQueryInterface, []any{unotype.TypeXInterface}); err == nil {
		t.Fatal("Call before handshake accepted, want error")
	}
}

func TestConcurrentCalls(t *testing.T) {
	c, p := negotiatedPair(t)

	const n = 16

	var wg sync.WaitGroup

	errs := make(chan error, n)

	for range n {
		wg.Go(func() {
			_, _, err := c.Call(context.Background(), "oid-1", unotype.TypeXInterface, unotype.MethodQueryInterface, []any{unotype.TypeXInterface})
			errs <- err
		})
	}

	for i := range n {
		req := p.nextRequest(t)
		p.reply(t, &Reply{
			TID: req.TID, Method: unotype.MethodQueryInterface,
			Return: unotype.Any{Type: unotype.TypeLong, Value: int32(i)},
		})
	}

	wg.Wait()
	close(errs)

	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent Call: %v", err)
		}
	}
}

func TestReleaseIsOneWay(t *testing.T) {
	c, p := negotiatedPair(t)
	if err := c.Release("oid-1", unotype.TypeXInterface); err != nil {
		t.Fatalf("Release: %v", err)
	}

	req := p.nextRequest(t)
	if req.FunctionID != unotype.FuncRelease || req.OID != "oid-1" {
		t.Fatalf("release request = %+v", req)
	}

	if len(req.Args) != 0 {
		t.Fatalf("release args = %#v, want none", req.Args)
	}
}

func TestReleaseSkipsReturnedLocalReferences(t *testing.T) {
	c, p := negotiatedPair(t)

	oid, err := c.Export(&recordingObject{})
	if err != nil {
		t.Fatal(err)
	}

	if err := c.Release(oid, unotype.TypeXInterface); err != nil {
		t.Fatal(err)
	}

	c.Unexport(oid)

	if err := c.Release(oid, unotype.TypeXInterface); err != nil {
		t.Fatal(err)
	}

	// Outbound frames are FIFO. The next release must be for the peer's object.
	if err := c.Release("remote", unotype.TypeXInterface); err != nil {
		t.Fatal(err)
	}

	if req := p.nextRequest(t); req.FunctionID != unotype.FuncRelease || req.OID != "remote" {
		t.Fatalf("unexpected release on the wire: %+v", req)
	}

	if err := c.Close(); err != nil {
		t.Fatal(err)
	}

	if err := c.Release(oid, unotype.TypeXInterface); !errors.Is(err, ErrClosed) {
		t.Fatalf("Release after Close = %v, want ErrClosed", err)
	}

	if err := new(Conn).Release(oid, unotype.TypeXInterface); err == nil {
		t.Fatal("Release before handshake succeeded")
	}
}

func TestPeerCloseFailsPendingCall(t *testing.T) {
	c, p := negotiatedPair(t)
	ch := make(chan error, 1)

	go func() {
		_, _, err := c.Call(context.Background(), "oid-1", unotype.TypeXInterface, unotype.MethodQueryInterface, []any{unotype.TypeXInterface})
		ch <- err
	}()

	p.nextRequest(t)
	_ = p.nc.Close()

	err := waitValue(t, ch, "Call")
	if err == nil {
		t.Fatal("Call survived a peer disconnect")
	}

	if errors.Is(err, ErrProtocol) {
		t.Fatalf("peer close error = %v, must not be marked protocol", err)
	}

	if _, _, err := c.Call(context.Background(), "o", unotype.TypeXInterface, unotype.MethodQueryInterface, []any{unotype.TypeXInterface}); err == nil {
		t.Fatal("Call on a dead connection accepted, want error")
	}
}

// TestCallMalformedReplyMarkedProtocol sends a syntactically framed reply whose
// any carries an unregistered type name. The decode failure must surface from
// Conn.Call as ErrProtocol (not ErrClosed), matching the Session.resolveInitial
// path that calls Conn.Call directly.
func TestCallMalformedReplyMarkedProtocol(t *testing.T) {
	c, p := negotiatedPair(t)
	ch := make(chan error, 1)

	go func() {
		_, _, err := c.Call(context.Background(), "oid-1", unotype.TypeXInterface, unotype.MethodQueryInterface, []any{unotype.TypeXInterface})
		ch <- err
	}()

	req := p.nextRequest(t)

	unknown := &unotype.Type{Class: unotype.ClassInterface, Name: "com.example.UnregisteredType"}

	w := newWriter()
	if err := w.writeReply(&Reply{
		TID:    req.TID,
		Method: unotype.MethodQueryInterface,
		Return: unotype.Any{Type: unknown, Value: unotype.Interface{}},
	}); err != nil {
		t.Fatalf("writeReply: %v", err)
	}

	f, err := frame(w.enc.buf)
	if err != nil {
		t.Fatalf("frame: %v", err)
	}

	if _, writeErr := p.nc.Write(f.data); writeErr != nil {
		t.Fatalf("write malformed reply: %v", writeErr)
	}

	f.release()

	err = waitValue(t, ch, "Call")
	if err == nil {
		t.Fatal("Call succeeded on a malformed reply")
	}

	if !errors.Is(err, ErrProtocol) {
		t.Fatalf("error = %v, want ErrProtocol in chain", err)
	}

	if errors.Is(err, ErrClosed) {
		t.Fatalf("error = %v, must not be ErrClosed", err)
	}

	if !strings.Contains(err.Error(), "unknown type") {
		t.Fatalf("error = %v, want original decode error text preserved", err)
	}
}

// TestTruncatedBlockNotMarkedProtocol closes the peer after a partial block
// header: a truncated frame is a connection error, not a protocol violation.
func TestTruncatedBlockNotMarkedProtocol(t *testing.T) {
	c, p := negotiatedPair(t)
	ch := make(chan error, 1)

	go func() {
		_, _, err := c.Call(context.Background(), "oid-1", unotype.TypeXInterface, unotype.MethodQueryInterface, []any{unotype.TypeXInterface})
		ch <- err
	}()

	p.nextRequest(t)

	if _, err := p.nc.Write([]byte{0, 0, 0}); err != nil {
		t.Fatalf("write partial header: %v", err)
	}

	_ = p.nc.Close()

	err := waitValue(t, ch, "Call")
	if err == nil {
		t.Fatal("Call succeeded on a truncated frame")
	}

	if errors.Is(err, ErrProtocol) {
		t.Fatalf("error = %v, truncated frame must not be ErrProtocol", err)
	}

	if !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("error = %v, want io.ErrUnexpectedEOF in chain", err)
	}
}

func TestCloseIsIdempotent(t *testing.T) {
	c, _ := pipePair(t)
	if err := c.Close(); err != nil {
		t.Fatalf("first Close: %v", err)
	}

	if err := c.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}

	if _, _, err := c.Call(context.Background(), "o", unotype.TypeXInterface, unotype.MethodQueryInterface, []any{unotype.TypeXInterface}); !errors.Is(err, ErrClosed) {
		t.Fatalf("error = %v, want ErrClosed", err)
	}
}

func TestHandshakeTwiceRejected(t *testing.T) {
	c, _ := negotiatedPair(t)
	if err := c.Handshake(context.Background()); err == nil {
		t.Fatal("second Handshake accepted, want error")
	}
}

func TestZeroMessageCountRejected(t *testing.T) {
	client, server := net.Pipe()

	c := NewConn(client, NewRegistry())
	defer func() { _ = c.Close() }()
	defer func() { _ = server.Close() }()

	var hdr [8]byte // size 0, count 0

	go func() { _, _ = server.Write(hdr[:]) }()

	waitValue(t, c.done, "zero-count block to terminate the connection")

	err := c.failure()
	if err == nil || errors.Is(err, ErrClosed) || !errors.Is(err, ErrProtocol) {
		t.Fatalf("error = %v, want a protocol error carrying ErrProtocol", err)
	}
}

func TestOversizedBlockRejected(t *testing.T) {
	client, server := net.Pipe()

	c := NewConn(client, NewRegistry())
	defer func() { _ = c.Close() }()
	defer func() { _ = server.Close() }()

	var hdr [8]byte
	binary.BigEndian.PutUint32(hdr[0:4], maxBlockSize+1)
	binary.BigEndian.PutUint32(hdr[4:8], 1)

	go func() { _, _ = server.Write(hdr[:]) }()

	waitValue(t, c.done, "oversized block to terminate the connection")

	err := c.failure()
	if err == nil || errors.Is(err, ErrClosed) || !errors.Is(err, ErrProtocol) {
		t.Fatalf("error = %v, want a protocol error carrying ErrProtocol", err)
	}
}

func TestCloseDrainsQueuedFrames(t *testing.T) {
	client, server := net.Pipe()
	defer func() { _ = server.Close() }()

	f1, err := frame([]byte("queued-a"))
	if err != nil {
		t.Fatalf("frame a: %v", err)
	}

	f2, err := frame([]byte("queued-b"))
	if err != nil {
		t.Fatalf("frame b: %v", err)
	}

	c := &Conn{
		nc:       client,
		pending:  map[string]*Request{},
		waiters:  map[string]chan *incomingReply{},
		expired:  map[string]time.Time{},
		exported: map[string]ExportedObject{},
		queue:    []*frameBuf{f1, f2},
	}
	c.outCond = sync.NewCond(&c.mu)

	if err := c.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	if len(c.queue) != 0 {
		t.Fatalf("queue len = %d after Close, want 0 (frames leaked to the pool)", len(c.queue))
	}
}

func TestWriteLoopRejectsShortWrite(t *testing.T) {
	nc := &shortWriteConn{closed: make(chan struct{})}
	c := NewConn(nc, NewRegistry())

	frameBuf, err := frame([]byte("short-write"))
	if err != nil {
		t.Fatalf("frame: %v", err)
	}

	c.mu.Lock()
	c.queue = append(c.queue, frameBuf)
	c.outCond.Signal()
	c.mu.Unlock()

	select {
	case <-c.done:
	case <-time.After(testWaitTimeout):
		t.Fatal("short write did not terminate the connection")
	}

	if err := c.failure(); !errors.Is(err, io.ErrShortWrite) {
		t.Fatalf("connection failure = %v, want io.ErrShortWrite", err)
	}
}

type shortWriteConn struct {
	closed chan struct{}
	once   sync.Once
}

func (c *shortWriteConn) Read([]byte) (int, error) {
	<-c.closed
	return 0, net.ErrClosed
}

func (*shortWriteConn) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	return len(p) / 2, nil
}

func (c *shortWriteConn) Close() error {
	c.once.Do(func() { close(c.closed) })
	return nil
}

func (*shortWriteConn) LocalAddr() net.Addr              { return shortWriteAddr("local") }
func (*shortWriteConn) RemoteAddr() net.Addr             { return shortWriteAddr("remote") }
func (*shortWriteConn) SetDeadline(time.Time) error      { return nil }
func (*shortWriteConn) SetReadDeadline(time.Time) error  { return nil }
func (*shortWriteConn) SetWriteDeadline(time.Time) error { return nil }

type shortWriteAddr string

func (shortWriteAddr) Network() string  { return "short-write" }
func (a shortWriteAddr) String() string { return string(a) }

// The expiry sweeper must reclaim timed-out pending calls even when the peer
// is silent and no further Call triggers the on-demand sweep. This is the idle
// connection case that leaves entries stranded without a background ticker.
func TestBackgroundSweepWithoutCall(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		client, server := net.Pipe()
		defer func() { _ = server.Close() }()

		c := newConn(client, NewRegistry(), 2*time.Millisecond)
		defer func() { _ = c.Close() }()

		const tid = "expired-tid"

		c.mu.Lock()
		c.pending[tid] = &Request{TID: tid}
		c.expired[tid] = time.Now().Add(-time.Second)
		c.mu.Unlock()

		// Advance the virtual clock past a sweep tick, then let the sweeper
		// finish and block again before asserting (no real-time polling).
		time.Sleep(3 * time.Millisecond)
		synctest.Wait()

		c.mu.Lock()
		_, inPending := c.pending[tid]
		_, inExpired := c.expired[tid]
		c.mu.Unlock()

		if inPending || inExpired {
			t.Fatal("background sweeper did not remove an expired pending entry")
		}
	})
}

// Close must stop the sweeper before returning (via sweepStop + sweepWG), so no
// goroutine is left behind. A freshly aged entry planted after Close must stay
// put: if the goroutine were still alive it would reclaim it on its next tick.
func TestCloseStopsBackgroundSweeper(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		client, server := net.Pipe()
		defer func() { _ = server.Close() }()

		const interval = 2 * time.Millisecond

		c := newConn(client, NewRegistry(), interval)

		if err := c.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}

		if err := c.Close(); err != nil {
			t.Fatalf("second Close: %v", err)
		}

		const tid = "post-close-tid"

		c.mu.Lock()
		c.pending[tid] = &Request{TID: tid}
		c.expired[tid] = time.Now().Add(-time.Second)
		c.mu.Unlock()

		// Even if the virtual clock advances past several ticks, a stopped
		// sweeper must leave the freshly aged entry untouched.
		time.Sleep(10 * interval)
		synctest.Wait()

		c.mu.Lock()
		_, inPending := c.pending[tid]
		c.mu.Unlock()

		if !inPending {
			t.Fatal("sweeper still running after Close")
		}
	})
}

func TestRemoteErrorString(t *testing.T) {
	typ := &unotype.Type{Class: unotype.ClassException, Name: "com.sun.star.io.IOException"}

	if got := (&RemoteError{Type: typ}).Error(); got != "urp: remote com.sun.star.io.IOException" {
		t.Fatalf("Error() = %q", got)
	}

	if got := (&RemoteError{Type: typ, Message: "disk full"}).Error(); got != "urp: remote com.sun.star.io.IOException: disk full" {
		t.Fatalf("Error() = %q", got)
	}
}

func TestReplyFailedCounter(t *testing.T) {
	client, server := net.Pipe()
	defer func() { _ = server.Close() }()

	c := NewConn(client, NewRegistry())
	defer func() { _ = c.Close() }()

	if got := c.ReplyFailed(); got != 0 {
		t.Fatalf("ReplyFailed = %d, want 0", got)
	}

	c.replyFailed.Add(2)

	if got := c.ReplyFailed(); got != 2 {
		t.Fatalf("ReplyFailed = %d, want 2", got)
	}
}

func TestDialConnHandshake(t *testing.T) {
	client, server := net.Pipe()

	t.Cleanup(func() { _ = server.Close() })

	p := newFakePeer(server)

	type dialResult struct {
		c   *Conn
		err error
	}

	dial := make(chan dialResult, 1)

	go func() {
		c, err := DialConn(context.Background(), client, NewRegistry())
		dial <- dialResult{c: c, err: err}
	}()

	// Serve the peer side on the test goroutine: fakePeer helpers call t.Fatal,
	// which must not run from another goroutine.
	req := p.nextRequest(t)
	p.reply(t, &Reply{TID: req.TID, Method: MethodRequestChange, Return: int32(1)})

	commit := p.nextRequest(t)
	p.reply(t, &Reply{TID: commit.TID, Method: MethodCommitChange})

	got := waitValue(t, dial, "DialConn")
	if got.err != nil {
		t.Fatalf("DialConn: %v", got.err)
	}

	t.Cleanup(func() { _ = got.c.Close() })
	p.setCurrentContext()
}

func TestDialConnHandshakeFailure(t *testing.T) {
	client, server := net.Pipe()
	_ = server.Close()

	if _, err := DialConn(context.Background(), client, NewRegistry()); err == nil {
		t.Fatal("DialConn accepted a closed connection")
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

// M2: the initial dial must fail within a bounded time and must respect the
// caller's context.

func TestDialFailsWithinTimeout(t *testing.T) {
	addr := silentAcceptor(t)

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()

	done := make(chan error, 1)

	go func() {
		_, err := dial(ctx, addr, NewRegistry(), time.Second)
		done <- err
	}()

	select {
	case err := <-done:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("dial err = %v, want context.DeadlineExceeded", err)
		}
	case <-time.After(6 * time.Second):
		err := <-done
		t.Fatalf("dial did not fail within the timeout (eventual error: %v)", err)
	}
}

func TestDialRespectsContext(t *testing.T) {
	addr := silentAcceptor(t)

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()

	start := time.Now()

	_, err := Dial(ctx, addr, NewRegistry())
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("dial err = %v, want context.DeadlineExceeded", err)
	}

	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("dial took %v, want it to respect the context deadline", elapsed)
	}
}

func TestDialLocalAcceptor(t *testing.T) {
	checkLoopbackAccess(t)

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
		if dialErr != nil {
			_ = ln.Close()
		}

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

func TestCanceledContextRejectedBeforeEnqueue(t *testing.T) {
	canceled, cancel := context.WithCancel(context.Background())
	cancel()

	c1, _ := pipePair(t)
	if err := c1.Handshake(canceled); !errors.Is(err, context.Canceled) {
		t.Fatalf("Handshake(canceled) = %v, want context.Canceled", err)
	}

	c1.mu.Lock()
	started := c1.hs.started
	qLen := len(c1.queue)
	c1.mu.Unlock()

	if started || qLen != 0 {
		t.Fatalf("Handshake(canceled) mutated state: started=%v queue=%d", started, qLen)
	}

	c2, _ := negotiatedPair(t)
	if _, _, err := c2.Call(canceled, "oid-1", unotype.TypeXInterface, unotype.MethodQueryInterface, []any{unotype.TypeXInterface}); !errors.Is(err, context.Canceled) {
		t.Fatalf("Call(canceled) = %v, want context.Canceled", err)
	}

	c2.mu.Lock()
	pendingLen := len(c2.pending)
	expiredLen := len(c2.expired)
	c2.mu.Unlock()

	if pendingLen != 0 || expiredLen != 0 {
		t.Fatalf("Call(canceled) leaked pending=%d expired=%d", pendingLen, expiredLen)
	}
}

func TestSendReplyWithRetryFailsFastOnClose(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		client, server := net.Pipe()
		defer func() { _ = server.Close() }()

		c := &Conn{
			nc:       client,
			w:        newWriter(),
			pending:  map[string]*Request{},
			waiters:  map[string]chan *incomingReply{},
			expired:  map[string]time.Time{},
			exported: map[string]ExportedObject{},
			done:     make(chan struct{}),
			queue:    make([]*frameBuf, maxQueueLen),
		}
		c.outCond = sync.NewCond(&c.mu)

		errCh := make(chan error, 1)
		go func() {
			errCh <- c.sendReplyWithRetry(&Reply{
				TID:    "tid-retry",
				Method: MethodRequestChange,
				Return: int32(1),
			})
		}()

		// Wait until attempt 0 hits ErrQueueFull and attempt 1 blocks on the retry timer.
		synctest.Wait()

		// Simulate connection shutdown: Close + close(done) wakes the select immediately
		// without waiting out replyRetryLimit * replyRetryInterval.
		_ = c.Close()
		close(c.done)
		synctest.Wait()

		select {
		case err := <-errCh:
			if !errors.Is(err, ErrClosed) {
				t.Fatalf("sendReplyWithRetry = %v, want ErrClosed", err)
			}
		default:
			t.Fatal("sendReplyWithRetry did not unblock immediately when connection closed")
		}
	})
}

func checkLoopbackAccess(t *testing.T) {
	t.Helper()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skipf("skipping: loopback listen unavailable in sandbox: %v", err)
	}

	defer func() { _ = ln.Close() }()

	done := make(chan error, 1)

	go func() {
		conn, dialErr := net.DialTimeout("tcp", ln.Addr().String(), 100*time.Millisecond)
		if dialErr == nil {
			_ = conn.Close()
		}

		done <- dialErr
	}()

	select {
	case dialErr := <-done:
		if dialErr != nil {
			t.Skipf("skipping: loopback dial unavailable in sandbox: %v", dialErr)
		}
	case <-time.After(200 * time.Millisecond):
		t.Skip("skipping: loopback dial timed out in sandbox")
	}
}

func newFakePeer(nc net.Conn) *fakePeer {
	return newFakePeerWithRegistry(nc, testRegistry())
}

func newFakePeerWithRegistry(nc net.Conn, reg *unotype.Registry) *fakePeer {
	p := &fakePeer{
		nc:       nc,
		w:        newWriter(),
		pending:  make(map[string]*Request),
		rd:       newReader(reg),
		incoming: make(chan any, 32),
		failed:   make(chan error, 1),
	}
	go p.loop()

	return p
}

// pipePair returns a negotiated-ready client and its peer.
func pipePair(t *testing.T) (*Conn, *fakePeer) {
	t.Helper()

	client, server := net.Pipe()
	p := newFakePeer(server)
	c := NewConn(client, NewRegistry())

	t.Cleanup(func() {
		_ = c.Close()
		_ = server.Close()
	})

	return c, p
}

func handshakeAsync(c *Conn) <-chan error {
	done := make(chan error, 1)
	go func() { done <- c.Handshake(context.Background()) }()

	return done
}

func waitHandshake(tb testing.TB, done <-chan error) {
	tb.Helper()

	if err := waitValue(tb, done, "handshake"); err != nil {
		tb.Fatalf("handshake: %v", err)
	}
}

func negotiatedPair(t *testing.T) (*Conn, *fakePeer) {
	t.Helper()

	c, p := pipePair(t)
	done := handshakeAsync(c)
	req := p.nextRequest(t)
	p.reply(t, &Reply{TID: req.TID, Method: MethodRequestChange, Return: int32(1)})

	commit := p.nextRequest(t)
	p.reply(t, &Reply{TID: commit.TID, Method: MethodCommitChange})
	waitHandshake(t, done)
	p.setCurrentContext()

	return c, p
}

// waitValue waits for one value from ch or fails the test after testWaitTimeout.
func waitValue[T any](tb testing.TB, ch <-chan T, what string) T {
	tb.Helper()

	select {
	case v := <-ch:
		return v
	case <-time.After(testWaitTimeout):
		tb.Fatalf("timed out waiting for %s", what)
	}

	var zero T
	return zero
}

// silentAcceptor returns a loopback address that accepts one connection and
// never answers the URP handshake, so a dial against it fails when its context
// ends instead of depending on an unreachable network address.
func silentAcceptor(t *testing.T) string {
	t.Helper()

	checkLoopbackAccess(t)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}

	release := make(chan struct{})

	t.Cleanup(func() {
		close(release)

		_ = ln.Close()
	})

	go func() {
		nc, err := ln.Accept()
		if err != nil {
			return
		}

		<-release

		_ = nc.Close()
	}()

	return ln.Addr().String()
}
