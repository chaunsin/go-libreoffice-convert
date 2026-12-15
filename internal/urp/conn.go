// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

// Package urp implements the UNO Remote Protocol (URP) wire format and session
// used to talk to a running LibreOffice instance. The UNO type system
// vocabulary (type classes, types, values, registry) lives in internal/unotype.
//
// Every encoding rule in this package is derived from the official LibreOffice
// source at references/libreoffice/core, commit
// 34554daa75201720d66f503661ab6a6ea558eb73:
//
//	binaryurp/source/marshal.cxx      value and type encoding
//	binaryurp/source/unmarshal.cxx    value and type decoding
//	binaryurp/source/writer.cxx       request/reply headers, block framing
//	binaryurp/source/reader.cxx       header parsing, message boundaries
//	binaryurp/source/cache.hxx        type/OID/TID cache semantics
//	binaryurp/source/bridge.cxx       protocol property negotiation
//
// The package contains no document conversion logic.
package urp

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/chaunsin/go-libreoffice-convert/internal/unotype"
)

// maxBlockSize caps one block body. The wire format allows up to 2^32-1 bytes;
// a client that loads documents through URLs never needs more than this.
const maxBlockSize = 64 << 20

// maxQueueLen bounds the outbound queue so a stalled peer cannot let Release
// floods grow memory without bound; callers get ErrQueueFull instead.
const maxQueueLen = 1024

// maxInboundQueueLen bounds the per-connection callback queue. Each task
// exports at most one handler and a single load can raise only a handful of
// interaction requests, so 64 leaves ample headroom while a misbehaving peer
// cannot grow memory without bound (SPEC M6a §8.2: distinct from Conn.queue).
const maxInboundQueueLen = 64

// A MUSTREPLY callback must not be dropped just because the peer is briefly
// not draining the outbound queue. replyRetryLimit/Interval bound that retry
// (~40 ms total) before the error is surfaced to the caller (SPEC §5.4).
const (
	replyRetryLimit    = 5
	replyRetryInterval = 10 * time.Millisecond
)

// pendingReplyTTL bounds how long a timed-out call keeps its pending entry so
// a late reply can still be decoded. After it, the entry is swept and a late
// reply becomes a protocol error: a peer that never answers must not grow the
// pending table forever.
const pendingReplyTTL = 30 * time.Second

// pendingSweepInterval bounds how often the background sweeper reclaims
// timed-out pending calls. Half the TTL keeps retention bounded to at most
// 1.5x the TTL even when the connection goes idle and no further Call happens.
const pendingSweepInterval = pendingReplyTTL / 2

// defaultDialTimeout bounds the initial TCP connect. Loopback and LAN acceptors
// answer in milliseconds; the worker layer may impose a shorter deadline.
const defaultDialTimeout = 10 * time.Second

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
	queue   []*frameBuf
	outCond *sync.Cond

	rd   *reader
	done chan struct{}

	// Background expiry sweeper. sweepStop is closed once by Close; sweepWG
	// lets Close wait for the goroutine to exit. sweepInterval is set once by
	// newConn before the goroutine starts (shortened in tests).
	sweepStop     chan struct{}
	sweepWG       sync.WaitGroup
	sweepInterval time.Duration

	// exported holds client objects the peer can call back into, keyed by OID
	// in the client namespace. It is guarded by c.mu together with the writer.
	exported map[string]ExportedObject
	// inbound is the callback task queue drained by dispatchLoop. It is
	// deliberately separate from the outbound queue (SPEC M6a §8.2).
	inbound chan *incomingCallTask
	// inboundDropped counts callbacks dropped because the inbound queue was
	// full; it feeds the M6 observability metrics without taking c.mu.
	inboundDropped atomic.Uint64
	// replyFailed counts replies still unwritable after bounded retry, so a
	// MUSTREPLY drop is observable rather than silent (SPEC §5.4).
	replyFailed atomic.Uint64
}

// NewConn starts serving an established connection. Call Handshake before Call.
func NewConn(nc net.Conn, reg *unotype.Registry) *Conn {
	return newConn(nc, reg, pendingSweepInterval)
}

// Dial connects to a LibreOffice acceptor and completes protocol negotiation.
func Dial(ctx context.Context, addr string, reg *unotype.Registry) (*Conn, error) {
	return dial(ctx, addr, reg, defaultDialTimeout)
}

