// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package loconvert

import (
	"context"
	"errors"
	"fmt"
	"net"
	"testing"

	"github.com/chaunsin/go-libreoffice-convert/internal/engine"
	"github.com/chaunsin/go-libreoffice-convert/internal/platform"
	"github.com/chaunsin/go-libreoffice-convert/internal/runtime/standalone"
	"github.com/chaunsin/go-libreoffice-convert/transport"
)

func TestConverterCodeMapping(t *testing.T) {
	cases := []struct {
		code engine.Code
		op   string
		want ErrorCode
	}{
		{engine.CodeClosed, "", ErrClosed},
		{engine.CodeQueueFull, "", ErrQueueFull},
		{engine.CodeWorkerUnavailable, "", ErrWorkerUnhealthy},
		{engine.CodeCleanupFailed, "", ErrWorkerUnhealthy},
		{engine.CodeUnsupportedFormat, "", ErrUnsupportedFormat},
		{engine.CodeFilterNotFound, "", ErrUnsupportedFormat},
		{engine.CodeAmbiguousFilter, "", ErrUnsupportedFormat},
		{engine.CodeInvalidRequest, "", ErrInvalidConfig},
		{engine.CodeProtocol, "", ErrUNOProtocol},
		{engine.CodeOutputInvalid, "", ErrOutputInvalid},
		{engine.CodeEncryptedDocument, "", ErrDocumentLoad},
		{engine.CodeWrongPassword, "", ErrWrongPassword},
		{engine.CodeIO, engine.OpLoad, ErrDocumentLoad},
		{engine.CodeIO, engine.OpExport, ErrDocumentExport},
		{engine.CodeIO, engine.OpFinalize, ErrDocumentExport},
		{engine.CodeIO, engine.OpStage, ErrExecutionUnknown},
		{engine.CodeInternal, "", ErrInternal},
		{engine.Code("UNRECOGNIZED"), "", ErrInternal},
	}
	for _, tc := range cases {
		if got := converterCode(tc.code, tc.op, nil); got != tc.want {
			t.Errorf("converterCode(%s, %s) = %s, want %s", tc.code, tc.op, got, tc.want)
		}
	}
}

func TestTimeoutCodeSplit(t *testing.T) {
	if got := converterCode(engine.CodeTimeout, "", context.Canceled); got != ErrCanceled {
		t.Errorf("canceled = %s, want %s", got, ErrCanceled)
	}

	if got := converterCode(engine.CodeTimeout, "", context.DeadlineExceeded); got != ErrTimeout {
		t.Errorf("deadline = %s, want %s", got, ErrTimeout)
	}
}

func TestConnectionCodeSplit(t *testing.T) {
	cases := []struct {
		cause error
		want  ErrorCode
	}{
		{transport.ErrSSHAuth, ErrSSHAuthentication},
		{transport.ErrSSHHostKey, ErrSSHHostKey},
		{transport.ErrSSHForward, ErrSSHForward},
		{&net.OpError{Op: "dial"}, ErrTransportDial},
		{&net.OpError{Op: "read"}, ErrUNOConnect},
		{&net.OpError{Op: "write"}, ErrUNOConnect},
		{errors.New("bridge broke"), ErrUNOConnect},
	}
	for _, tc := range cases {
		if got := converterCode(engine.CodeConnection, "", tc.cause); got != tc.want {
			t.Errorf("connectionCode(%v) = %s, want %s", tc.cause, got, tc.want)
		}
	}
}

func TestErrorIsAndUnwrap(t *testing.T) {
	e := newError(ErrTimeout, "convert", "worker-001", context.DeadlineExceeded)

	if !errors.Is(e, &Error{Code: ErrTimeout}) {
		t.Fatal("errors.Is by matching code failed")
	}

	if errors.Is(e, &Error{Code: ErrClosed}) {
		t.Fatal("errors.Is matched a different code")
	}

	if !errors.Is(e, context.DeadlineExceeded) {
		t.Fatal("errors.Is did not traverse the cause chain")
	}

	var target *Error
	if !errors.As(e, &target) || target.WorkerID != "worker-001" {
		t.Fatalf("errors.As = %+v", target)
	}
}

