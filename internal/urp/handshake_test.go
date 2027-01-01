// Copyright (c) 2026-2027 chaunsin
// SPDX-License-Identifier: Apache-2.0

package urp

import (
	"context"
	"strings"
	"testing"

	"github.com/chaunsin/go-libreoffice-convert/internal/unotype"
)

func TestHandshakeHandleReplyErrors(t *testing.T) {
	c, _ := pipePair(t)
	h := &handshake{kind: kindNone}

	c.mu.Lock()
	err := h.handleReply(c, &incomingReply{})
	c.mu.Unlock()

	if err == nil || !strings.Contains(err.Error(), "without a request") {
		t.Fatalf("handleReply without request got %v, want error", err)
	}
}

func TestHandshakeRequestChangeReplyEdgeCases(t *testing.T) {
	c, _ := pipePair(t)

	t.Run("non-runtime exception", func(t *testing.T) {
		h := &handshake{kind: kindRequestChange, mode: modeRequested}

		r := &incomingReply{Exception: true, Return: "other-error"}

		c.mu.Lock()
		err := h.requestChangeReply(c, r)
		c.mu.Unlock()

		if err == nil {
			t.Fatal("expected error on non-runtime exception")
		}
	})

	t.Run("wrong return type", func(t *testing.T) {
		h := &handshake{kind: kindRequestChange}

		r := &incomingReply{Return: "not-an-int32"}

		c.mu.Lock()
		err := h.requestChangeReply(c, r)
		c.mu.Unlock()

		if err == nil || !strings.Contains(err.Error(), "want long") {
			t.Fatalf("expected type error, got %v", err)
		}
	})

	t.Run("unexpected mode", func(t *testing.T) {
		h := &handshake{kind: kindRequestChange, mode: modeNormal}

		r := &incomingReply{Return: int32(1)}

		c.mu.Lock()
		err := h.requestChangeReply(c, r)
		c.mu.Unlock()

		if err == nil || !strings.Contains(err.Error(), "unexpected mode") {
			t.Fatalf("expected unexpected mode error, got %v", err)
		}
	})

	t.Run("reply value mismatch", func(t *testing.T) {
		h := &handshake{kind: kindRequestChange, mode: modeRequested}

		r := &incomingReply{Return: int32(99)}

		c.mu.Lock()
		err := h.requestChangeReply(c, r)
		c.mu.Unlock()

		if err == nil || !strings.Contains(err.Error(), "want 1") {
			t.Fatalf("expected mismatch error, got %v", err)
		}
	})
}

func TestHandshakeCommitChangeReplyEdgeCases(t *testing.T) {
	c, _ := pipePair(t)

	t.Run("non-invalid-protocol-change exception", func(t *testing.T) {
		h := &handshake{mode: modeRequested}

		r := &incomingReply{Exception: true, Return: "generic-exception"}

		c.mu.Lock()
		err := h.commitChangeReply(c, r)
		c.mu.Unlock()

		if err == nil {
			t.Fatal("expected error on non-protocol-change exception")
		}
	})

	t.Run("unexpected mode", func(t *testing.T) {
		h := &handshake{mode: modeWait}

		r := &incomingReply{}

		c.mu.Lock()
		err := h.commitChangeReply(c, r)
		c.mu.Unlock()

		if err == nil || !strings.Contains(err.Error(), "unexpected mode") {
			t.Fatalf("expected unexpected mode error, got %v", err)
		}
	})
}

func TestHandshakeHandleRequestUnknownFunction(t *testing.T) {
	c, _ := pipePair(t)
	h := &handshake{}

	req := &incomingRequest{FunctionID: 999}

	c.mu.Lock()
	err := h.handleRequest(c, req)
	c.mu.Unlock()

	if err == nil || !strings.Contains(err.Error(), "unknown protocol property function ID") {
		t.Fatalf("expected unknown function ID error, got %v", err)
	}
}