// DialConn completes protocol negotiation over an already-established
// connection (design.md §5.1: the bridge only consumes a net.Conn). Ownership
// of nc transfers to the returned Conn immediately; on failure nc is already
// closed, so the caller must not close it again.
func DialConn(ctx context.Context, nc net.Conn, reg *unotype.Registry) (*Conn, error) {
	c := NewConn(nc, reg)
	if err := c.Handshake(ctx); err != nil {
		_ = c.Close()
		return nil, err
	}
	return c, nil
}

// InboundDropped reports how many callbacks were dropped because the inbound
// queue was full. It is monotonic and safe to call concurrently.
func (c *Conn) InboundDropped() uint64 { return c.inboundDropped.Load() }

// ReplyFailed reports how many replies could not be written after bounded
// retry. It is monotonic and safe to call concurrently.
func (c *Conn) ReplyFailed() uint64 { return c.replyFailed.Load() }

// SendReplyAsync writes a reply to a previously received callback from an
// arbitrary goroutine. It is the deferred-reply escape hatch for exported
// objects that need to issue their own Call (e.g. getRequest/select) before
// answering: their Handle returns nil immediately (so it never blocks the
// dispatcher nor re-enters Conn.Call), and the reply is written here once the
// strategy completes. TID is supplied by the caller; the method table comes
// from call.Method. Safe to call concurrently. On a closed or failed connection
// it returns the connection error (ErrClosed after Close) and counts one failed
// reply (SPEC §5.4).
func (c *Conn) SendReplyAsync(tid string, m *unotype.Method, ret any, exception bool) error {
	err := c.sendReplyWithRetry(&Reply{TID: tid, Method: m, Return: ret, Exception: exception})
	if err != nil {
		c.replyFailed.Add(1)
	}
	return err
}

// Export registers obj for peer callbacks and returns its OID. The object is
// visible only on this Conn; the OID uses a dedicated namespace so it cannot
// collide with runtime-generated OIDs (SPEC M6a §5.2).
func (c *Conn) Export(obj ExportedObject) (string, error) {
	if obj == nil {
		return "", errors.New("urp: export nil object")
	}

	oid, err := newExportedOID()
	if err != nil {
		return "", err
	}

	c.mu.Lock()
	if c.err != nil {
		err = c.err
	} else {
		c.exported[oid] = obj
	}
	c.mu.Unlock()

	if err != nil {
		return "", err
	}
	return oid, nil
}

// Unexport removes a previously exported object. It is idempotent and must be
// called when a task ends so in-flight callbacks cannot reach a stale object
// after reconnect (SPEC M6a §5.3, R7).
func (c *Conn) Unexport(oid string) {
	c.mu.Lock()
	delete(c.exported, oid)
	c.mu.Unlock()
}

