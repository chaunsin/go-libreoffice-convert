// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package urp

import "errors"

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
