// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package urp

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"time"
)

// ErrClosed reports that the connection is no longer usable.
var ErrClosed = errors.New("urp: connection closed")

// ErrQueueFull reports that the outbound queue is full because the peer is not
// draining it. The connection stays usable; retry once the queue drains.
var ErrQueueFull = errors.New("urp: write queue full")

// maxBlockSize caps one block body. The wire format allows up to 2^32-1 bytes;
// a client that loads documents through URLs never needs more than this.
const maxBlockSize = 64 << 20

// maxQueueLen bounds the outbound queue so a stalled peer cannot let Release
// floods grow memory without bound; callers get ErrQueueFull instead.
const maxQueueLen = 1024

// pendingReplyTTL bounds how long a timed-out call keeps its pending entry so
// a late reply can still be decoded. After it, the entry is swept and a late
// reply becomes a protocol error: a peer that never answers must not grow the
// pending table forever.
const pendingReplyTTL = 30 * time.Second

// dialTimeout bounds the initial TCP connect. Loopback and LAN acceptors
// answer in milliseconds; the worker layer may impose a shorter deadline.
// A variable so tests can shorten it.
var dialTimeout = 10 * time.Second

// Conn is a URP connection to a LibreOffice bridge.
//
// One mutex guards the writer, its caches and the request tables. Encoding and
// queueing happen under it; the socket write itself runs in writeLoop with the
// mutex released, so the read loop can never be blocked behind a pending write
// (the same split as binaryurp's Writer thread).
type Conn struct {
	nc net.Conn

	mu      sync.Mutex
	w       *writer
	pending map[string]*Request
	waiters map[string]chan *incomingReply
	expired map[string]time.Time
	hs      handshake
	closed  bool
	err     error
	queue   [][]byte
	outCond *sync.Cond

	rd   *reader
	done chan struct{}
}

// NewConn starts serving an established connection. Call Handshake before Call.
func NewConn(nc net.Conn, reg *Registry) *Conn {
	c := &Conn{
		nc:      nc,
		w:       newWriter(),
		pending: make(map[string]*Request),
		waiters: make(map[string]chan *incomingReply),
		expired: make(map[string]time.Time),
		rd:      newReader(reg),
		done:    make(chan struct{}),
	}

	c.outCond = sync.NewCond(&c.mu)
	go c.readLoop()
	go c.writeLoop()
	return c
}

// Dial connects to a LibreOffice acceptor and completes protocol negotiation.
func Dial(ctx context.Context, addr string, reg *Registry) (*Conn, error) {
	d := net.Dialer{Timeout: dialTimeout}

	nc, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("urp: dial %s: %w", addr, err)
	}

	c := NewConn(nc, reg)
	if err := c.Handshake(ctx); err != nil {
		_ = c.Close()
		return nil, err
	}
	return c, nil
}

// DialConn completes protocol negotiation over an already-established
// connection (design.md §5.1: the bridge only consumes a net.Conn). Ownership
// of nc transfers to the returned Conn immediately; on failure nc is already
// closed, so the caller must not close it again.
func DialConn(ctx context.Context, nc net.Conn, reg *Registry) (*Conn, error) {
	c := NewConn(nc, reg)
	if err := c.Handshake(ctx); err != nil {
		_ = c.Close()
		return nil, err
	}
	return c, nil
}

// Handshake negotiates protocol properties (bridge.cxx:619-809). It must be
// called once, before any Call.
func (c *Conn) Handshake(ctx context.Context) error {
	c.mu.Lock()
	if c.err != nil {
		err := c.err
		c.mu.Unlock()
		return err
	}

	err := c.hs.start(c)
	done := c.hs.done
	c.mu.Unlock()

	if err != nil {
		return err
	}

	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-c.done:
		return c.failure()
	}
}

