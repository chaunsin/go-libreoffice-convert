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
	"syscall"
	"testing"

	"github.com/chaunsin/go-libreoffice-convert/internal/uno"
	"github.com/chaunsin/go-libreoffice-convert/internal/unotype"
	"github.com/chaunsin/go-libreoffice-convert/internal/urp"
	"github.com/chaunsin/go-libreoffice-convert/internal/worker"
)

func TestClassifyFullTable(t *testing.T) {
	netErr := &net.OpError{Op: "read", Err: io.EOF}
	pathErr := &os.PathError{Op: "open", Path: "/x", Err: errors.New("nope")}

	cases := []struct {
		name string
		err  error
		code Code
	}{
		{"uno invalid request", fmt.Errorf("uno: resolve: %w", uno.ErrInvalidRequest), CodeInvalidRequest},
		{"uno filter not found", fmt.Errorf("wrap: %w", uno.ErrFilterNotFound), CodeFilterNotFound},
		{"uno unsupported", uno.ErrUnsupportedFormat, CodeUnsupportedFormat},
		{"uno ambiguous", uno.ErrAmbiguousFilter, CodeAmbiguousFilter},
		{"ctx deadline", context.DeadlineExceeded, CodeTimeout},
		{"ctx canceled", context.Canceled, CodeTimeout},
		{"engine closed", ErrClosed, CodeClosed},
		{"missing capabilities", ErrWorkerUnavailable, CodeWorkerUnavailable},
		{"pool closed", worker.ErrClosed, CodeClosed},
		{"pool recovery timed out", errors.Join(worker.ErrExhausted, context.DeadlineExceeded), CodeWorkerUnavailable},
		{"pool exhausted", worker.ErrExhausted, CodeWorkerUnavailable},
		{"urp closed", fmt.Errorf("uno: load: %w", urp.ErrClosed), CodeConnection},
		{"close veto", remote("com.sun.star.util.CloseVetoException"), CodeCleanupFailed},
		{"disposed", remote("com.sun.star.lang.DisposedException"), CodeConnection},
		{"remote io", remote("com.sun.star.io.IOException"), CodeIO},
		{"password base", remote("com.sun.star.task.PasswordRequest"), CodeEncryptedDocument},
		{"password document", remote("com.sun.star.task.DocumentPasswordRequest"), CodeEncryptedDocument},
		{"password document2", remote("com.sun.star.task.DocumentPasswordRequest2"), CodeEncryptedDocument},
		{"password ms", remote("com.sun.star.task.DocumentMSPasswordRequest"), CodeEncryptedDocument},
		{"password ms2", remote("com.sun.star.task.DocumentMSPasswordRequest2"), CodeEncryptedDocument},
		{"password master", remote("com.sun.star.task.MasterPasswordRequest"), CodeEncryptedDocument},
		{"password classified", remote("com.sun.star.task.ClassifiedInteractionRequest"), CodeEncryptedDocument},
		{"net error", fmt.Errorf("urp: write message: %w", netErr), CodeConnection},
		{"unexpected eof", fmt.Errorf("urp: read block body: %w", io.ErrUnexpectedEOF), CodeConnection},
		{"os path error", pathErr, CodeIO},
		// A real errno under a PathError must reach the os branch: syscall
		// Errno values implement net.Error (Timeout/Temporary), so a
		// net.Error match would steal them into CONNECTION.
		{"errno path error", &os.PathError{Op: "open", Path: "/x", Err: syscall.EACCES}, CodeIO},
		// A bare null load carries no encryption evidence: LibreOffice aborts
		// password prompts and unrecognizable content the same way, so only
		// probed container evidence upgrades the mapping (container.ProbeEncrypted).
		{"load aborted", uno.ErrLoadAborted, CodeIO},
		{
			"load aborted with evidence",
			chainedError{sentinel: errEncryptedEvidence, cause: uno.ErrLoadAborted},
			CodeEncryptedDocument,
		},
		// R2 layer 2 (SPEC §5.1(3)): even if a higher layer attached evidence,
		// a network fault stays a connection failure.
		{
			"net error with evidence",
			chainedError{sentinel: errEncryptedEvidence, cause: fmt.Errorf("urp: read: %w", netErr)},
			CodeConnection,
		},
		{
			"eof with evidence",
			chainedError{sentinel: errEncryptedEvidence, cause: io.EOF},
			CodeConnection,
		},
		// Converter-local sentinels attached by stage code decide the
		// category even when a typed os error sits underneath.
		{"local invalid request", fmt.Errorf("converter: source %q: %w", "x", ErrInvalidRequest), CodeInvalidRequest},
		{"unsupported extraction interface", errors.Join(ErrUnsupportedFormat, urp.MarkProtocol(uno.ErrUnsupportedInterface)), CodeUnsupportedFormat},
		{"local output invalid", fmt.Errorf("converter: export: %w", ErrOutputInvalid), CodeOutputInvalid},
		{"local io", fmt.Errorf("converter: staged input: %w", ErrIO), CodeIO},
		{"urp decode", urp.MarkProtocol(errors.New("urp: exception reply carries int, want any")), CodeProtocol},
		{"uno shape", urp.MarkProtocol(errors.New("uno: getComponents returned int, want an interface")), CodeProtocol},
		{"unknown remote", remote("com.sun.star.uno.RuntimeException"), CodeProtocol},
		// Classification is type-based: the message prefix alone must not
		// turn an unmarked error into a protocol failure.
		{"unmarked urp prefix", errors.New("urp: not a typed protocol error"), CodeInternal},
		{"unknown", errors.New("mysterious"), CodeInternal},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := classify(OpLoad, "src.docx", tc.err)
			if got.Code != tc.code {
				t.Fatalf("code = %s, want %s (err %v)", got.Code, tc.code, got)
			}

			if got.Op != OpLoad || got.Source != "src.docx" {
				t.Fatalf("op/source = %s/%s", got.Op, got.Source)
			}
		})
	}
}

