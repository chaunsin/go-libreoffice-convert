// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package urp

import (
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
