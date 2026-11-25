// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package urp

import (
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"

	"github.com/chaunsin/go-libreoffice-convert/internal/unotype"
)

// protPropMode is a protocol property negotiation mode (bridge.cxx:190, 619-809).
// Both peers send requestChange with a random number; the larger one wins the
// right to commit its properties first, and equal numbers force a retry.
type protPropMode uint8

const (
	modeInit protPropMode = iota
	modeRequested
	modeReply0
	modeReply1
	modeReplyMinus1
	modeWait
	modeNormal
	modeNormalWait
)

type protPropKind uint8

const (
	kindNone protPropKind = iota
	kindRequestChange
	kindCommitChange
)

// handshake drives the negotiation. requestChange and commitChange share one
// TID, so kind records which of them is outstanding.
type handshake struct {
	mode     protPropMode
	random   int32
	kind     protPropKind
	started  bool
	finished bool
	done     chan struct{}
}

func (h *handshake) start(c *Conn) error {
	if h.started {
		return errors.New("urp: handshake already started")
	}

	h.started = true
	if h.mode != modeInit {
		// Peer initiated negotiation before Handshake was called; readLoop
		// already initialized h.done and sent our requestChange.
		return nil
	}

	h.done = make(chan struct{})
	return h.sendRequestChange(c)
}

func (h *handshake) sendRequestChange(c *Conn) error {
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Errorf("urp: generate handshake nonce: %w", err)
	}

	h.random = int32(binary.BigEndian.Uint32(b[:]))
	h.mode = modeRequested
	h.kind = kindRequestChange
	return c.sendProtProp(MethodRequestChange, []any{h.random})
}

func (h *handshake) sendCommitChange(c *Conn) error {
	h.kind = kindCommitChange
	prop := &unotype.Struct{
		Type:   TypeProtocolProperty,
		Values: []any{CurrentContextProperty, unotype.Any{Type: unotype.TypeVoid}},
	}
	return c.sendProtProp(MethodCommitChange, []any{[]any{prop}})
}

func (c *Conn) sendProtProp(m *unotype.Method, args []any) error {
	req := &Request{
		TID:    ProtocolPropertiesTID,
		OID:    ProtocolPropertiesOID,
		Iface:  TypeXProtocolProps,
		Method: m,
		Args:   args,
	}
	if err := c.sendRequest(req); err != nil {
		return err
	}

	c.pending[ProtocolPropertiesTID] = req
	return nil
}

func (h *handshake) handleReply(c *Conn, r *incomingReply) error {
	kind := h.kind

	h.kind = kindNone
	switch kind {
	case kindRequestChange:
		return h.requestChangeReply(c, r)
	case kindCommitChange:
		return h.commitChangeReply(c, r)
	default:
		return errors.New("urp: protocol property reply without a request")
	}
}

func (h *handshake) requestChangeReply(c *Conn, r *incomingReply) error {
	if r.Exception {
		// Before OOo 2.2 the Java bridge threw RuntimeException here; treat
		// that as a peer without protocol property support (bridge.cxx:634-648).
		if h.mode == modeRequested && exceptionNamed(r.Return, unotype.TypeRuntimeException.Name) {
			h.finish(c, false)
			return nil
		}

		_, _, err := replyResult(r)
		return err
	}

	n, ok := r.Return.(int32)
	if !ok {
		return fmt.Errorf("urp: requestChange reply carries %T, want long", r.Return)
	}

	var want int32

	switch h.mode {
	case modeRequested, modeReply1:
		want = 1
	case modeReplyMinus1:
		want = -1
		h.mode = modeRequested
	case modeReply0:
		want = 0
		h.mode = modeWait
	default:
		return errors.New("urp: requestChange reply in unexpected mode")
	}

	if n != want {
		return fmt.Errorf("urp: requestChange reply %d, want %d", n, want)
	}

	switch want {
	case -1:
		return h.sendRequestChange(c)
	case 1:
		return h.sendCommitChange(c)
	default:
		return nil
	}
}

func (h *handshake) commitChangeReply(c *Conn, r *incomingReply) error {
	currentContext := true

	if r.Exception {
		if !exceptionNamed(r.Return, TypeInvalidProtocolChange.Name) {
			_, _, err := replyResult(r)
			return err
		}

		currentContext = false
	}

	if h.mode != modeRequested && h.mode != modeReply1 {
		return errors.New("urp: commitChange reply in unexpected mode")
	}

	h.finish(c, currentContext)
	return nil
}

