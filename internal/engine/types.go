// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"io"
	"time"

	"github.com/chaunsin/go-libreoffice-convert/internal/interaction"
	"github.com/chaunsin/go-libreoffice-convert/internal/uno"
)

// Request is one conversion task (FR-03).
//
// Zero-value notes (Go has no optional fields):
//   - AutoDetectFilter is false in a literal Request; set it to true (or a
//     FilterName) or Convert rejects the request (FR-04 rule 2a). Most
//     callers want AutoDetectFilter: true.
//   - ReadOnly passes the ReadOnly load property to LibreOffice as given.
//     Loading editable may create LibreOffice lock files next to the source;
//     the SDK never writes back to the source either way.
type Request struct {
	// Source and Destination are local paths (D3). Both are mutually
	// exclusive with the stream fields: exactly one of Source/SourceReader
	// and one of Destination/DestinationWriter must be set.
	Source      string
	Destination string
	// SourceReader uses a private staging directory by default. DirectStream
	// and TransferFiles deliver a bounded in-memory input via UNO callbacks.
	SourceReader io.Reader
	// DestinationWriter receives the validated file or in-memory export.
	DestinationWriter io.Writer

	// Format is the user-facing target format (".PDF", " PDF ", "pdf" are
	// equivalent). It participates in capability-table matching and output
	// signature selection only, never used as a Filter name (D4). Optional when
	// FilterName is empty and Destination has a file extension (inferred from
	// it, and validated for consistency when both are given); required with
	// DestinationWriter unless FilterName is set.
	Format string
	// FilterName optionally forces an exact internal Filter name (FR-04
	// priority 1).
	FilterName string

	// ReadOnly is passed through as the ReadOnly load property.
	ReadOnly bool
	// Password is the per-request password for an encrypted document. It is
	// passed to LibreOffice as the MediaDescriptor.Password load property;
	// decryption happens inside the office process, never in the SDK. The
	// property is built per task, so each batch item or streamed request can
	// use a different password. An empty
	// password leaves the property out (encrypted inputs then fail with
	// ErrEncryptedDocument). The SDK does not log, persist or cache it.
	Password string
	// Overwrite permits replacing an existing destination (spec §3.1). When
	// false, a path-mode destination that already exists is refused with
	// ErrInvalidRequest instead of being replaced; the converter-owned export
	// temp file is always replaced regardless. The root SDK defaults this to
	// true when the root request leaves it unset. DestinationWriter mode has no
	// destination path, so the flag does not apply there.
	Overwrite bool
	// Timeout is the L2 per-request deadline; the effective deadline is the
	// strictest of L1 ctx, L2 Timeout and L3 WorkerTimeout (A9). Zero
	// disables the L2 layer.
	Timeout time.Duration
	// AutoDetectFilter enables Format-based Filter resolution (FR-04).
	AutoDetectFilter bool
	DirectStream     bool
	ExtractText      bool

	// FilterData carries per-filter export options as name→value pairs, encoded
	// into storeToURL's FilterData (sequence<PropertyValue>). Keys and value
	// types are filter-specific (e.g. PDF "PageRange" string, "Quality" int32;
	// filter/source/pdf/pdfexport.cxx, commit 34554da). The Go type selects the
	// UNO type, so it must match the filter's declaration. nil keeps defaults.
	FilterData map[string]any
	// LoadOptions adds optional MediaDescriptor load properties (name→value).
	// The engine fixes Hidden/MacroExecutionMode/UpdateDocMode for security and
	// rejects overriding them (along with OpenFlags). Request- and source-owned
	// keys (Password, ReadOnly, InteractionHandler, InputStream, Stream, URL,
	// FileName, EncryptionData) are rejected here too so the wire never carries
	// conflicting duplicates.
	LoadOptions map[string]any
	// StoreOptions adds optional top-level MediaDescriptor properties for
	// storeToURL (e.g. FilterOptions, SelectionOnly, NoThumbnail). Keys owned by
	// typed Request fields or the converter's staged-output and validation
	// contract (FilterName, Overwrite, FilterData, InteractionHandler, URL,
	// FileName, ExportDirectory, OutputStream, StreamForOutput, InputStream,
	// Stream, AsTemplate, SaveTo, SaveACopy, CopyStreamIfPossible, Unpacked,
	// Password, PasswordToModify, ModifyPasswordInfo, EncryptionData,
	// EncryptFile, DocumentOpenPassword) are
	// rejected before URP traffic.
	StoreOptions map[string]any

	// InteractionHandler is the per-task interaction policy (SPEC M6b Q1). When
	// non-nil it overrides the Config-level default and causes the engine to
	// export a fresh XInteractionHandler for this task. nil means "use the
	// config default" (which itself defaults to no export = v1.0 behavior).
	InteractionHandler interaction.Policy
}

