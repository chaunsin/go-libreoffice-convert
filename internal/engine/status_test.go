// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"

	"github.com/chaunsin/go-libreoffice-convert/internal/urp"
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