func TestHandshakeRequestChangeRequest(t *testing.T) {
	t.Run("wrong argument type", func(t *testing.T) {
		c, _ := pipePair(t)
		h := &handshake{}

		req := &incomingRequest{Args: []any{"not-int32"}}

		c.mu.Lock()
		err := h.requestChangeRequest(c, req)
		c.mu.Unlock()

		if err == nil || !strings.Contains(err.Error(), "want long") {
			t.Fatalf("expected type error, got %v", err)
		}
	})

	t.Run("mode requested branching", func(t *testing.T) {
		cases := []struct {
			name     string
			n        int32
			random   int32
			wantMode protPropMode
		}{
			{"n greater than random", 20, 10, modeReply0},
			{"n equal random", 10, 10, modeReplyMinus1},
			{"n less than random", 5, 10, modeReply1},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				c, p := pipePair(t)
				p.pending[ProtocolPropertiesTID] = &Request{TID: ProtocolPropertiesTID, Method: MethodRequestChange}
				h := &handshake{mode: modeRequested, random: tc.random}
				req := &incomingRequest{TID: ProtocolPropertiesTID, Args: []any{tc.n}}

				c.mu.Lock()
				err := h.requestChangeRequest(c, req)
				c.mu.Unlock()

				if err != nil {
					t.Fatalf("requestChangeRequest failed: %v", err)
				}

				_ = p.next(t)
				if h.mode != tc.wantMode {
					t.Errorf("mode = %d, want %d", h.mode, tc.wantMode)
				}
			})
		}
	})

	t.Run("mode normal branching", func(t *testing.T) {
		c, p := pipePair(t)
		p.pending[ProtocolPropertiesTID] = &Request{TID: ProtocolPropertiesTID, Method: MethodRequestChange}
		h := &handshake{mode: modeNormal}
		req := &incomingRequest{TID: ProtocolPropertiesTID, Args: []any{int32(10)}}

		c.mu.Lock()
		err := h.requestChangeRequest(c, req)
		c.mu.Unlock()

		if err != nil {
			t.Fatalf("requestChangeRequest failed: %v", err)
		}

		_ = p.next(t)
		if h.mode != modeNormalWait {
			t.Errorf("mode = %d, want modeNormalWait", h.mode)
		}
	})

	t.Run("unexpected mode", func(t *testing.T) {
		c, _ := pipePair(t)
		h := &handshake{mode: modeWait}

		req := &incomingRequest{TID: ProtocolPropertiesTID, Args: []any{int32(10)}}

		c.mu.Lock()
		err := h.requestChangeRequest(c, req)
		c.mu.Unlock()

		if err == nil || !strings.Contains(err.Error(), "unexpected mode") {
			t.Fatalf("expected unexpected mode error, got %v", err)
		}
	})
}

