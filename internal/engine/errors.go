// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"

	"github.com/chaunsin/go-libreoffice-convert/internal/uno"
	"github.com/chaunsin/go-libreoffice-convert/internal/urp"
	"github.com/chaunsin/go-libreoffice-convert/internal/worker"
)

// Code is the stable error category carried by every *Error (FR-07 / A13).
// The string values are part of the observable contract: logs, the CLI and
// tests match on them.
type Code string

const (
	CodeClosed            Code = "CLOSED"
	CodeWorkerUnavailable Code = "WORKER_UNAVAILABLE"
	CodeQueueFull         Code = "QUEUE_FULL"
	CodeUnsupportedFormat Code = "UNSUPPORTED_FORMAT"
	CodeFilterNotFound    Code = "FILTER_NOT_FOUND"
	CodeInvalidRequest    Code = "INVALID_REQUEST"
	CodeAmbiguousFilter   Code = "AMBIGUOUS_FILTER"
	CodeTimeout           Code = "TIMEOUT"
	CodeProtocol          Code = "PROTOCOL"
	CodeConnection        Code = "CONNECTION"
	CodeOutputInvalid     Code = "OUTPUT_INVALID"
	CodeIO                Code = "IO"
	CodeEncryptedDocument Code = "ENCRYPTED_DOCUMENT"
	// CodeWrongPassword is the M6c extension (21→22 public codes): a password
	// was supplied but LibreOffice rejected it (PASSWORD_REENTER or a repeated
	// request after an answer). Distinct from CodeEncryptedDocument (no/wrong
	// password unknown) so callers can act differently (SPEC §4.3).
	CodeWrongPassword Code = "WRONG_PASSWORD"
	CodeCleanupFailed Code = "CLEANUP_FAILED"
	CodeInternal      Code = "INTERNAL"
)

// IsUncertain reports whether the category says nothing about whether the
// remote side completed its work. CodeIO and CodeOutputInvalid are excluded:
// they are deterministic failures.
func (c Code) IsUncertain() bool {
	switch c {
	case CodeTimeout, CodeConnection, CodeProtocol, CodeCleanupFailed:
		return true
	default:
		return false
	}
}

// Lifecycle stages attached to *Error.Op (FR-07: stage context). The list
// covers the FR-03~FR-06 conversion chain; capabilities is the FR-14 query
// stage and is not part of a conversion task.
const (
	OpStage        = "stage"
	OpAcquire      = "acquire"
	OpLoad         = "load"
	OpFilter       = "filter"
	OpExport       = "export"
	OpClose        = "close"
	OpValidate     = "validate"
	OpFinalize     = "finalize"
	OpCleanup      = "cleanup"
	OpReconnect    = "reconnect"
	OpCapabilities = "capabilities"
)

// ErrInvalidConfig marks startup validation failures. It is separate from
// conversion errors because no task or worker has started yet.
var ErrInvalidConfig = errors.New("converter: invalid configuration")

// Sentinel errors, one per Code except INTERNAL, which is a log-only fallback
// category with no business sentinel (FR-07). Match with errors.Is.
var (
	ErrClosed            = errors.New("converter: closed")
	ErrWorkerUnavailable = errors.New("converter: no usable worker")
	ErrQueueFull         = errors.New("converter: task queue is full")
	// ErrUnsupportedFormat is one of the four filter-resolution sentinels that
	// map 1:1 onto the uno.Filter categories resolved by the runtime
	// capability table (FR-04).
	ErrUnsupportedFormat = errors.New("converter: unsupported export format")
	ErrFilterNotFound    = errors.New("converter: filter not found")
	ErrInvalidRequest    = errors.New("converter: invalid request")
	ErrAmbiguousFilter   = errors.New("converter: ambiguous export filter")
	ErrTimeout           = errors.New("converter: task deadline exceeded")
	ErrProtocol          = errors.New("converter: protocol error")
	ErrConnection        = errors.New("converter: connection error")
	ErrOutputInvalid     = errors.New("converter: output validation failed")
	ErrIO                = errors.New("converter: io error")
	ErrEncryptedDocument = errors.New("converter: encrypted document")
	// ErrWrongPassword is the sentinel for a rejected password (SPEC M6c).
	ErrWrongPassword = errors.New("converter: wrong password")
	ErrCleanupFailed = errors.New("converter: cleanup failed")

	// errEncryptedEvidence marks a load result whose source carries confirmed
	// encryption evidence — either from the interaction channel or the bounded
	// container probe. codeOf maps it to ErrEncryptedDocument; without it a null
	// load maps to ErrIO because LibreOffice aborts both password prompts and
	// unrecognizable content with the same null reference (SPEC Q4).
	// It stays non-exported (lowercase); do not rename to ErrEncryptedEvidence.
	errEncryptedEvidence = errors.New("converter: source carries encryption evidence")
)

