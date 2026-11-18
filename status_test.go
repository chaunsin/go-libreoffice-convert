// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package loconvert

import (
	"context"
	"testing"

	"github.com/chaunsin/go-libreoffice-convert/internal/engine"
)

func TestTaskStatusString(t *testing.T) {
	cases := []struct {
		status TaskStatus
		want   string
	}{
		{TaskUnknown, "unknown"},
		{TaskSucceeded, "succeeded"},
		{TaskFailed, "failed"},
		{TaskCanceled, "canceled"},
		{TaskStatus(99), "unknown"},
	}
	for _, tc := range cases {
		if got := tc.status.String(); got != tc.want {
			t.Errorf("TaskStatus(%d).String() = %q, want %q", tc.status, got, tc.want)
		}
	}
}

func TestTaskStatusOf(t *testing.T) {
	cases := []struct {
		status engine.Status
		want   TaskStatus
	}{
		{engine.StatusUnknown, TaskUnknown},
		{engine.StatusSucceeded, TaskSucceeded},
		{engine.StatusFailed, TaskFailed},
		{engine.StatusCanceled, TaskCanceled},
		{engine.Status(99), TaskUnknown},
	}
	for _, tc := range cases {
		if got := taskStatusOf(tc.status); got != tc.want {
			t.Errorf("taskStatusOf(%d) = %s, want %s", tc.status, got, tc.want)
		}
	}
}

// TestMapResultStatus checks the engine→public terminal-status projection:
// every status passes through taskStatusOf with a consistent error
// classification.
func TestMapResultStatus(t *testing.T) {
	c := &Converter{}

	cases := []struct {
		name       string
		cres       engine.Result
		wantStatus TaskStatus
		wantCode   ErrorCode
	}{
		{
			name:       "success",
			cres:       engine.Result{Source: "in.docx", Status: engine.StatusSucceeded},
			wantStatus: TaskSucceeded,
		},
		{
			name: "failed",
			cres: engine.Result{
				Status: engine.StatusFailed,
				Err:    &engine.Error{Op: engine.OpLoad, Code: engine.CodeIO, Err: engine.ErrIO},
			},
			wantStatus: TaskFailed,
			wantCode:   ErrDocumentLoad,
		},
		{
			name: "canceled",
			cres: engine.Result{
				Status: engine.StatusCanceled,
				Err:    &engine.Error{Op: engine.OpAcquire, Code: engine.CodeTimeout, Err: context.Canceled},
			},
			wantStatus: TaskCanceled,
			wantCode:   ErrCanceled,
		},
		{
			name: "unknown after dispatch",
			cres: engine.Result{
				Status: engine.StatusUnknown,
				Err:    &engine.Error{Op: engine.OpExport, Code: engine.CodeTimeout, Err: context.DeadlineExceeded},
			},
			wantStatus: TaskUnknown,
			wantCode:   ErrTimeout,
		},
		{
			name: "unclassified failure stays unknown",
			cres: engine.Result{
				Err: &engine.Error{Op: engine.OpLoad, Code: engine.CodeIO, Err: engine.ErrIO},
			},
			wantStatus: TaskUnknown,
			wantCode:   ErrDocumentLoad,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := c.mapResult(nil, tc.cres)

			if res.Status != tc.wantStatus {
				t.Errorf("Status = %s, want %s", res.Status, tc.wantStatus)
			}

			if tc.wantCode == "" {
				if res.Err != nil {
					t.Errorf("Err = %v, want nil", res.Err)
				}
				return
			}

			if !isCode(res.Err, tc.wantCode) {
				t.Errorf("Err = %v, want %s", res.Err, tc.wantCode)
			}
		})
	}
}