func (h *handshake) handleRequest(c *Conn, req *incomingRequest) error {
	switch req.FunctionID {
	case FuncRequestChange:
		return h.requestChangeRequest(c, req)
	case FuncCommitChange:
		return h.commitChangeRequest(c, req)
	default:
		return fmt.Errorf("urp: unknown protocol property function ID %d", req.FunctionID)
	}
}

func (h *handshake) requestChangeRequest(c *Conn, req *incomingRequest) error {
	if len(req.Args) < 1 {
		return errors.New("urp: requestChange request missing argument")
	}

	n, ok := req.Args[0].(int32)
	if !ok {
		return fmt.Errorf("urp: requestChange request carries %T, want long", req.Args[0])
	}

	if h.mode == modeInit {
		if h.done == nil {
			h.done = make(chan struct{})
		}

		if err := h.sendRequestChange(c); err != nil {
			return err
		}
	}

	var ret int32

	switch h.mode {
	case modeRequested:
		switch {
		case n > h.random:
			ret, h.mode = 1, modeReply0
		case n == h.random:
			ret, h.mode = -1, modeReplyMinus1
		default:
			ret, h.mode = 0, modeReply1
		}
	case modeNormal:
		ret, h.mode = 1, modeNormalWait
	default:
		return errors.New("urp: requestChange request in unexpected mode")
	}
	return c.sendReply(&Reply{TID: req.TID, Method: MethodRequestChange, Return: ret})
}

func (h *handshake) commitChangeRequest(c *Conn, req *incomingRequest) error {
	if len(req.Args) < 1 {
		return errors.New("urp: commitChange request missing argument")
	}

	currentContext, invalid := acceptedProperties(req.Args[0])

	switch h.mode {
	case modeWait:
		r := &Reply{TID: req.TID, Method: MethodCommitChange}
		if invalid != nil {
			r.Exception, r.Return = true, invalid
		}

		if err := c.sendReply(r); err != nil {
			return err
		}

		if currentContext {
			h.finish(c, true)
			return nil
		}
		return h.sendRequestChange(c)
	case modeNormalWait:
		h.mode = modeNormal
		return c.sendReply(&Reply{TID: req.TID, Method: MethodCommitChange})
	default:
		return errors.New("urp: commitChange request in unexpected mode")
	}
}

// finish ends negotiation. The writer must not emit a current context before
// this point, and must emit one afterwards when the peer agreed to it.
func (h *handshake) finish(c *Conn, currentContext bool) {
	h.mode = modeNormal
	h.finished = true
	c.w.currentContextOn = currentContext

	if h.done != nil {
		close(h.done)
	}
}

// acceptedProperties mirrors bridge.cxx:760-784: only CurrentContext is known,
// and an empty sequence leaves the mode off without being an error.
func acceptedProperties(v any) (bool, any) {
	items, ok := v.([]any)
	if !ok {
		return false, invalidProtocolChange(nil)
	}

	currentContext := false

	for _, item := range items {
		s, ok := item.(*unotype.Struct)
		if !ok || len(s.Values) == 0 {
			return false, invalidProtocolChange(nil)
		}

		if name, _ := s.Values[0].(string); name != CurrentContextProperty {
			return false, invalidProtocolChange(s)
		}

		currentContext = true
	}
	return currentContext, nil
}

func invalidProtocolChange(prop *unotype.Struct) unotype.Any {
	if prop == nil {
		prop = &unotype.Struct{Type: TypeProtocolProperty, Values: []any{"", unotype.Any{Type: unotype.TypeVoid}}}
	}
	return unotype.Any{
		Type: TypeInvalidProtocolChange,
		Value: &unotype.Struct{
			Type: TypeInvalidProtocolChange,
			Values: []any{
				"InvalidProtocolChangeException",
				unotype.Interface{},
				prop,
				int32(1),
			},
		},
	}
}

func exceptionNamed(v any, name string) bool {
	a, ok := v.(unotype.Any)
	return ok && a.Type != nil && a.Type.Name == name
}