// Handshake negotiates protocol properties (bridge.cxx:619-809). It must be
// called once, before any Call.
func (c *Conn) Handshake(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	c.mu.Lock()
	if c.err != nil {
		err := c.err
		c.mu.Unlock()
		return err
	}

	err := c.hs.start(c)
	done := c.hs.done
	finished := c.hs.finished
	c.mu.Unlock()

	if err != nil {
		return err
	}

	if finished {
		return nil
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
func (c *Conn) Call(ctx context.Context, oid string, iface *unotype.Type, m *unotype.Method, args []any) (any, []any, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}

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
func (c *Conn) Release(oid string, iface *unotype.Type) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.err != nil {
		return c.err
	}

	if !c.hs.finished {
		return errors.New("urp: release before handshake completed")
	}

	// Bridge::registerOutgoingInterface (bridge.cxx:416) sends our own
	// proxies back without acquiring a remote stub. The OID namespace
	// still identifies them when a late callback outlives Unexport.
	if strings.HasPrefix(oid, exportedOIDPrefix) {
		return nil
	}
	return c.sendRequest(&Request{
		TID:    rand.Text(),
		OID:    oid,
		Iface:  iface,
		Method: unotype.MethodRelease,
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

	// Closing the stop channel never blocks, so it is safe under c.mu. Only
	// the first Close (the one that flips c.closed) reaches this point.
	if c.sweepStop != nil {
		close(c.sweepStop)
	}

	clear(c.pending)
	clear(c.expired)
	clear(c.waiters)
	clear(c.exported)

	// writeLoop exits on c.err without draining the queue, so return any
	// frames still queued here instead of stranding their buffers.
	for _, msg := range c.queue {
		msg.release()
	}

	c.queue = nil

	c.outCond.Broadcast()
	c.mu.Unlock()

	// sweepLoop needs c.mu for each sweep, so wait only after unlocking.
	c.sweepWG.Wait()
	return c.nc.Close()
}

// TerminalError returns a locally confirmed connection failure without sending
// a request. A nil result does not guarantee that a subsequent call can start.
func (c *Conn) TerminalError() error {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.err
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

		msg := c.queue[0]
		c.queue[0] = nil
		c.queue = c.queue[1:]
		c.mu.Unlock()

		written, err := c.nc.Write(msg.data)
		if err == nil && written != len(msg.data) {
			err = io.ErrShortWrite
		}

		msg.release()

		if err != nil {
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
			// Frame-header validation failures are protocol violations; I/O
			// failures while reading the header or body stay connection errors.
			return MarkProtocol(errors.New("urp: block with zero message count"))
		}

		if size > maxBlockSize {
			return MarkProtocol(fmt.Errorf("urp: block size %d exceeds %d", size, maxBlockSize))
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

	if err := c.rd.dec.done(); err != nil {
		return MarkProtocol(err)
	}
	return nil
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

// serve answers the peer's own requests. Protocol negotiation is handled
// inline (it is part of the handshake state machine). Calls to exported
// objects are decoded by readRequestArgs and enqueued for the dispatcher: serve
// runs under c.mu, so it must never execute a strategy inline (SPEC R1). A full
// inbound queue drops the task rather than block the read loop and best-effort
// answers a MUSTREPLY caller with a RuntimeException so the peer does not hang
// until the connection timeout.
func (c *Conn) serve(req *incomingRequest) error {
	if req.OID == ProtocolPropertiesOID && req.Iface.Name == TypeXProtocolProps.Name {
		return c.hs.handleRequest(c, req)
	}

	obj, ok := c.exported[req.OID]
	if !ok {
		if req.FunctionID == unotype.FuncRelease {
			// reader.cxx:321-322 — release of an unknown object is silently
			// ignored, matching the pre-M6 behavior.
			return nil
		}
		// A callback for an OID we never exported (or already unexported) is a
		// wire-contract violation, not a connection error.
		return MarkProtocol(fmt.Errorf("urp: no exported object for OID %q", req.OID))
	}

	// Release (unotype.FuncRelease) drops a peer reference; URP release is one-way
	// with no reply and carries no arguments. Do not enqueue it as a business call.
	if req.FunctionID == unotype.FuncRelease {
		return nil
	}

	// queryInterface (unotype.FuncQueryInterface) is XInterface plumbing, not a
	// business call. Answer inline: UNO requires an any carrying this object's
	// reference typed as the requested interface. It is pure encoding under c.mu,
	// never a strategy, so it cannot deadlock (SPEC §1.3 勘误: serve must implement queryInterface).
	if req.FunctionID == unotype.FuncQueryInterface {
		var want *unotype.Type
		if len(req.Args) > 0 {
			want, _ = req.Args[0].(*unotype.Type)
		}

		if want == nil {
			want = req.Iface
		}

		// An object that declares which interfaces it supports answers void
		// for the rest. Claiming every interface would let LO invoke a method
		// we cannot decode, which tears down the bridge (SPEC §5.2).
		if ie, ok := obj.(InterfaceExporter); ok && !ie.SupportsInterface(want) {
			return c.sendReply(&Reply{TID: req.TID, Method: unotype.MethodQueryInterface, Return: unotype.Any{Type: unotype.TypeVoid}})
		}

		ret := unotype.Any{Type: want, Value: unotype.Interface{OID: req.OID, Type: want}}
		return c.sendReply(&Reply{TID: req.TID, Method: unotype.MethodQueryInterface, Return: ret})
	}

	call := &IncomingCall{
		TID:        req.TID,
		OID:        req.OID,
		Iface:      req.Iface,
		Method:     req.Method,
		FunctionID: req.FunctionID,
		Args:       req.Args,
		ReceivedAt: time.Now(),
	}

	task := &incomingCallTask{obj: obj, call: call}
	select {
	case c.inbound <- task:
		return nil
	default:
		// Queue full: never block the read loop. The event is observable via
		// Conn.InboundDropped(); answer with a RuntimeException so a MUSTREPLY
		// peer is released instead of hanging to the connection timeout (SPEC
		// §5.4). URP exception replies encode a single Any value rather than the
		// method's return/out signature (binaryurp/source/reader.cxx
		// readReplyMessage), so this reply is valid for void and non-void
		// callbacks alike. serve() holds c.mu here, as sendReply requires; a
		// full outbound queue degrades to no reply and is counted in
		// ReplyFailed.
		c.inboundDropped.Add(1)

		if err := c.sendReply(exceptionReply(req.TID, "urp: callback queue full")); err != nil {
			c.replyFailed.Add(1)
		}
		return nil
	}
}

// incomingCallTask is one decoded callback handed to the dispatcher.
type incomingCallTask struct {
	obj  ExportedObject
	call *IncomingCall
}

// dispatchLoop executes exported-object strategies off the read loop. Handle
// runs without c.mu so a slow or blocking strategy cannot stall message
// decoding; the reply is written back under c.mu, which sendReply requires.
func (c *Conn) dispatchLoop() {
	for {
		select {
		case task := <-c.inbound:
			c.dispatch(task)
		case <-c.done:
			return
		}
	}
}

// dispatch executes an exported-object strategy off the read loop. Handle runs
// without c.mu so a slow or blocking strategy cannot stall message decoding; a
// panic is recovered and treated like a returned error so a faulty strategy
// cannot kill the dispatcher goroutine (SPEC §5.4 / PRD FR-08). Either failure
// answers with a best-effort RuntimeException exception reply so a MUSTREPLY
// peer is released instead of hanging; returning nil, nil keeps the
// deferred/one-way contract and writes nothing.
func (c *Conn) dispatch(task *incomingCallTask) {
	reply, err := handleExported(task)
	if err != nil {
		c.sendDegradedReply(task.call)
		return
	}

	if reply == nil {
		return
	}

	// Override identity fields from the decoded request so an implementation
	// cannot misaddress its reply. export.go documents both TID and Method.
	reply.TID = task.call.TID
	reply.Method = task.call.Method

	if err := c.sendReplyWithRetry(reply); err != nil {
		// Best effort: surface the failure (ErrQueueFull / ErrClosed) so a
		// MUSTREPLY drop is observable instead of silent.
		c.replyFailed.Add(1)
	}
}

// handleExported invokes the exported object's Handle and turns a panic into an
// error. It runs on the dispatcher goroutine, so letting a panic escape would
// terminate the whole process.
func handleExported(task *incomingCallTask) (*Reply, error) {
	var (
		reply *Reply
		err   error
	)

	func() {
		defer func() {
			if r := recover(); r != nil {
				reply = nil
				err = fmt.Errorf("urp: exported object Handle panic: %v", r)
			}
		}()

		reply, err = task.obj.Handle(task.call)
	}()

	return reply, err
}

// sendDegradedReply answers a failed or panicked strategy with a best-effort
// RuntimeException exception reply (bounded retry via sendReplyWithRetry). A
// reply that still cannot be written is counted in ReplyFailed.
func (c *Conn) sendDegradedReply(call *IncomingCall) {
	if call.Method == nil {
		return
	}

	if err := c.sendReplyWithRetry(exceptionReply(call.TID, "urp: callback handler failed")); err != nil {
		c.replyFailed.Add(1)
	}
}

// exceptionReply builds an exception reply carrying a RuntimeException, the
// one degraded MUSTREPLY shape valid regardless of the callback method's
// signature: URP exception replies encode a single Any value instead of the
// method's declared return and out parameters (binaryurp/source/reader.cxx
// readReplyMessage), and LO delivers RuntimeException to the callback caller
// without terminating the bridge (binaryurp/source/bridge.cxx makeCall).
func exceptionReply(tid, message string) *Reply {
	return &Reply{
		TID:       tid,
		Exception: true,
		Return: unotype.Any{
			Type: unotype.TypeRuntimeException,
			Value: &unotype.Struct{
				Type:   unotype.TypeRuntimeException,
				Values: []any{message, unotype.Interface{}},
			},
		},
	}
}

func (c *Conn) sendRequest(req *Request) error {
	// Reject before encoding: a successful encode commits writer cache state,
	// which must only happen for messages that are actually queued. mu is held
	// from here through queueBody, so the check cannot go stale.
	if err := c.queueSpaceLocked(); err != nil {
		return err
	}

	if err := c.w.writeRequest(req); err != nil {
		return err
	}
	return c.queueBody()
}

func (c *Conn) sendReply(r *Reply) error {
	if err := c.queueSpaceLocked(); err != nil {
		return err
	}

	if err := c.w.writeReply(r); err != nil {
		return err
	}
	return c.queueBody()
}

// sendReplyWithRetry writes a reply, retrying a transiently full outbound queue
// with a short backoff. It releases c.mu between attempts so writeLoop can
// drain; a closed connection fails fast. The final error is returned rather
// than silently dropped, so the capability layer can log/degrade (SPEC §5.4).
func (c *Conn) sendReplyWithRetry(r *Reply) error {
	var (
		err   error
		timer *time.Timer
	)
	defer func() {
		if timer != nil {
			timer.Stop()
		}
	}()

	for attempt := range replyRetryLimit {
		if attempt > 0 {
			if timer == nil {
				timer = time.NewTimer(replyRetryInterval)
			} else {
				timer.Reset(replyRetryInterval)
			}

			select {
			case <-timer.C:
			case <-c.done:
				return c.failure()
			}
		}

		c.mu.Lock()
		if c.err != nil {
			err = c.err
			c.mu.Unlock()
			return err
		}

		err = c.sendReply(r)
		c.mu.Unlock()

		if !errors.Is(err, ErrQueueFull) {
			return err
		}
	}
	return err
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

// queueBody hands the encoded message to writeLoop. Called with mu held after
// queueSpaceLocked has already verified capacity and connection state.
func (c *Conn) queueBody() error {
	f, err := frame(c.w.enc.buf)
	if err != nil {
		return err
	}

	c.queue = append(c.queue, f)
	c.outCond.Broadcast()
	return nil
}

// sweepLoop reclaims timed-out pending calls on a fixed tick so an idle
// connection cannot retain them forever. It exits when Close closes sweepStop;
// sweepWG signals that exit to Close.
func (c *Conn) sweepLoop() {
	interval := c.sweepInterval
	if interval <= 0 {
		interval = pendingSweepInterval
	}

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		// Give the stop signal priority so Close never waits an extra tick.
		select {
		case <-c.sweepStop:
			return
		default:
		}

		select {
		case <-c.sweepStop:
			return
		case <-ticker.C:
			c.mu.Lock()
			c.sweepExpiredLocked()
			c.mu.Unlock()
		}
	}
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

func dial(ctx context.Context, addr string, reg *unotype.Registry, timeout time.Duration) (*Conn, error) {
	d := net.Dialer{Timeout: timeout}

	nc, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("urp: dial %s: %w", addr, err)
	}
	return DialConn(ctx, nc, reg)
}

// newConn is NewConn with an injectable expiry sweep interval for tests. The
// interval must be positive; production always passes pendingSweepInterval.
func newConn(nc net.Conn, reg *unotype.Registry, sweepInterval time.Duration) *Conn {
	c := &Conn{
		nc:            nc,
		w:             newWriter(),
		pending:       make(map[string]*Request),
		waiters:       make(map[string]chan *incomingReply),
		expired:       make(map[string]time.Time),
		rd:            newReader(reg),
		done:          make(chan struct{}),
		sweepStop:     make(chan struct{}),
		sweepInterval: sweepInterval,
		exported:      make(map[string]ExportedObject),
		inbound:       make(chan *incomingCallTask, maxInboundQueueLen),
	}

	c.outCond = sync.NewCond(&c.mu)
	// Start sweepLoop via sweepWG.Go before launching the other loops so the
	// WaitGroup counter is already incremented if readLoop fails immediately
	// and triggers Close, which waits on sweepWG.
	c.sweepWG.Go(c.sweepLoop)
	go c.readLoop()
	go c.writeLoop()
	go c.dispatchLoop()
	return c
}

func replyResult(r *incomingReply) (any, []any, error) {
	if r.Exception {
		return nil, nil, remoteException(r.Return)
	}
	return r.Return, r.OutArgs, nil
}