func TestClassifyPreservesChains(t *testing.T) {
	// The classified error must answer both the converter sentinel and the
	// original cause through errors.Is / errors.As.
	orig := fmt.Errorf("uno: load: %w", context.DeadlineExceeded)
	err := classify(OpLoad, "", orig)

	if !errors.Is(err, ErrTimeout) {
		t.Fatal("errors.Is(err, ErrTimeout) = false")
	}

	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("context.DeadlineExceeded lost from the chain")
	}

	unsupported := fmt.Errorf("uno: resolve: %w", uno.ErrUnsupportedFormat)

	got := classify(OpFilter, "", unsupported)
	if !errors.Is(got, ErrUnsupportedFormat) || !errors.Is(got, uno.ErrUnsupportedFormat) {
		t.Fatalf("chain lost: %v", got)
	}

	password := classify(OpLoad, "", fmt.Errorf("load: %w", remote("com.sun.star.task.DocumentPasswordRequest2")))
	if !errors.Is(password, ErrEncryptedDocument) {
		t.Fatalf("password classification lost: %v", password)
	}
}

func TestErrorSentinelsOnePerCode(t *testing.T) {
	// Every Code except INTERNAL carries a sentinel with the same name
	// (A13). Match them against their uno/pool counterparts' codes.
	pairs := map[Code]error{
		CodeClosed:            ErrClosed,
		CodeWorkerUnavailable: ErrWorkerUnavailable,
		CodeUnsupportedFormat: ErrUnsupportedFormat,
		CodeFilterNotFound:    ErrFilterNotFound,
		CodeInvalidRequest:    ErrInvalidRequest,
		CodeAmbiguousFilter:   ErrAmbiguousFilter,
		CodeTimeout:           ErrTimeout,
		CodeProtocol:          ErrProtocol,
		CodeConnection:        ErrConnection,
		CodeOutputInvalid:     ErrOutputInvalid,
		CodeIO:                ErrIO,
		CodeEncryptedDocument: ErrEncryptedDocument,
		CodeWrongPassword:     ErrWrongPassword,
		CodeCleanupFailed:     ErrCleanupFailed,
		CodeQueueFull:         ErrQueueFull,
		// INTERNAL is the log-only fallback category with no sentinel (A13).
		CodeInternal: nil,
	}
	for code, sentinel := range pairs {
		if sentinel == nil {
			continue
		}

		e := &Error{Op: OpLoad, Code: code, Err: sentinel}
		if !errors.Is(e, sentinel) {
			t.Errorf("code %s: errors.Is failed for its sentinel", code)
		}
	}
}

