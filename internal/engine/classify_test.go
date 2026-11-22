// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package engine

// Unit coverage for the M6c two-layer classification fix (SPEC §5.1(2), R2):
// explicit faults keep their own class, three-state evidence wins over the
// bounded probe, and an evidence-free unreadable file stays IO.

import (
	"context"
	"errors"
	"io"
	"net"
	"testing"
	"time"

	"github.com/chaunsin/go-libreoffice-convert/internal/interaction"
	"github.com/chaunsin/go-libreoffice-convert/internal/uno"
	"github.com/chaunsin/go-libreoffice-convert/internal/urp"
	"github.com/chaunsin/go-libreoffice-convert/internal/worker"
)

func TestClassifyLoadFailure(t *testing.T) {
	encryptedZip := writeZip(t, map[string]string{
		"META-INF/manifest.xml": `<manifest:file-entry encryption-data="x"/>`,
	})
	plainZip := writeZip(t, map[string]string{"readme.txt": "hello"})

	encryptedHandler := handlerWithEvidence(t, 1) // PASSWORD_ENTER
	wrongHandler := handlerWithEvidence(t, 2)     // PASSWORD_REENTER

	loadAborted := uno.ErrLoadAborted
	passwordRemote := &urp.RemoteError{Type: &urp.Type{
		Class: urp.ClassException,
		Name:  "com.sun.star.task.DocumentPasswordRequest",
	}}

	c := &Converter{}
	cases := []struct {
		name        string
		err         error
		path        string
		handler     *interaction.Handler
		want        error
		passthrough bool
	}{
		{"canceled", context.Canceled, encryptedZip, encryptedHandler, nil, true},
		{"deadline", context.DeadlineExceeded, encryptedZip, encryptedHandler, nil, true},
		{"worker closed", worker.ErrClosed, encryptedZip, encryptedHandler, nil, true},
		{"urp closed", urp.ErrClosed, encryptedZip, encryptedHandler, nil, true},
		{"eof", io.EOF, encryptedZip, encryptedHandler, nil, true},
		{"unexpected eof", io.ErrUnexpectedEOF, encryptedZip, encryptedHandler, nil, true},
		{"net op error", &net.OpError{Op: "read", Err: io.EOF}, encryptedZip, encryptedHandler, nil, true},
		{"password exception already recognized", passwordRemote, encryptedZip, encryptedHandler, nil, true},
		{"evidence encrypted", loadAborted, plainZip, encryptedHandler, errEncryptedEvidence, false},
		{"evidence wrong password", loadAborted, plainZip, wrongHandler, ErrWrongPassword, false},
		{"no evidence but encrypted container", loadAborted, encryptedZip, nil, errEncryptedEvidence, false},
		{"no evidence and plain container", loadAborted, plainZip, nil, nil, true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := c.classifyLoadFailure(tc.err, tc.path, tc.handler)
			if tc.passthrough {
				if !errors.Is(got, tc.err) {
					t.Fatalf("must pass through unchanged: got %v, want %v", got, tc.err)
				}
				return
			}

			if !errors.Is(got, tc.want) {
				t.Fatalf("got %v, want errors.Is(..., %v)", got, tc.want)
			}
		})
	}
}

func TestIsExplicitLoadFault(t *testing.T) {
	explicit := []error{
		context.Canceled, context.DeadlineExceeded,
		worker.ErrClosed, urp.ErrClosed, io.EOF, io.ErrUnexpectedEOF,
		sampleNetError(), samplePasswordRemote(),
	}
	for _, err := range explicit {
		if !isExplicitLoadFault(err) {
			t.Errorf("expected explicit fault: %v", err)
		}
	}

	for _, err := range []error{uno.ErrLoadAborted, errors.New("plain load failure")} {
		if isExplicitLoadFault(err) {
			t.Errorf("unexpected explicit fault: %v", err)
		}
	}
}

func sampleNetError() error { return &net.OpError{Op: "write", Err: io.ErrClosedPipe} }

func samplePasswordRemote() error {
	return &urp.RemoteError{Type: &urp.Type{Class: urp.ClassException, Name: "com.sun.star.task.PasswordRequest"}}
}

type classifyCaller struct {
	mode    int32
	replies chan struct{}
}

func (c *classifyCaller) Call(_ context.Context, _ string, _ *urp.Type, m *urp.Method, _ []any) (any, []any, error) {
	switch m {
	case uno.GetRequest:
		st := &urp.Struct{
			Type:   uno.DocumentPasswordRequest2,
			Values: []any{"msg", urp.Interface{}, int32(3), c.mode, "file:///x", false},
		}
		return urp.Any{Type: uno.DocumentPasswordRequest2, Value: st}, nil, nil
	case uno.GetContinuations:
		return []any{urp.Interface{OID: "c1", Type: uno.XInteractionAbort}}, nil, nil
	case urp.MethodQueryInterface:
		return urp.Any{Type: urp.TypeVoid, Value: nil}, nil, nil
	default:
		return nil, nil, nil
	}
}

func (c *classifyCaller) SendReplyAsync(_ string, _ *urp.Method, _ any, _ bool) error {
	select {
	case c.replies <- struct{}{}:
	default:
	}
	return nil
}

func handlerWithEvidence(t *testing.T, mode int32) *interaction.Handler {
	t.Helper()

	fc := &classifyCaller{mode: mode, replies: make(chan struct{}, 4)}
	h := interaction.NewHandler(context.Background(), fc, interaction.AbortAllHandler{}, nil)
	t.Cleanup(h.Close)

	call := &urp.IncomingCall{
		TID: "classify", OID: "exported", Iface: uno.XInteractionHandler,
		Method: uno.Handle, FunctionID: 3,
		Args: []any{urp.Interface{OID: "req", Type: uno.XInteractionRequest}},
	}
	if _, err := h.Handle(call); err != nil {
		t.Fatalf("Handle: %v", err)
	}

	select {
	case <-fc.replies:
	case <-time.After(5 * time.Second):
		t.Fatal("deferred reply never written")
	}
	return h
}
