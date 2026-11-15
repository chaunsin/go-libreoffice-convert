// Copyright (c) 2024-2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package loconvert

import (
	"context"
	"errors"
	"net"
	"testing"

	"github.com/chaunsin/go-libreoffice-convert/internal/engine"
	"github.com/chaunsin/go-libreoffice-convert/internal/platform"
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
		{engine.CodeIO, engine.OpLoad, ErrDocumentLoad},
		{engine.CodeIO, engine.OpExport, ErrDocumentExport},
		{engine.CodeInternal, "", ErrExecutionUnknown},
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

func TestMapRuntimeError(t *testing.T) {
	cases := []struct {
		mode Mode
		err  error
		want ErrorCode
	}{
		{ModeStandalone, platform.ErrNotFound, ErrLibreOfficeNotFound},
		{ModeRemote, transport.ErrSSHAuth, ErrSSHAuthentication},
		{ModeRemote, transport.ErrConfig, ErrInvalidConfig},
		{ModeStandalone, errors.New("start soffice: boom"), ErrProcessStart},
		{ModeRemote, errors.New("dial: boom"), ErrUNOConnect},
	}
	for _, tc := range cases {
		got := mapRuntimeError(tc.mode, tc.err)
		if got.Code != tc.want {
			t.Errorf("mapRuntimeError(%d, %v) = %s, want %s", tc.mode, tc.err, got.Code, tc.want)
		}

		if !errors.Is(got, tc.err) {
			t.Errorf("mapRuntimeError lost cause %v", tc.err)
		}
	}
}