func TestErrorMessageShape(t *testing.T) {
	e := classify(OpLoad, "in.docx", context.DeadlineExceeded)

	want := "converter: load in.docx: TIMEOUT: converter: task deadline exceeded: context deadline exceeded"
	if e.Error() != want {
		t.Fatalf("message = %q, want %q", e.Error(), want)
	}

	nilSrc := classify(OpExport, "", context.Canceled)
	if want := "converter: export: TIMEOUT: converter: task deadline exceeded: context canceled"; nilSrc.Error() != want {
		t.Fatalf("message = %q, want %q", nilSrc.Error(), want)
	}
}

// TestEncryptedEvidenceClassification covers both observed failure shapes:
// ODF returns a null reference, encrypted OOXML raises an URP exception.
func TestEncryptedEvidenceClassification(t *testing.T) {
	causes := []error{
		uno.ErrLoadAborted,
		errors.New("urp: remote com.sun.star.lang.IllegalArgumentException: type detection aborted"),
	}

	for _, cause := range causes {
		marked := chainedError{sentinel: errEncryptedEvidence, cause: cause}

		code, sentinel := codeOf(OpLoad, marked)
		if code != CodeEncryptedDocument || !errors.Is(sentinel, ErrEncryptedDocument) {
			t.Fatalf("cause %v classified as %s / %v", cause, code, sentinel)
		}

		if !errors.Is(marked, cause) {
			t.Fatalf("cause chain lost: %v", marked)
		}
	}
}

func TestIsRemoteExceptionNilType(t *testing.T) {
	nilTypeErr := &urp.RemoteError{Type: nil, Message: "no type"}
	if isRemoteException(nilTypeErr, "com.sun.star.task.DocumentPasswordRequest2") {
		t.Fatal("isRemoteException(nilTypeErr) = true, want false")
	}

	validTypeErr := remote("com.sun.star.task.DocumentPasswordRequest2")
	if !isRemoteException(validTypeErr, "com.sun.star.task.DocumentPasswordRequest2") {
		t.Fatal("isRemoteException(validTypeErr) = false, want true")
	}

	if isRemoteException(validTypeErr, "other.Type") {
		t.Fatal("isRemoteException(validTypeErr, other) = true, want false")
	}

	if isRemoteException(errors.New("standard error"), "com.sun.star.task.DocumentPasswordRequest2") {
		t.Fatal("isRemoteException(standard error) = true, want false")
	}
}

func TestNilErrorSafety(t *testing.T) {
	var e *Error
	if got := e.Error(); got != "<nil>" {
		t.Fatalf("(*Error)(nil).Error() = %q, want %q", got, "<nil>")
	}

	if got := e.Unwrap(); got != nil {
		t.Fatalf("(*Error)(nil).Unwrap() = %v, want nil", got)
	}
}

func TestCodeOfConnectionPrecedesWrongPassword(t *testing.T) {
	cases := []struct {
		name  string
		cause error
	}{
		{"net op error", &net.OpError{Op: "read", Err: io.EOF}},
		{"eof", io.EOF},
		{"urp closed", urp.ErrClosed},
		{"disposed", remote("com.sun.star.lang.DisposedException")},
		{"ctx canceled", context.Canceled},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			wrapped := chainedError{sentinel: ErrWrongPassword, cause: tc.cause}

			got := classify(OpLoad, "src.docx", wrapped)
			if got.Code == CodeWrongPassword || got.IsReusable() {
				t.Fatalf("classified as %s (reusable=%v), want non-reusable connection/timeout error", got.Code, got.IsReusable())
			}
		})
	}
}

// remote builds a remote exception chain the way urp.Conn.deliver does.
func remote(typeName string) error {
	return &urp.RemoteError{Type: &unotype.Type{Class: unotype.ClassException, Name: typeName}, Message: "boom"}
}
