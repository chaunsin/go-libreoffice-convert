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
	"testing"
	"time"

	"github.com/chaunsin/go-libreoffice-convert/internal/interaction"
	"github.com/chaunsin/go-libreoffice-convert/internal/uno"
	"github.com/chaunsin/go-libreoffice-convert/internal/urp"
	"github.com/chaunsin/go-libreoffice-convert/internal/worker"
)

func TestStatusString(t *testing.T) {
	cases := []struct {
		status Status
		want   string
	}{
		{StatusUnknown, "unknown"},
		{StatusSucceeded, "succeeded"},
		{StatusFailed, "failed"},
		{StatusCanceled, "canceled"},
		{Status(4), "unknown"},
		{Status(255), "unknown"},
	}

	for _, tc := range cases {
		if got := tc.status.String(); got != tc.want {
			t.Errorf("Status(%d).String() = %q, want %q", tc.status, got, tc.want)
		}
	}
}

func TestTaskStatus(t *testing.T) {
	// Causes whose Code is in the uncertain set: Unknown once the export was
	// dispatched, Failed/Canceled before it.
	uncertainCauses := []struct {
		name  string
		cause error
		pre   Status
		post  Status
	}{
		{"deadline", context.DeadlineExceeded, StatusFailed, StatusUnknown},
		{"canceled", context.Canceled, StatusCanceled, StatusUnknown},
		{"connection", fmt.Errorf("uno: storeToURL: %w", urp.ErrClosed), StatusFailed, StatusUnknown},
		{"protocol", urp.MarkProtocol(errors.New("urp: malformed reply")), StatusFailed, StatusUnknown},
		{"close veto", remote("com.sun.star.util.CloseVetoException"), StatusFailed, StatusUnknown},
	}

	// Deterministic failures stay Failed at every stage, even after dispatch.
	certainCauses := []struct {
		name  string
		cause error
	}{
		{"watchdog output invalid", fmt.Errorf("%w: output exceeds %d bytes", ErrOutputInvalid, 1<<20)},
		{"output empty", fmt.Errorf("%w: export is empty", ErrOutputInvalid)},
		{"remote io", remote("com.sun.star.io.IOException")},
		{"local io", &os.PathError{Op: "rename", Path: "/x", Err: errors.New("nope")}},
		{"internal", errors.New("mysterious")},
		{"queue full", ErrQueueFull},
		{"encrypted", remote("com.sun.star.task.PasswordRequest")},
	}

	type tc struct {
		name       string
		op         string
		cause      error
		dispatched bool
		want       Status
	}

	cases := make([]tc, 0, (2*len(uncertainCauses)+len(certainCauses))*3+5*4+2)

	for _, op := range []string{OpExport, OpClose, OpFinalize} {
		for _, uc := range uncertainCauses {
			cases = append(cases,
				tc{op + "/" + uc.name + "/pre", op, uc.cause, false, uc.pre},
				tc{op + "/" + uc.name + "/post", op, uc.cause, true, uc.post},
			)
		}

		for _, cc := range certainCauses {
			cases = append(cases, tc{op + "/" + cc.name + "/post", op, cc.cause, true, StatusFailed})
		}
	}

	// Before the export stage the op itself is never uncertain, so a timeout
	// stays Failed and a cancel stays Canceled even with the flag set.
	for _, op := range []string{OpStage, OpAcquire, OpLoad, OpFilter, OpValidate} {
		cases = append(cases,
			tc{op + "/deadline/post", op, context.DeadlineExceeded, true, StatusFailed},
			tc{op + "/canceled/pre", op, context.Canceled, false, StatusCanceled},
			tc{op + "/canceled/post", op, context.Canceled, true, StatusCanceled},
			tc{op + "/connection/post", op, fmt.Errorf("uno: load: %w", urp.ErrClosed), true, StatusFailed},
		)
	}

	cases = append(cases,
		tc{"nil/pre", OpExport, nil, false, StatusSucceeded},
		tc{"nil/post", OpExport, nil, true, StatusSucceeded},
	)

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := taskStatus(c.op, c.dispatched, classify(c.op, "src.docx", c.cause))
			if got != c.want {
				t.Fatalf("taskStatus(%s, %v, %v) = %s, want %s", c.op, c.dispatched, c.cause, got, c.want)
			}
		})
	}
}

func TestTaskStatusCanceledThroughChainedError(t *testing.T) {
	// classify wraps context.Canceled in chainedError (Unwrap() []error);
	// errors.Is must traverse both branches for the Canceled mapping to work.
	classified := classify(OpAcquire, "", context.Canceled)

	if !errors.Is(classified, context.Canceled) {
		t.Fatalf("context.Canceled lost from the chain: %v", classified)
	}

	if got := taskStatus(OpAcquire, false, classified); got != StatusCanceled {
		t.Fatalf("taskStatus = %s, want canceled", got)
	}
}

func TestClassifyLoadFailure(t *testing.T) {
	var (
		encryptedZip     = writeZip(t, map[string]string{"META-INF/manifest.xml": `<manifest:file-entry encryption-data="x"/>`})
		plainZip         = writeZip(t, map[string]string{"readme.txt": "hello"})
		encryptedHandler = handlerWithEvidence(t, 1) // PASSWORD_ENTER
		wrongHandler     = handlerWithEvidence(t, 2) // PASSWORD_REENTER
		loadAborted      = uno.ErrLoadAborted
		passwordRemote   = &urp.RemoteError{Type: &urp.Type{
			Class: urp.ClassException,
			Name:  "com.sun.star.task.DocumentPasswordRequest",
		}}
		c = &Converter{}
	)

	cases := []struct {
		name        string
		err         error
		path        string
		handler     *interaction.Interaction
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

func handlerWithEvidence(t *testing.T, mode int32) *interaction.Interaction {
	t.Helper()

	fc := &classifyCaller{mode: mode, replies: make(chan struct{}, 4)}
	h := interaction.NewInteraction(context.Background(), fc, interaction.AbortAllHandler{}, nil)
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
