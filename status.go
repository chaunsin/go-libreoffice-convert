// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package loconvert

import "github.com/chaunsin/go-libreoffice-convert/internal/engine"

// TaskStatus is the terminal outcome of one conversion task (design.md §11.3).
// Only terminal states are exposed: queued/running are not observable through
// the synchronous Convert/Batch/Stream API. Unknown is the zero value so an
// unclassified result stays conservative.
type TaskStatus uint8

const (
	TaskUnknown TaskStatus = iota
	TaskSucceeded
	TaskFailed
	TaskCanceled
)

func (s TaskStatus) String() string {
	switch s {
	case TaskSucceeded:
		return "succeeded"
	case TaskFailed:
		return "failed"
	case TaskCanceled:
		return "canceled"
	default:
		return "unknown"
	}
}

// taskStatusOf maps the engine terminal status 1:1 onto the public enum;
// unrecognized values stay conservative (TaskUnknown).
func taskStatusOf(s engine.Status) TaskStatus {
	switch s {
	case engine.StatusSucceeded:
		return TaskSucceeded
	case engine.StatusFailed:
		return TaskFailed
	case engine.StatusCanceled:
		return TaskCanceled
	default:
		return TaskUnknown
	}
}