// Call invokes a remote method and waits for its reply. The returned values are
// the method return value followed by its out arguments.
func (c *Conn) Call(ctx context.Context, oid string, iface *Type, m *Method, args []any) (any, []any, error) {
	tid := rand.Text()
	req := &Request{TID: tid, OID: oid, Iface: iface, Method: m, Args: args}
	ch := make(chan *incomingReply, 1)

	c.mu.Lock()
	if c.err != nil {
		err := c.err
		c.mu.Unlock()
		return nil, nil, err
	}

	if !c.hs.finished {
		c.mu.Unlock()
		return nil, nil, errors.New("urp: call before handshake completed")
	}

	c.sweepExpiredLocked()

	if err := c.sendRequest(req); err != nil {
		c.mu.Unlock()
		return nil, nil, err
	}

	c.pending[tid] = req
	c.waiters[tid] = ch
	c.mu.Unlock()

	select {
	case r := <-ch:
		return replyResult(r)
	case <-ctx.Done():
		// Keep the pending entry: a late reply still needs the method signature
		// to be decoded, and is dropped once it arrives. The TTL sweep bounds
		// retention when the peer never answers.
		c.mu.Lock()
		delete(c.waiters, tid)

		if _, ok := c.pending[tid]; ok {
			c.expired[tid] = time.Now().Add(pendingReplyTTL)
		}
		c.mu.Unlock()
		return nil, nil, ctx.Err()
	case <-c.done:
		return nil, nil, c.failure()
	}
}

// Release drops one reference to a remote object. It is asynchronous: URP
// release is oneway and has no reply.
func (c *Conn) Release(oid string, iface *Type) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.err != nil {
		return c.err
	}

	if !c.hs.finished {
		return errors.New("urp: release before handshake completed")
	}
	return c.sendRequest(&Request{
		TID:    rand.Text(),
		OID:    oid,
		Iface:  iface,
		Method: MethodRelease,
	})
}

// Close shuts the connection down. It is safe to call more than once.
func (c *Conn) Close() error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}

	c.closed = true
	if c.err == nil {
		c.err = ErrClosed
	}

	clear(c.pending)
	clear(c.expired)
	clear(c.waiters)

	c.outCond.Broadcast()
	c.mu.Unlock()
	return c.nc.Close()
}

// CurrentContextMode reports whether the peer agreed to the CurrentContext
// protocol property.
func (c *Conn) CurrentContextMode() bool {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.w.currentContextOn
}

func (c *Conn) failure() error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.err != nil {
		return c.err
	}
	return ErrClosed
}

func (c *Conn) readLoop() {
	err := c.readBlocks()
	c.mu.Lock()
	if c.err == nil {
		c.err = err
	}

	c.outCond.Broadcast()
	c.mu.Unlock()
	_ = c.Close()
	close(c.done)
}

// writeLoop drains the outbound queue. The socket write runs without the mutex
// so a slow peer cannot stall decoding or other callers.
func (c *Conn) writeLoop() {
	for {
		c.mu.Lock()
		for len(c.queue) == 0 && c.err == nil {
			c.outCond.Wait()
		}

		if c.err != nil {
			c.mu.Unlock()
			return
		}

		body := c.queue[0]
		c.queue = c.queue[1:]
		c.mu.Unlock()

		if _, err := c.nc.Write(body); err != nil {
			c.mu.Lock()
			if c.err == nil {
				c.err = fmt.Errorf("urp: write message: %w", err)
			}

			c.outCond.Broadcast()
			c.mu.Unlock()
			_ = c.Close()
			return
		}
	}
}

func (c *Conn) readBlocks() error {
	var hdr [8]byte
	for {
		if _, err := io.ReadFull(c.nc, hdr[:]); err != nil {
			if errors.Is(err, io.EOF) {
				return ErrClosed
			}
			return fmt.Errorf("urp: read block header: %w", err)
		}

		size := binary.BigEndian.Uint32(hdr[0:4])

		count := binary.BigEndian.Uint32(hdr[4:8])
		if count == 0 {
			return errors.New("urp: block with zero message count")
		}

		if size > maxBlockSize {
			return fmt.Errorf("urp: block size %d exceeds %d", size, maxBlockSize)
		}

		body := make([]byte, size)
		if _, err := io.ReadFull(c.nc, body); err != nil {
			return fmt.Errorf("urp: read block body: %w", err)
		}

		if err := c.handleBlock(body, count); err != nil {
			return err
		}
	}
}

