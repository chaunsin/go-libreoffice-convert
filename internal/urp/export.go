// Copyright (c) 2026-2027 chaunsin
// SPDX-License-Identifier: Apache-2.0

package urp

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"time"

	"github.com/chaunsin/go-libreoffice-convert/internal/unotype"
)

// exportedOIDPrefix namespaces client-exported objects apart from OIDs the
// LibreOffice runtime generates. Runtime OIDs contain ";gcc3[" or similar; a
// dot-prefixed synthetic id can never collide with one (SPEC M6a §5.2).
const exportedOIDPrefix = ".loconvert-export-"

// ExportedObject is a client-side object the peer can call back into. urp
// depends only on this interface, never on the capability layer that
// implements it (SPEC M6a dependency direction: engine → interaction → urp).
//
// Handle runs on the connection's dedicated dispatcher goroutine, NOT under
// Conn.mu. Implementations must not block the dispatcher on another callback:
// a strategy that issues Conn.Call while waiting for a reply cannot service
// subsequent MUSTREPLY callbacks on the same queue. Handle only computes the
// Reply; the connection writes it back under Conn.mu.
//
// A panic inside Handle is recovered so it cannot kill the dispatcher or the
// process. A panic or a returned error both degrade to a best-effort
// RuntimeException exception reply with the original TID (valid for any method
// signature, so the peer does not hang; write failures after bounded retries
// increment Conn.ReplyFailed). Returning a nil reply with a nil error writes
// nothing back, which is the one-way/deferred contract (e.g. release, or a
// reply sent later with Conn.SendReplyAsync).
type ExportedObject interface {
	// Handle processes one decoded incoming call and returns the reply. The
	// connection overrides Reply.TID and Reply.Method from the decoded request
	// before encoding. Returning a nil reply with nil error writes nothing
	// back (one-way/deferred); a panic or non-nil error produces a best-effort
	// RuntimeException exception reply.
	Handle(call *IncomingCall) (*Reply, error)
}

// InterfaceExporter is an optional capability for exported objects that need
// to restrict which UNO interfaces they advertise. When an object implements
// it, serve() answers queryInterface with a void any for unsupported types;
// objects that do not implement it keep the permissive echo behavior. This
// keeps the interface one-way (urp never imports the capability layer) while
// avoiding a peer invoking a method the object cannot decode (SPEC §5.2).
type InterfaceExporter interface {
	SupportsInterface(iface *unotype.Type) bool
}

// IncomingCall is one decoded request dispatched to an exported object. It
// carries the handler-facing fields from incomingRequest (TID, OID, Iface,
// resolved Method, FunctionID and Args; ForceSynchronous stays internal) plus
// ReceivedAt, so an implementation can translate the UNO call without
// touching urp internals.
type IncomingCall struct {
	TID        string
	OID        string
	Iface      *unotype.Type
	Method     *unotype.Method // resolved method; handler sets it on the Reply for encoding
	FunctionID uint16
	Args       []any
	// ReceivedAt is stamped in serve() when constructing IncomingCall (after
	// request decoding and inline release/queryInterface handling, just before
	// enqueueing on inbound). time.Since(ReceivedAt) at Handle entry measures
	// inbound-queue and dispatch latency up to Handle entry.
	ReceivedAt time.Time
}

// newExportedOID returns a fresh, unpredictable OID in the client namespace.
// crypto/rand keeps urp pure Go with zero third-party dependencies (AC-012).
func newExportedOID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("urp: generate exported OID: %w", err)
	}
	return exportedOIDPrefix + hex.EncodeToString(b[:]), nil
}
