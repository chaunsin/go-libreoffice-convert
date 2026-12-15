// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package urp

import (
	"errors"
	"fmt"

	"github.com/chaunsin/go-libreoffice-convert/internal/unotype"
)

// ErrClosed reports that the connection is no longer usable.
var ErrClosed = errors.New("urp: connection closed")

// ErrQueueFull reports that the outbound queue is full because the peer is not
// draining it. The connection stays usable; retry once the queue drains.
var ErrQueueFull = errors.New("urp: write queue full")

// ErrProtocol marks an error raised by the URP/UNO layer while decoding a peer
// reply or enforcing the wire contract. Callers classify with errors.Is instead
// of matching the "urp: "/"uno: " textual prefixes, which are a presentation
// detail of the error message.
var ErrProtocol = errors.New("urp: protocol violation")

// ProtocolError preserves the original message while carrying the typed
// protocol marker. Wrapping never changes the observable error text.
type ProtocolError struct {
	err error
}

func (e *ProtocolError) Error() string { return e.err.Error() }

func (e *ProtocolError) Unwrap() error { return e.err }

func (e *ProtocolError) Is(target error) bool { return target == ErrProtocol }

// MarkProtocol tags err as a protocol violation. It is a no-op for nil and
// does not double-wrap an error that is already marked.
func MarkProtocol(err error) error {
	if err == nil {
		return nil
	}

	if _, ok := errors.AsType[*ProtocolError](err); ok {
		return err
	}
	return &ProtocolError{err: err}
}

// RemoteError is a UNO exception raised by the peer.
type RemoteError struct {
	Type    *unotype.Type
	Message string
	Value   *unotype.Struct
}

func (e *RemoteError) Error() string {
	if e == nil {
		return "urp: remote <nil>"
	}

	name := "unknown"
	if e.Type != nil && e.Type.Name != "" {
		name = e.Type.Name
	}

	if e.Message == "" {
		return "urp: remote " + name
	}
	return "urp: remote " + name + ": " + e.Message
}

func remoteException(v any) error {
	a, ok := v.(unotype.Any)
	if !ok {
		return MarkProtocol(fmt.Errorf("urp: exception reply carries %T, want any", v))
	}

	e := &RemoteError{Type: a.Type}
	if s, ok := a.Value.(*unotype.Struct); ok {
		e.Value = s
		// com.sun.star.uno.Exception.Message is the first member of every
		// exception, including derived ones.
		if len(s.Values) > 0 {
			e.Message, _ = s.Values[0].(string)
		}
	}
	return e
}
