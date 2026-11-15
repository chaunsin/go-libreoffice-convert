// Copyright (c) 2024-2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strings"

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
	CodeCleanupFailed     Code = "CLEANUP_FAILED"
	CodeInternal          Code = "INTERNAL"
)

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
	ErrCleanupFailed     = errors.New("converter: cleanup failed")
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
	if e.Source != "" {
		return fmt.Sprintf("converter: %s %s: %s: %v", e.Op, e.Source, e.Code, e.Err)
	}
	return fmt.Sprintf("converter: %s: %s: %v", e.Op, e.Code, e.Err)
}

func (e *Error) Unwrap() error { return e.Err }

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
// "urp: "/"uno: " textual prefixes last because every urp and uno error is
// prefixed that way and nothing else is. op is needed because one sentinel can
// mean different categories at different stages.
func codeOf(op string, err error) (Code, error) {
	switch {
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
	// A null load result with container-level encryption evidence is the
	// headless form of the password prompt; without evidence the office
	// refused unrecognizable content, which is an IO failure (see sniff.go).
	case errors.Is(err, errEncryptedEvidence):
		return CodeEncryptedDocument, ErrEncryptedDocument
	case op == OpLoad && errors.Is(err, uno.ErrLoadAborted):
		return CodeIO, ErrIO
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		return CodeTimeout, ErrTimeout
	case errors.Is(err, worker.ErrClosed):
		return CodeClosed, ErrClosed
	case errors.Is(err, worker.ErrExhausted):
		return CodeWorkerUnavailable, ErrWorkerUnavailable
	case errors.Is(err, urp.ErrClosed):
		return CodeConnection, ErrConnection
	case isRemoteException(err, "com.sun.star.util.CloseVetoException"):
		return CodeCleanupFailed, ErrCleanupFailed
	case isRemoteException(err, "com.sun.star.lang.DisposedException"):
		return CodeConnection, ErrConnection
	case isRemoteException(err, "com.sun.star.io.IOException"):
		return CodeIO, ErrIO
	}

	// *net.OpError is the concrete network error produced by dial, connect,
	// read and write. Matching the net.Error interface instead would also
	// catch syscall.Errno values (they implement Timeout/Temporary) and
	// misclassify file access errors as connection failures.
	if _, ok := errors.AsType[*net.OpError](err); ok {
		return CodeConnection, ErrConnection
	}

	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return CodeConnection, ErrConnection
	}

	// Converter-local sentinels attached by the stages themselves (FR-07):
	// they decide the category even when the cause is a typed os error.
	// They are checked after the runtime cause rules above so a ctx cancel
	// inside staging stays a TIMEOUT, not an IO.
	switch {
	case errors.Is(err, ErrInvalidRequest):
		return CodeInvalidRequest, ErrInvalidRequest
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

	text := err.Error()
	if strings.HasPrefix(text, "urp: ") || strings.HasPrefix(text, "uno: ") {
		return CodeProtocol, ErrProtocol
	}
	return CodeInternal, nil
}

// passwordExceptionTypes are the six registered com.sun.star.task exception
// types (uno/interfaces.go). Loading an encrypted document without an
// InteractionHandler raises one of them as a plain UNO exception
// (MediaDescriptor.idl:232); the converter reports ErrEncryptedDocument
// instead of hanging for headless interaction.
var passwordExceptionTypes = map[string]struct{}{
	"com.sun.star.task.ClassifiedInteractionRequest": {},
	"com.sun.star.task.PasswordRequest":              {},
	"com.sun.star.task.DocumentPasswordRequest":      {},
	"com.sun.star.task.DocumentPasswordRequest2":     {},
	"com.sun.star.task.DocumentMSPasswordRequest":    {},
	"com.sun.star.task.DocumentMSPasswordRequest2":   {},
}

func isPasswordRequest(err error) bool {
	if remote, ok := errors.AsType[*urp.RemoteError](err); ok {
		_, ok := passwordExceptionTypes[remote.Type.Name]
		return ok
	}
	return false
}

func isRemoteException(err error, typeName string) bool {
	remote, ok := errors.AsType[*urp.RemoteError](err)
	return ok && remote.Type.Name == typeName
}