// Status is the terminal outcome of one task. Unknown is the zero value so an
// unclassified result stays conservative.
type Status uint8

const (
	StatusUnknown Status = iota
	StatusSucceeded
	StatusFailed
	StatusCanceled
)

func (s Status) String() string {
	switch s {
	case StatusSucceeded:
		return "succeeded"
	case StatusFailed:
		return "failed"
	case StatusCanceled:
		return "canceled"
	default:
		return "unknown"
	}
}

// Result is the per-task outcome. Result.Err is nil exactly when the task
// succeeded (A6); Convert also returns the error directly.
type Result struct {
	Source      string
	Destination string
	Format      string
	FilterName  string

	// Duration is the end-to-end wall time including staging, worker wait
	// and validation; LoadDuration / ExportDuration record the load and
	// export stages for benchmarking (FR-06).
	Duration       time.Duration
	LoadDuration   time.Duration
	ExportDuration time.Duration

	// Size is the exported byte count.
	Size int64
	Text []TextSection
	// Worker is the endpoint of the Worker that ran the task. It is empty when
	// the task failed before a Worker was acquired.
	Worker string
	// Version and BuildID come from this attempt's worker capability snapshot.
	Version string
	BuildID string
	// OutputValidated reports whether the static signature table checked the
	// output. Unregistered formats degrade to exists+non-empty and are
	// reported as false (A10).
	OutputValidated bool

	// Err is the classified failure for batch/stream callers (nil = success).
	Err error
	// Status is the terminal outcome. Err == nil always means StatusSucceeded;
	// StatusUnknown marks a failure at or after the storeToURL dispatch point
	// whose effect cannot be confirmed (design.md §11.3).
	Status Status
	// retryBeforeDispatch is set only for a confirmed dead leased connection
	// before any task request, never inferred from the public outcome.
	retryBeforeDispatch bool
}

// TextSection is a value view of a document section.
type TextSection = uno.TextSection

// RuntimeInfo describes the connected LibreOffice Runtime (FR-14).
type RuntimeInfo struct {
	ProductName string
	Version     string
	// BuildID and Platform are present only when their source is known.
	BuildID  string
	Platform string
	Endpoint string
}

// FilterView is one capability-table record (FR-14): the flags Import /
// Export / Default mirror the LibreOffice filter bits, Extensions comes from
// the TypeDetection join.
type FilterView struct {
	Name            string
	UIName          string
	DocumentService string
	Type            string
	Import          bool
	Export          bool
	Default         bool
	Extensions      []string
}

// Capabilities is the public snapshot view. It is always backed by the same
// immutable snapshot the conversion path uses (FR-14: no second truth).
type Capabilities struct {
	ProductName string
	Version     string
	BuildID     string
	Platform    string
	// Endpoint is the Worker the snapshot was taken from.
	Endpoint    string
	ConnectedAt time.Time
	Filters     []FilterView
}

// capabilitiesView converts the uno snapshot plus its owning worker.
func capabilitiesView(worker string, connectedAt time.Time, caps *uno.Capabilities) *Capabilities {
	if caps == nil {
		return nil
	}

	rt := caps.Runtime()
	filters := caps.Filters()

	out := &Capabilities{
		ProductName: rt.ProductName,
		Version:     rt.Version,
		BuildID:     rt.BuildID,
		Platform:    rt.Platform,
		Endpoint:    worker,
		ConnectedAt: connectedAt,
		Filters:     make([]FilterView, 0, len(filters)),
	}

	for _, f := range filters {
		out.Filters = append(out.Filters, FilterView{
			Name:            f.Name,
			UIName:          f.UIName,
			DocumentService: f.DocumentService,
			Type:            f.Type,
			Import:          f.Flags&uno.FilterImport != 0,
			Export:          f.Flags&uno.FilterExport != 0,
			Default:         f.Flags&uno.FilterDefault != 0,
			Extensions:      f.Extensions,
		})
	}
	return out
}