func TestMapConverterErrorFallback(t *testing.T) {
	cause := errors.New("plain failure")

	got := mapConverterError(cause, "health", "worker-001")
	if got.Code != ErrInternal || got.Op != "health" || got.WorkerID != "worker-001" {
		t.Fatalf("non-engine error = %+v, want INTERNAL_ERROR under the caller's op", got)
	}

	if !errors.Is(got, cause) {
		t.Fatalf("mapConverterError lost cause %v", cause)
	}

	cerr := &engine.Error{Op: engine.OpLoad, Code: engine.CodeIO, Err: cause}

	got = mapConverterError(cerr, "convert", "worker-002")
	if got.Code != ErrDocumentLoad || got.Op != engine.OpLoad || got.WorkerID != "worker-002" {
		t.Fatalf("engine error = %+v, want DOCUMENT_LOAD_FAILED keeping the engine op", got)
	}

	if !errors.Is(got, cause) {
		t.Fatalf("mapConverterError lost engine cause %v", cause)
	}
}

func TestMapRuntimeError(t *testing.T) {
	cases := []struct {
		name string
		mode Mode
		err  error
		want ErrorCode
		op   string
	}{
		{"canceled", ModeStandalone, context.Canceled, ErrCanceled, "runtime"},
		{"deadline exceeded", ModeRemote, context.DeadlineExceeded, ErrTimeout, "runtime"},
		{"wrapped deadline exceeded", ModeRemote, fmt.Errorf("dial: %w", context.DeadlineExceeded), ErrTimeout, "runtime"},
		{"engine invalid config", ModeStandalone, engine.ErrInvalidConfig, ErrInvalidConfig, "config"},
		{"standalone not found", ModeStandalone, platform.ErrNotFound, ErrLibreOfficeNotFound, "runtime"},
		{"standalone process exited", ModeStandalone, standalone.ErrProcessExited, ErrProcessExit, "runtime"},
		{"ssh auth", ModeRemote, transport.ErrSSHAuth, ErrSSHAuthentication, "runtime"},
		{"ssh host key", ModeRemote, transport.ErrSSHHostKey, ErrSSHHostKey, "runtime"},
		{"ssh forward", ModeRemote, transport.ErrSSHForward, ErrSSHForward, "runtime"},
		{"transport config", ModeRemote, transport.ErrConfig, ErrInvalidConfig, "runtime"},
		{"standalone fallback", ModeStandalone, errors.New("start soffice: boom"), ErrProcessStart, "runtime"},
		{"remote fallback", ModeRemote, errors.New("dial: boom"), ErrUNOConnect, "runtime"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := mapRuntimeError(tc.mode, tc.err)
			if got.Code != tc.want || got.Op != tc.op {
				t.Errorf("mapRuntimeError(%d, %v) = (%s, op %q), want (%s, op %q)", tc.mode, tc.err, got.Code, got.Op, tc.want, tc.op)
			}

			if !errors.Is(got, tc.err) {
				t.Errorf("mapRuntimeError lost cause %v", tc.err)
			}
		})
	}
}

func TestErrorNilReceiver(t *testing.T) {
	var e *Error

	if got := e.Error(); got != "<nil>" {
		t.Errorf("(*Error)(nil).Error() = %q, want %q", got, "<nil>")
	}

	if got := e.Unwrap(); got != nil {
		t.Errorf("(*Error)(nil).Unwrap() = %v, want nil", got)
	}

	if e.Is(&Error{Code: ErrTimeout}) {
		t.Error("(*Error)(nil).Is(&Error{Code: ErrTimeout}) = true, want false")
	}

	if e.Is(nil) {
		t.Error("(*Error)(nil).Is(nil) = true, want false")
	}

	nonNil := newError(ErrTimeout, "test", "", nil)
	if nonNil.Is((*Error)(nil)) {
		t.Error("nonNil.Is((*Error)(nil)) = true, want false")
	}
}
