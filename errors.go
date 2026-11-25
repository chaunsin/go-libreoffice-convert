// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package loconvert

import (
	"context"
	"errors"
	"fmt"
	"net"

	"github.com/chaunsin/go-libreoffice-convert/internal/engine"
	"github.com/chaunsin/go-libreoffice-convert/internal/platform"
	"github.com/chaunsin/go-libreoffice-convert/internal/runtime/standalone"
	"github.com/chaunsin/go-libreoffice-convert/transport"
)

// ErrorCode is the stable error category carried by every *Error
// (docs/design.md §13). The string values are part of the observable contract.
type ErrorCode string

const (
	ErrInvalidConfig       ErrorCode = "INVALID_CONFIG"
	ErrLibreOfficeNotFound ErrorCode = "LO_NOT_FOUND"
	ErrProcessStart        ErrorCode = "PROCESS_START_FAILED"
	ErrProcessExit         ErrorCode = "PROCESS_EXITED"
	ErrTransportDial       ErrorCode = "TRANSPORT_DIAL_FAILED"
	ErrSSHAuthentication   ErrorCode = "SSH_AUTH_FAILED"
	ErrSSHHostKey          ErrorCode = "SSH_HOST_KEY_INVALID"
	ErrSSHForward          ErrorCode = "SSH_FORWARD_FAILED"
	ErrUNOConnect          ErrorCode = "UNO_CONNECT_FAILED"
	ErrUNOProtocol         ErrorCode = "UNO_PROTOCOL_ERROR"
	ErrQueueFull           ErrorCode = "QUEUE_FULL"
	ErrTimeout             ErrorCode = "CONVERSION_TIMEOUT"
	ErrCanceled            ErrorCode = "CONVERSION_CANCELED"
	ErrUnsupportedFormat   ErrorCode = "UNSUPPORTED_FORMAT"
	ErrDocumentLoad        ErrorCode = "DOCUMENT_LOAD_FAILED"
	// ErrWrongPassword is the M6c extension (21→22 public codes): the supplied
	// password was rejected. Existing code strings are unchanged (SPEC §4.4).
	ErrWrongPassword    ErrorCode = "WRONG_PASSWORD"
	ErrDocumentExport   ErrorCode = "DOCUMENT_EXPORT_FAILED"
	ErrOutputInvalid    ErrorCode = "OUTPUT_INVALID"
	ErrWorkerUnhealthy  ErrorCode = "WORKER_UNHEALTHY"
	ErrExecutionUnknown ErrorCode = "EXECUTION_UNKNOWN"
	// ErrInternal is the fallback for unexpected or unrecognized errors
	// (non-engine errors, unknown engine codes). EXECUTION_UNKNOWN stays
	// reserved for execution outcomes the engine could not classify.
	ErrInternal ErrorCode = "INTERNAL_ERROR"
	ErrClosed   ErrorCode = "SDK_CLOSED"
)

// Error is the public error type (design.md §13). It keeps the original cause
// so errors.Is / errors.As traverse the underlying chain, and it never carries
// private keys, passphrases or document content.
type Error struct {
	Code     ErrorCode
	Op       string
	WorkerID string
	Message  string
	Cause    error
}

func (e *Error) Error() string {
	if e == nil {
		return "<nil>"
	}

	if e.WorkerID != "" {
		return fmt.Sprintf("loconvert: %s %s: %s: %s", e.Op, e.WorkerID, e.Code, e.Message)
	}
	return fmt.Sprintf("loconvert: %s: %s: %s", e.Op, e.Code, e.Message)
}

// Unwrap exposes the original cause for errors.Is / errors.As.
func (e *Error) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

// Is lets callers match by category: errors.Is(err, &Error{Code: ErrTimeout}).
func (e *Error) Is(target error) bool {
	if e == nil {
		return false
	}

	other, ok := errors.AsType[*Error](target)
	return ok && other != nil && other.Code == e.Code
}

func newError(code ErrorCode, op, workerID string, cause error) *Error {
	msg := ""
	if cause != nil {
		msg = cause.Error()
	}
	return &Error{Code: code, Op: op, WorkerID: workerID, Message: msg, Cause: cause}
}