func TestHandshakeCommitChangeRequest(t *testing.T) {
	currentContextProp := &unotype.Struct{
		Type:   TypeProtocolProperty,
		Values: []any{CurrentContextProperty, unotype.Any{Type: unotype.TypeVoid}},
	}
	invalidProp := &unotype.Struct{
		Type:   TypeProtocolProperty,
		Values: []any{"UnsupportedProperty", unotype.Any{Type: unotype.TypeVoid}},
	}

	t.Run("modeWait with currentContext true", func(t *testing.T) {
		c, p := pipePair(t)
		p.pending[ProtocolPropertiesTID] = &Request{TID: ProtocolPropertiesTID, Method: MethodCommitChange}
		h := &handshake{mode: modeWait, done: make(chan struct{})}
		req := &incomingRequest{TID: ProtocolPropertiesTID, Args: []any{[]any{currentContextProp}}}

		c.mu.Lock()
		err := h.commitChangeRequest(c, req)
		c.mu.Unlock()

		if err != nil {
			t.Fatalf("commitChangeRequest failed: %v", err)
		}

		_ = p.next(t)
		if !h.finished {
			t.Error("handshake not finished")
		}
	})

	t.Run("modeWait without currentContext", func(t *testing.T) {
		c, p := pipePair(t)
		p.pending[ProtocolPropertiesTID] = &Request{TID: ProtocolPropertiesTID, Method: MethodCommitChange}
		h := &handshake{mode: modeWait, done: make(chan struct{})}
		req := &incomingRequest{TID: ProtocolPropertiesTID, Args: []any{[]any{}}}

		c.mu.Lock()
		err := h.commitChangeRequest(c, req)
		c.mu.Unlock()

		if err != nil {
			t.Fatalf("commitChangeRequest failed: %v", err)
		}

		_ = p.next(t) // reply
		_ = p.next(t) // subsequent requestChange
	})

	t.Run("modeWait with invalid property", func(t *testing.T) {
		c, p := pipePair(t)
		p.pending[ProtocolPropertiesTID] = &Request{TID: ProtocolPropertiesTID, Method: MethodCommitChange}
		h := &handshake{mode: modeWait, done: make(chan struct{})}
		req := &incomingRequest{TID: ProtocolPropertiesTID, Args: []any{[]any{invalidProp}}}

		c.mu.Lock()
		err := h.commitChangeRequest(c, req)
		c.mu.Unlock()

		if err != nil {
			t.Fatalf("commitChangeRequest failed: %v", err)
		}

		_ = p.next(t) // reply
		_ = p.next(t) // subsequent requestChange
	})

	t.Run("modeNormalWait", func(t *testing.T) {
		c, p := pipePair(t)
		p.pending[ProtocolPropertiesTID] = &Request{TID: ProtocolPropertiesTID, Method: MethodCommitChange}
		h := &handshake{mode: modeNormalWait}
		req := &incomingRequest{TID: ProtocolPropertiesTID, Args: []any{[]any{}}}

		c.mu.Lock()
		err := h.commitChangeRequest(c, req)
		c.mu.Unlock()

		if err != nil {
			t.Fatalf("commitChangeRequest failed: %v", err)
		}

		_ = p.next(t)
		if h.mode != modeNormal {
			t.Errorf("mode = %d, want modeNormal", h.mode)
		}
	})

	t.Run("unexpected mode", func(t *testing.T) {
		c, _ := pipePair(t)
		h := &handshake{mode: modeRequested}

		req := &incomingRequest{TID: ProtocolPropertiesTID, Args: []any{[]any{}}}

		c.mu.Lock()
		err := h.commitChangeRequest(c, req)
		c.mu.Unlock()

		if err == nil || !strings.Contains(err.Error(), "unexpected mode") {
			t.Fatalf("expected unexpected mode error, got %v", err)
		}
	})

	t.Run("sendReply failure propagates", func(t *testing.T) {
		c, _ := pipePair(t)
		_ = c.Close()
		h := &handshake{mode: modeWait}

		req := &incomingRequest{TID: ProtocolPropertiesTID, Args: []any{[]any{}}}

		c.mu.Lock()
		err := h.commitChangeRequest(c, req)
		c.mu.Unlock()

		if err == nil {
			t.Fatal("expected sendReply error on closed connection")
		}
	})
}

func TestAcceptedProperties(t *testing.T) {
	t.Run("non-slice input", func(t *testing.T) {
		cc, inv := acceptedProperties("not-a-slice")
		if cc || inv == nil {
			t.Errorf("acceptedProperties(string) = (%v, %v), want (false, non-nil)", cc, inv)
		}
	})

	t.Run("slice element not struct", func(t *testing.T) {
		cc, inv := acceptedProperties([]any{"not-a-struct"})
		if cc || inv == nil {
			t.Errorf("acceptedProperties(non-struct) = (%v, %v), want (false, non-nil)", cc, inv)
		}
	})

	t.Run("empty struct values", func(t *testing.T) {
		cc, inv := acceptedProperties([]any{&unotype.Struct{Values: nil}})
		if cc || inv == nil {
			t.Errorf("acceptedProperties(empty struct) = (%v, %v), want (false, non-nil)", cc, inv)
		}
	})

	t.Run("unknown property name", func(t *testing.T) {
		prop := &unotype.Struct{Type: TypeProtocolProperty, Values: []any{"UnknownProp"}}

		cc, inv := acceptedProperties([]any{prop})
		if cc || inv == nil {
			t.Errorf("acceptedProperties(unknown property) = (%v, %v), want (false, non-nil)", cc, inv)
		}
	})
}

