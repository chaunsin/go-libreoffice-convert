// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package loconvert

import (
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/chaunsin/go-libreoffice-convert/internal/engine"
)

// Request is one conversion task (docs/design.md §8.6). The input is either a
// local path (InputPath) or a byte stream (SourceReader); the output is either
// a local path (OutputPath) or a byte stream (DestinationWriter). The engine
// detects the input type, so InputFormat is informational only.
//
// Options carries optional per-task settings. Supported keys:
//
//	"password"  string        password for an encrypted input
//	"filter"    string        exact internal FilterName (overrides format matching)
//	"readOnly"  bool          load the source read-only (zero value false; the
//	                          lo-convert CLI defaults it to true)
//	"overwrite" bool          replace an existing destination (default true);
//	                          false refuses when the destination already exists
//	"timeout"   time.Duration per-task deadline
//	"interactionHandler" InteractionHandler per-task interaction policy,
//	                     overrides Config-level WithInteractionHandler
//
// The typed fields on Request (Password, FilterName, Timeout, ReadOnly,
// Overwrite, InteractionHandler) are preferred alternatives to their map
// entries; a set typed field overrides the matching key. Unknown keys and
// mismatched value types are rejected by Convert.
type Request struct {
	InputPath    string
	OutputPath   string
	InputFormat  string
	OutputFormat string
	Options      map[string]any

	// Typed alternatives to the Options keys below. A non-zero typed value
	// wins over the matching map entry, so existing map-based callers keep
	// working while new code gets compile-time types and IDE completion.
	// Pointer bools distinguish "unset" from an explicit false.
	Password           string
	FilterName         string
	Timeout            time.Duration
	ReadOnly           *bool
	Overwrite          *bool
	InteractionHandler InteractionHandler

	// SourceReader feeds the input as a byte stream (FR-20), mutually
	// exclusive with InputPath. The bytes are staged into a private 0700 temp
	// file before LibreOffice loads them (LO only accepts file:// URLs).
	SourceReader io.Reader
	// DestinationWriter receives the validated export as a byte stream,
	// mutually exclusive with OutputPath. The export lands in the staging
	// directory first and is copied through after validation.
	DestinationWriter io.Writer

	// FilterData carries per-filter export options as name→value pairs (e.g.
	// PDF "PageRange" string, "Quality" int32). PDFExportOptions is a typed
	// helper for the common PDF case. The Go value type selects the UNO type
	// and must match the filter's declaration; nil keeps the filter defaults.
	FilterData map[string]any
	// LoadOptions adds optional MediaDescriptor load properties (name→value).
	// Hidden/MacroExecutionMode/UpdateDocMode are fixed by the engine for
	// security and cannot be overridden.
	LoadOptions map[string]any
}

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

// Result is the per-task outcome (design.md §8.7).
type Result struct {
	InputPath    string
	OutputPath   string
	InputFormat  string
	OutputFormat string
	// FilterName is the exact internal filter the engine resolved and used.
	FilterName string
	Size       int64
	// Duration is the end-to-end wall time; LoadDuration / ExportDuration
	// record the load and export stages for benchmarking (FR-06).
	Duration       time.Duration
	LoadDuration   time.Duration
	ExportDuration time.Duration
	// OutputValidated reports whether the static signature table checked the
	// output. Unregistered formats degrade to exists+non-empty and are
	// reported as false (A10).
	OutputValidated    bool
	WorkerID           string
	LibreOfficeVersion VersionInfo

	// Err is the classified per-task failure for batch/stream/iter callers
	// (nil = success). Convert also returns it directly.
	Err error
	// Status is the terminal outcome (design.md §11.3). Err == nil always
	// means TaskSucceeded. TaskUnknown means the task failed at or after the
	// storeToURL dispatch point and its effect cannot be confirmed; callers
	// should not blindly retry such tasks.
	Status TaskStatus
}

// toConverterRequest validates the public request and maps it onto the engine
// request. Validation failures are INVALID_CONFIG (design.md §13).
func (r *Request) toConverterRequest() (engine.Request, error) {
	if r == nil {
		return engine.Request{}, newError(ErrInvalidConfig, "validate", "", errors.New("nil request"))
	}

	if (r.InputPath == "") == (r.SourceReader == nil) {
		return engine.Request{}, newError(ErrInvalidConfig, "validate", "", errors.New("exactly one of InputPath or SourceReader is required"))
	}

	if (r.OutputPath == "") == (r.DestinationWriter == nil) {
		return engine.Request{}, newError(ErrInvalidConfig, "validate", "", errors.New("exactly one of OutputPath or DestinationWriter is required"))
	}

	if r.Timeout < 0 {
		return engine.Request{}, newError(ErrInvalidConfig, "validate", "", fmt.Errorf("timeout must be >= 0, got %v", r.Timeout))
	}

	out := engine.Request{
		Source:            r.InputPath,
		SourceReader:      r.SourceReader,
		Destination:       r.OutputPath,
		DestinationWriter: r.DestinationWriter,
		Format:            r.OutputFormat,
		AutoDetectFilter:  true,
		Overwrite:         true,
		FilterData:        r.FilterData,
		LoadOptions:       r.LoadOptions,
	}

	for key, value := range r.Options {
		if err := applyOption(&out, key, value); err != nil {
			return engine.Request{}, newError(ErrInvalidConfig, "validate", "", err)
		}
	}

	// Typed fields are applied last so they override the map. Unknown keys
	// were already rejected above by applyOption.
	if r.Password != "" {
		out.Password = r.Password
	}

	if r.FilterName != "" {
		out.FilterName = r.FilterName
	}

	if r.Timeout > 0 {
		out.Timeout = r.Timeout
	}

	if r.ReadOnly != nil {
		out.ReadOnly = *r.ReadOnly
	}

	if r.Overwrite != nil {
		out.Overwrite = *r.Overwrite
	}

	if r.InteractionHandler != nil {
		out.InteractionHandler = toInternalPolicy(r.InteractionHandler)
	}

	if out.Format == "" && out.FilterName == "" {
		return engine.Request{}, newError(ErrInvalidConfig, "validate", "", errors.New("OutputFormat, FilterName, or Options[\"filter\"] is required"))
	}
	return out, nil
}

func applyOption(out *engine.Request, key string, value any) error {
	switch key {
	case "password":
		s, ok := value.(string)
		if !ok {
			return fmt.Errorf("option %q must be a string, got %T", key, value)
		}

		out.Password = s
	case "filter":
		s, ok := value.(string)
		if !ok {
			return fmt.Errorf("option %q must be a string, got %T", key, value)
		}

		out.FilterName = s
	case "readOnly":
		b, ok := value.(bool)
		if !ok {
			return fmt.Errorf("option %q must be a bool, got %T", key, value)
		}

		out.ReadOnly = b
	case "overwrite":
		b, ok := value.(bool)
		if !ok {
			return fmt.Errorf("option %q must be a bool, got %T", key, value)
		}

		out.Overwrite = b
	case "timeout":
		d, ok := value.(time.Duration)
		if !ok {
			return fmt.Errorf("option %q must be a time.Duration, got %T", key, value)
		}

		if d < 0 {
			return fmt.Errorf("option %q must be >= 0, got %v", key, d)
		}

		out.Timeout = d
	case "interactionHandler":
		h, ok := value.(InteractionHandler)
		if !ok {
			return fmt.Errorf("option %q must be an InteractionHandler, got %T", key, value)
		}

		out.InteractionHandler = toInternalPolicy(h)
	default:
		return fmt.Errorf("unknown option %q", key)
	}
	return nil
}