// mapConverterError translates an engine *engine.Error into the public
// error system, preserving the cause chain and the failing Worker. Errors
// that are not engine errors fall back to INTERNAL_ERROR under the caller's op.
func mapConverterError(err error, op, workerID string) *Error {
	cerr, ok := errors.AsType[*engine.Error](err)
	if !ok {
		return newError(ErrInternal, op, workerID, err)
	}

	code := converterCode(cerr.Code, cerr.Op, cerr.Err)
	return &Error{Code: code, Op: cerr.Op, WorkerID: workerID, Message: cerr.Error(), Cause: err}
}

func converterCode(code engine.Code, op string, cause error) ErrorCode {
	switch code {
	case engine.CodeClosed:
		return ErrClosed
	case engine.CodeQueueFull:
		return ErrQueueFull
	case engine.CodeWorkerUnavailable, engine.CodeCleanupFailed:
		return ErrWorkerUnhealthy
	case engine.CodeUnsupportedFormat, engine.CodeFilterNotFound, engine.CodeAmbiguousFilter:
		return ErrUnsupportedFormat
	case engine.CodeInvalidRequest:
		return ErrInvalidConfig
	case engine.CodeTimeout:
		if errors.Is(cause, context.Canceled) {
			return ErrCanceled
		}
		return ErrTimeout
	case engine.CodeProtocol:
		return ErrUNOProtocol
	case engine.CodeConnection:
		return connectionCode(cause)
	case engine.CodeOutputInvalid:
		return ErrOutputInvalid
	case engine.CodeEncryptedDocument:
		return ErrDocumentLoad
	case engine.CodeWrongPassword:
		return ErrWrongPassword
	case engine.CodeIO:
		switch op {
		case engine.OpLoad:
			return ErrDocumentLoad
		case engine.OpExport, engine.OpFinalize:
			return ErrDocumentExport
		default:
			return ErrExecutionUnknown
		}
	default:
		return ErrInternal
	}
}

// connectionCode splits a connection failure into transport dial, SSH and UNO
// connect categories so callers can tell a tunnel problem from a bridge one.
func connectionCode(cause error) ErrorCode {
	if code, ok := transportCode(cause); ok {
		return code
	}

	if opErr, ok := errors.AsType[*net.OpError](cause); ok && opErr.Op == "dial" {
		return ErrTransportDial
	}
	return ErrUNOConnect
}

// transportCode maps the transport sentinels (design.md §3.5) to public codes.
func transportCode(err error) (ErrorCode, bool) {
	switch {
	case errors.Is(err, transport.ErrSSHAuth):
		return ErrSSHAuthentication, true
	case errors.Is(err, transport.ErrSSHHostKey):
		return ErrSSHHostKey, true
	case errors.Is(err, transport.ErrSSHForward):
		return ErrSSHForward, true
	case errors.Is(err, transport.ErrConfig):
		return ErrInvalidConfig, true
	default:
		return "", false
	}
}

// startupCode classifies failures that can occur while starting a runtime or
// dialing the engine. Cancellation and deadlines keep their public codes
// instead of being flattened into a mode/transport default.
func startupCode(err error) (ErrorCode, bool) {
	switch {
	case errors.Is(err, context.Canceled):
		return ErrCanceled, true
	case errors.Is(err, context.DeadlineExceeded):
		return ErrTimeout, true
	}

	if code, ok := transportCode(err); ok {
		return code, true
	}
	return "", false
}

// mapRuntimeError classifies a runtime construction/start failure by mode.
func mapRuntimeError(mode Mode, err error) *Error {
	if code, ok := startupCode(err); ok {
		return newError(code, "runtime", "", err)
	}

	if errors.Is(err, platform.ErrNotFound) {
		return newError(ErrLibreOfficeNotFound, "runtime", "", err)
	}

	if errors.Is(err, standalone.ErrProcessExited) {
		return newError(ErrProcessExit, "runtime", "", err)
	}

	if mode == ModeStandalone {
		return newError(ErrProcessStart, "runtime", "", err)
	}
	return newError(ErrUNOConnect, "runtime", "", err)
}