func (c *Conn) handleBlock(body []byte, count uint32) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.rd.startBlock(body)

	for range count {
		msg, err := c.rd.readMessage(c.pending, c.w.currentContextOn)
		if err != nil {
			return err
		}

		switch m := msg.(type) {
		case *incomingReply:
			if m.TID == ProtocolPropertiesTID {
				if err := c.hs.handleReply(c, m); err != nil {
					return err
				}
			} else {
				c.deliver(m)
			}
		case *incomingRequest:
			if err := c.serve(m); err != nil {
				return err
			}
		}
	}
	return c.rd.dec.done()
}

func (c *Conn) deliver(r *incomingReply) {
	delete(c.expired, r.TID)

	ch, ok := c.waiters[r.TID]
	if !ok {
		return
	}

	delete(c.waiters, r.TID)

	ch <- r
}

// serve answers the peer's own requests. The Go client exports no UNO object,
// so only protocol negotiation is meaningful; release is accepted and ignored
// (reader.cxx:321-322).
func (c *Conn) serve(req *incomingRequest) error {
	if req.OID == ProtocolPropertiesOID && req.Iface.Name == TypeXProtocolProps.Name {
		return c.hs.handleRequest(c, req)
	}

	if req.FunctionID == FuncRelease {
		return nil
	}
	return fmt.Errorf("urp: no exported object for OID %q", req.OID)
}

func (c *Conn) sendRequest(req *Request) error {
	// Reject before encoding: a successful encode commits writer cache state,
	// which must only happen for messages that are actually queued. mu is held
	// from here through queueBody, so the check cannot go stale.
	if err := c.queueSpaceLocked(); err != nil {
		return err
	}

	c.w.enc.buf = c.w.enc.buf[:0]
	if err := c.w.writeRequest(req); err != nil {
		return err
	}
	return c.queueBody()
}

func (c *Conn) sendReply(r *Reply) error {
	if err := c.queueSpaceLocked(); err != nil {
		return err
	}

	c.w.enc.buf = c.w.enc.buf[:0]
	if err := c.w.writeReply(r); err != nil {
		return err
	}
	return c.queueBody()
}

// queueSpaceLocked reports whether queueBody would accept a message. Called
// with mu held.
func (c *Conn) queueSpaceLocked() error {
	if c.err != nil {
		return c.err
	}

	if len(c.queue) >= maxQueueLen {
		return ErrQueueFull
	}
	return nil
}

// queueBody hands the encoded message to writeLoop. Called with mu held.
func (c *Conn) queueBody() error {
	if err := c.queueSpaceLocked(); err != nil {
		return err
	}

	c.queue = append(c.queue, frame(c.w.enc.buf))
	c.outCond.Broadcast()
	return nil
}

// sweepExpiredLocked drops timed-out calls whose late-reply grace period has
// passed. Called with mu held.
func (c *Conn) sweepExpiredLocked() {
	now := time.Now()
	for tid, deadline := range c.expired {
		if now.After(deadline) {
			delete(c.pending, tid)
			delete(c.expired, tid)
		}
	}
}

func replyResult(r *incomingReply) (any, []any, error) {
	if r.Exception {
		return nil, nil, remoteException(r.Return)
	}
	return r.Return, r.OutArgs, nil
}

func remoteException(v any) error {
	a, ok := v.(Any)
	if !ok {
		return fmt.Errorf("urp: exception reply carries %T, want any", v)
	}

	e := &RemoteError{Type: a.Type}
	if s, ok := a.Value.(*Struct); ok {
		e.Value = s
		// com.sun.star.uno.Exception.Message is the first member of every
		// exception, including derived ones.
		if len(s.Values) > 0 {
			e.Message, _ = s.Values[0].(string)
		}
	}
	return e
}

// RemoteError is a UNO exception raised by the peer.
type RemoteError struct {
	Type    *Type
	Message string
	Value   *Struct
}

func (e *RemoteError) Error() string {
	if e.Message == "" {
		return "urp: remote " + e.Type.Name
	}
	return "urp: remote " + e.Type.Name + ": " + e.Message
}