// Error is the public error type. It carries the failing stage, the stable
// Code, the request source path when one exists, and the underlying error
// chain (FR-07: errors.Is / errors.As against the sentinels, context errors
// and the LO exception types preserved below).
type Error struct {
	Op     string
	Code   Code
	Source string
	Err    error
}

func (e *Error) Error() string {
	if e == nil {
		return "<nil>"
	}

	if e.Source != "" {
		return fmt.Sprintf("converter: %s %s: %s: %v", e.Op, e.Source, e.Code, e.Err)
	}
	return fmt.Sprintf("converter: %s: %s: %v", e.Op, e.Code, e.Err)
}

func (e *Error) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

// IsReusable implements the FR-08 failure-closure table: a failure that
// says nothing about the worker's state returns it to idle immediately.
func (e *Error) IsReusable() bool {
	if e == nil {
		return false
	}

	switch e.Code {
	case CodeInvalidRequest, CodeUnsupportedFormat, CodeFilterNotFound,
		CodeAmbiguousFilter, CodeEncryptedDocument, CodeWrongPassword,
		CodeIO, CodeOutputInvalid:
		return true
	default:
		return false
	}
}

// chainedError links the category sentinel and the original cause side by
// side: errors.Is / errors.As traverse both branches, and the message keeps
// the "sentinel: cause" shape. It replaces a dual-%w fmt.Errorf, which the
// errorlint configuration forbids.
type chainedError struct {
	sentinel error
	cause    error
}

func (e chainedError) Error() string { return e.sentinel.Error() + ": " + e.cause.Error() }

func (e chainedError) Unwrap() []error { return []error{e.sentinel, e.cause} }

// classify attaches the stable Code and sentinel to err. The sentinel is
// prepended via chainedError so the chain answers both converter sentinel
// queries and the original cause (context, net, uno, os).
func classify(op, source string, err error) *Error {
	if err == nil {
		return nil
	}

	code, sentinel := codeOf(op, err)
	if sentinel != nil {
		err = chainedError{sentinel: sentinel, cause: err}
	}
	return &Error{Op: op, Code: code, Source: source, Err: err}
}