func TestHandshakeStartAlreadyStarted(t *testing.T) {
	c, p := pipePair(t)

	h := &handshake{}

	c.mu.Lock()
	err := h.start(c)
	c.mu.Unlock()

	if err != nil {
		t.Fatalf("initial start failed: %v", err)
	}

	_ = p.next(t)

	c.mu.Lock()
	err = h.start(c)
	c.mu.Unlock()

	if err == nil || !strings.Contains(err.Error(), "already started") {
		t.Fatalf("second start got %v, want already started error", err)
	}
}

func TestHandshakePeerPreemptsBeforeHandshakeCall(t *testing.T) {
	t.Run("peer initiates before Handshake called and wins or loses cleanly", func(t *testing.T) {
		c, p := pipePair(t)

		// Peer preemptively sends requestChange before client calls Handshake.
		const peerRand int32 = 1 << 30
		p.request(t, &Request{
			TID: ProtocolPropertiesTID, OID: ProtocolPropertiesOID, Iface: TypeXProtocolProps,
			Method: MethodRequestChange, Args: []any{peerRand},
		})

		// readLoop handles peer's requestChange in modeInit by sending our
		// requestChange first, then replying to the peer's requestChange.
		ourReq := p.nextRequest(t)
		if ourReq.FunctionID != FuncRequestChange {
			t.Fatalf("first message = %+v, want requestChange", ourReq)
		}

		ourRand, ok := ourReq.Args[0].(int32)
		if !ok {
			t.Fatalf("requestChange arg = %T, want int32", ourReq.Args[0])
		}

		replyToPeer := p.next(t)

		r, ok := replyToPeer.(*incomingReply)
		if !ok {
			t.Fatalf("second message = %T, want *incomingReply", replyToPeer)
		}

		// Now start client Handshake while negotiation is already in flight.
		done := handshakeAsync(c)

		switch r.Return {
		case int32(1):
			// Peer won: peer sends 0 for our requestChange and commits.
			p.reply(t, &Reply{TID: ourReq.TID, Method: MethodRequestChange, Return: int32(0)})
			p.request(t, &Request{
				TID: ProtocolPropertiesTID, OID: ProtocolPropertiesOID, Iface: TypeXProtocolProps,
				Method: MethodCommitChange,
				Args: []any{[]any{&unotype.Struct{
					Type:   TypeProtocolProperty,
					Values: []any{CurrentContextProperty, unotype.Any{Type: unotype.TypeVoid}},
				}}},
			})

			commitReply := p.next(t)
			if cr, ok := commitReply.(*incomingReply); !ok || cr.Exception {
				t.Fatalf("commit reply = %#v, want success", commitReply)
			}

			p.setCurrentContext()
		case int32(0):
			// Client won: peer sends 1 for our requestChange, client commits.
			p.reply(t, &Reply{TID: ourReq.TID, Method: MethodRequestChange, Return: int32(1)})
			commit := p.nextRequest(t)
			p.reply(t, &Reply{TID: commit.TID, Method: MethodCommitChange})
		case int32(-1):
			// Tie (unlikely with random int32): peer sends -1, client retries.
			if ourRand != peerRand {
				t.Fatalf("got -1 tie with unequal randoms %d != %d", ourRand, peerRand)
			}

			p.reply(t, &Reply{TID: ourReq.TID, Method: MethodRequestChange, Return: int32(-1)})
			retry := p.nextRequest(t)
			p.reply(t, &Reply{TID: retry.TID, Method: MethodRequestChange, Return: int32(1)})
			commit := p.nextRequest(t)
			p.reply(t, &Reply{TID: commit.TID, Method: MethodCommitChange})
		default:
			t.Fatalf("unexpected requestChange reply %v", r.Return)
		}

		waitHandshake(t, done)

		if !c.CurrentContextMode() {
			t.Fatal("CurrentContextMode = false after preemptive handshake")
		}
	})

	t.Run("peer completes handshake before Handshake is called", func(t *testing.T) {
		c, p := pipePair(t)

		// Force client to lose or handle tie cleanly by using max int32.
		const maxInt32 = int32(^uint32(0) >> 1)
		p.request(t, &Request{
			TID: ProtocolPropertiesTID, OID: ProtocolPropertiesOID, Iface: TypeXProtocolProps,
			Method: MethodRequestChange, Args: []any{maxInt32},
		})

		ourReq := p.nextRequest(t)
		msg := p.next(t)

		replyToPeer, ok := msg.(*incomingReply)
		if !ok {
			t.Fatalf("second message = %T, want *incomingReply", msg)
		}

		if replyToPeer.Return == int32(-1) {
			p.reply(t, &Reply{TID: ourReq.TID, Method: MethodRequestChange, Return: int32(-1)})
			retry := p.nextRequest(t)
			p.reply(t, &Reply{TID: retry.TID, Method: MethodRequestChange, Return: int32(1)})
			commit := p.nextRequest(t)
			p.reply(t, &Reply{TID: commit.TID, Method: MethodCommitChange})
		} else {
			p.reply(t, &Reply{TID: ourReq.TID, Method: MethodRequestChange, Return: int32(0)})
			p.request(t, &Request{
				TID: ProtocolPropertiesTID, OID: ProtocolPropertiesOID, Iface: TypeXProtocolProps,
				Method: MethodCommitChange,
				Args: []any{[]any{&unotype.Struct{
					Type:   TypeProtocolProperty,
					Values: []any{CurrentContextProperty, unotype.Any{Type: unotype.TypeVoid}},
				}}},
			})
			_ = p.next(t)
			p.setCurrentContext()
		}

		// The peer's first request initialized done. Wait for readLoop to
		// finish negotiation before the first local Handshake call.
		c.mu.Lock()
		done := c.hs.done
		c.mu.Unlock()
		waitValue(t, done, "peer-initiated handshake")

		if err := c.Handshake(context.Background()); err != nil {
			t.Fatalf("Handshake after peer completed negotiation: %v", err)
		}

		// Calling Handshake a second time must still be rejected.
		if err := c.Handshake(context.Background()); err == nil {
			t.Fatal("second Handshake accepted, want error")
		}
	})
}

