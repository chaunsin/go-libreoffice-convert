// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package loconvert

import (
	"errors"
	"fmt"
	"io"
	"maps"
	"strings"
	"time"

	"github.com/chaunsin/go-libreoffice-convert/internal/engine"
)

// Request is one conversion task (docs/design.md §8.6). The input is either a
// local path (InputPath) or a byte stream (SourceReader); the output is either
// a local path (OutputPath) or a byte stream (DestinationWriter). The engine
// detects the input type, so InputFormat is informational only.
//
// Output format selection follows FilterName > OutputFormat > OutputPath file
// extension. When FilterName is set it alone determines the export filter and
// OutputFormat is optional. When FilterName is empty, OutputFormat may be
// omitted if OutputPath has a file extension (e.g. "report.pdf" implies pdf);
// if both are given their normalized forms must match or validation fails with
// ErrInvalidConfig. OutputPath without a usable extension (including stream
// mode via DestinationWriter) requires at least one of OutputFormat or
// FilterName.
//
// The typed fields on Request control the SDK's common per-task behavior.
// LoadOptions carries open-ended LibreOffice load properties. StoreOptions
// carries open-ended top-level LibreOffice store properties. FilterData carries
// filter-specific export properties. These maps preserve access to properties
// added by newer LibreOffice versions without expanding the root API for every
// filter or office release.
type Request struct {
	InputPath   string
	OutputPath  string
	InputFormat string
	// OutputFormat is the target format extension (e.g. "pdf", ".docx"; case
	// and leading dots are ignored). Optional when FilterName is set or
	// OutputPath carries a non-conflicting file extension.
	OutputFormat string

	// Per-task typed controls. ReadOnly and Overwrite both default to true when
	// nil; pointer bools distinguish "unset" from an explicit false (e.g.
	// new(false)). Timeout must be >= 0; zero disables the per-task L2 deadline.
	Password           string
	FilterName         string
	Timeout            time.Duration
	ReadOnly           *bool
	Overwrite          *bool
	InteractionHandler InteractionHandler

	// SourceReader feeds the input as a byte stream (FR-20), mutually
	// exclusive with InputPath. By default the SDK stages it in a private
	// directory. DirectStream and Remote.TransferFiles buffer it in memory.
	SourceReader io.Reader
	// DestinationWriter receives the validated export as a byte stream,
	// mutually exclusive with OutputPath. The SDK writes it in BufferSize
	// chunks after closing the document and validating the export.
	DestinationWriter io.Writer
	// DirectStream uses UNO stream callbacks in place of the file-backed
	// channel. Supply both SourceReader and DestinationWriter. The input and
	// validated output are buffered within the configured size limits.
	DirectStream bool

	// FilterData carries per-filter export options as name→value pairs (e.g.
	// PDF "PageRange" string, "Quality" int32). PDFExportOptions is a typed
	// helper for the common PDF case. The Go value type selects the UNO type
	// and must match the filter's declaration; nil keeps the filter defaults.
	FilterData map[string]any
	// LoadOptions adds optional MediaDescriptor load properties (name→value).
	// Hidden/MacroExecutionMode/UpdateDocMode/OpenFlags are fixed by the engine
	// for security, and request-/source-owned keys (Password, ReadOnly,
	// InteractionHandler, InputStream, Stream, URL, FileName, EncryptionData)
	// are rejected.
	LoadOptions map[string]any
	// StoreOptions adds optional top-level MediaDescriptor store properties
	// such as FilterOptions, SelectionOnly or NoThumbnail. FilterName,
	// Overwrite, FilterData, InteractionHandler, output-target properties, and
	// document-encryption keys owned by the SDK are rejected to preserve the
	// staged-output and validation contract.
	StoreOptions map[string]any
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
	OutputValidated bool
	WorkerID        string
	// LibreOfficeVersion describes the worker identified by WorkerID. An
	// outcome without a worker carries the converter's version snapshot.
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
	return r.toEngineRequest(false)
}

func (r *Request) toEngineRequest(extract bool) (engine.Request, error) {
	if r == nil {
		return engine.Request{}, newError(ErrInvalidConfig, "validate", "", errors.New("nil request"))
	}

	if (r.InputPath == "") == (r.SourceReader == nil) {
		return engine.Request{}, newError(ErrInvalidConfig, "validate", "", errors.New("exactly one of InputPath or SourceReader is required"))
	}

	if !extract && (r.OutputPath == "") == (r.DestinationWriter == nil) {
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
		DirectStream:      r.DirectStream,
		ExtractText:       extract,
		Format:            r.OutputFormat,
		FilterName:        r.FilterName,
		Password:          r.Password,
		Timeout:           r.Timeout,
		AutoDetectFilter:  true,
		ReadOnly:          true,
		Overwrite:         true,
		FilterData:        maps.Clone(r.FilterData),
		LoadOptions:       maps.Clone(r.LoadOptions),
		StoreOptions:      maps.Clone(r.StoreOptions),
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

	if !extract {
		if out.FilterName != "" {
			if strings.TrimSpace(out.FilterName) != out.FilterName {
				return engine.Request{}, newError(
					ErrInvalidConfig, "validate", "",
					fmt.Errorf("%w: FilterName has surrounding whitespace", engine.ErrInvalidRequest),
				)
			}
		} else {
			format, err := engine.ResolveFormat(r.OutputFormat, r.OutputPath)
			if err != nil {
				return engine.Request{}, newError(ErrInvalidConfig, "validate", "", err)
			}

			out.Format = format
		}
	}

	if err := engine.ValidatePropertyMaps(out); err != nil {
		return engine.Request{}, newError(ErrInvalidConfig, "validate", "", err)
	}

	return out, nil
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