// codeOf maps an underlying error to its category. Order matters: specific
// sentinels first, then remote exception types, then typed Go errors, and the
// protocol marker last. Classification is entirely type-based; the "urp: " and
// "uno: " message prefixes carry no meaning here. op is needed because one
// sentinel can mean different categories at different stages.
func codeOf(op string, err error) (Code, error) {
	switch {
	// A failed reconnect may carry its own dial/probe deadline. That
	// deadline belongs to the pool, not to the waiting conversion.
	case errors.Is(err, worker.ErrExhausted):
		return CodeWorkerUnavailable, ErrWorkerUnavailable
	case errors.Is(err, ErrWorkerUnavailable):
		return CodeWorkerUnavailable, nil
	case errors.Is(err, ErrClosed):
		return CodeClosed, nil
	case errors.Is(err, uno.ErrInvalidRequest):
		return CodeInvalidRequest, ErrInvalidRequest
	case errors.Is(err, uno.ErrFilterNotFound):
		return CodeFilterNotFound, ErrFilterNotFound
	case errors.Is(err, uno.ErrUnsupportedFormat):
		return CodeUnsupportedFormat, ErrUnsupportedFormat
	case errors.Is(err, uno.ErrAmbiguousFilter):
		return CodeAmbiguousFilter, ErrAmbiguousFilter
	case isPasswordRequest(err):
		return CodeEncryptedDocument, ErrEncryptedDocument
	// M6c / R2 layer 2: cancellation and connection faults take precedence over
	// encryption evidence so a failed worker is never reclassified as a
	// request-level encrypted/password failure (which would wrongly reuse it).
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		return CodeTimeout, ErrTimeout
	// A truncated caller-provided input occurs before any document call.
	// Its EOF or network error says nothing about the worker connection.
	case op == OpStage && errors.Is(err, ErrIO):
		return CodeIO, ErrIO
	case errors.Is(err, worker.ErrClosed):
		return CodeClosed, ErrClosed
	case errors.Is(err, urp.ErrClosed):
		return CodeConnection, ErrConnection
	case isRemoteException(err, "com.sun.star.lang.DisposedException"):
		return CodeConnection, ErrConnection
	case isRemoteException(err, "com.sun.star.io.IOException"):
		return CodeIO, ErrIO
	// M6c / R2 layer 2 (SPEC §5.1(3)): network faults and truncated frames are
	// connection-class errors even if a higher layer attached wrong-password or
	// encryption evidence. They must precede ErrWrongPassword and
	// errEncryptedEvidence so evidence can never reclassify a broken worker as
	// a reusable request-level failure.
	case isNetworkFault(err):
		return CodeConnection, ErrConnection
	// A password rejected by the runtime (PASSWORD_REENTER / repeated request
	// after an answer) is distinct from an unanswered encrypted document.
	case errors.Is(err, ErrWrongPassword):
		return CodeWrongPassword, ErrWrongPassword
	// A null load result with confirmed encryption evidence is the headless
	// form of the password prompt; without evidence the office refused
	// unrecognizable content, which is an IO failure (see container.ProbeEncrypted
	// in internal/container/probe.go).
	// This stays BEFORE the bare ErrLoadAborted rule so a load carrying evidence
	// still classifies as encrypted (AC-038 / SPEC §5.1(3)).
	case errors.Is(err, errEncryptedEvidence):
		return CodeEncryptedDocument, ErrEncryptedDocument
	case op == OpLoad && errors.Is(err, uno.ErrLoadAborted):
		return CodeIO, ErrIO
	case isRemoteException(err, "com.sun.star.util.CloseVetoException"):
		return CodeCleanupFailed, ErrCleanupFailed
	}

	// Converter-local sentinels attached by the stages themselves (FR-07):
	// they decide the category even when the cause is a typed os error.
	// They are checked after the runtime cause rules above so a ctx cancel
	// inside staging stays a TIMEOUT, not an IO.
	switch {
	case errors.Is(err, ErrInvalidRequest):
		return CodeInvalidRequest, ErrInvalidRequest
	case errors.Is(err, ErrUnsupportedFormat):
		// extractText already joined the sentinel with the original UNO cause.
		return CodeUnsupportedFormat, nil
	case errors.Is(err, ErrQueueFull):
		return CodeQueueFull, ErrQueueFull
	case errors.Is(err, ErrOutputInvalid):
		return CodeOutputInvalid, ErrOutputInvalid
	case errors.Is(err, ErrIO):
		return CodeIO, ErrIO
	}

	if _, ok := errors.AsType[*os.PathError](err); ok {
		return CodeIO, ErrIO
	}

	if _, ok := errors.AsType[*os.LinkError](err); ok {
		return CodeIO, ErrIO
	}

	// Any remaining UNO exception is a protocol fault. Both typed remote
	// exceptions and uno/urp layer errors carry their own type, so nothing
	// depends on how an error formats its message.
	if _, ok := errors.AsType[*urp.RemoteError](err); ok || errors.Is(err, urp.ErrProtocol) {
		return CodeProtocol, ErrProtocol
	}
	return CodeInternal, nil
}

// isPasswordRequest reports whether err is a UNO remote exception from the seven
// registered com.sun.star.task password exception types (internal/uno). Loading
// an encrypted document without an InteractionHandler raises one of them as a
// plain UNO exception (MediaDescriptor.idl:232); the converter reports
// ErrEncryptedDocument instead of hanging for headless interaction.
func isPasswordRequest(err error) bool {
	remote, ok := errors.AsType[*urp.RemoteError](err)
	if !ok || remote.Type == nil {
		return false
	}

	switch remote.Type.Name {
	case "com.sun.star.task.ClassifiedInteractionRequest",
		"com.sun.star.task.PasswordRequest",
		"com.sun.star.task.DocumentPasswordRequest",
		"com.sun.star.task.DocumentPasswordRequest2",
		"com.sun.star.task.DocumentMSPasswordRequest",
		"com.sun.star.task.DocumentMSPasswordRequest2",
		"com.sun.star.task.MasterPasswordRequest":
		return true
	default:
		return false
	}
}

// isNetworkFault reports a connection-level I/O fault. *net.OpError is the
// concrete error produced by dial/connect/read/write; matching net.Error
// instead would also catch syscall.Errno values (they implement
// Timeout/Temporary) and misclassify file access errors as connection failures.
func isNetworkFault(err error) bool {
	if _, ok := errors.AsType[*net.OpError](err); ok {
		return true
	}
	return errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF)
}

func isRemoteException(err error, typeName string) bool {
	remote, ok := errors.AsType[*urp.RemoteError](err)
	return ok && remote.Type != nil && remote.Type.Name == typeName
}