func TestHandshakeRequestMissingArgs(t *testing.T) {
	c, _ := pipePair(t)
	h := &handshake{mode: modeRequested}

	c.mu.Lock()
	err := h.requestChangeRequest(c, &incomingRequest{TID: ProtocolPropertiesTID})
	c.mu.Unlock()

	if err == nil || !strings.Contains(err.Error(), "missing argument") {
		t.Fatalf("requestChangeRequest missing args got %v", err)
	}

	h.mode = modeWait

	c.mu.Lock()
	err = h.commitChangeRequest(c, &incomingRequest{TID: ProtocolPropertiesTID})
	c.mu.Unlock()

	if err == nil || !strings.Contains(err.Error(), "missing argument") {
		t.Fatalf("commitChangeRequest missing args got %v", err)
	}
}

func TestSendProtPropDoesNotRecordPendingOnError(t *testing.T) {
	c, _ := pipePair(t)
	_ = c.Close()

	c.mu.Lock()
	err := c.sendProtProp(MethodRequestChange, []any{int32(1)})
	_, hasPending := c.pending[ProtocolPropertiesTID]
	c.mu.Unlock()

	if err == nil {
		t.Fatal("sendProtProp on closed conn succeeded, want error")
	}

	if hasPending {
		t.Fatal("sendProtProp recorded pending entry despite sendRequest failure")
	}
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
