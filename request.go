// Copyright (c) 2024-2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package loconvert

import (
	"errors"
	"fmt"
	"time"

	"github.com/chaunsin/go-libreoffice-convert/internal/engine"
)

// Request is one conversion task (docs/design.md §8.6). v1.0 converts between
// local file paths; the engine detects the input type, so InputFormat is
// informational only.
//
// Options carries optional per-task settings. Supported keys:
//
//	"password"  string        password for an encrypted input
//	"filter"    string        exact internal FilterName (overrides format matching)
//	"readOnly"  bool          load the source read-only
//	"overwrite" bool          accepted for spec compatibility; currently no
//	                          effect (the destination is always replaced)
//	"timeout"   time.Duration per-task deadline
//
// Unknown keys and mismatched value types are rejected by Convert.
type Request struct {
	InputPath    string
	OutputPath   string
	InputFormat  string
	OutputFormat string
	Options      map[string]any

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

// Result is the per-task outcome (design.md §8.7).
type Result struct {
	InputPath          string
	OutputPath         string
	InputFormat        string
	OutputFormat       string
	Size               int64
	Duration           time.Duration
	WorkerID           string
	LibreOfficeVersion VersionInfo

	// Err is the classified per-task failure for batch/stream/iter callers
	// (nil = success). Convert also returns it directly.
	Err error
}

// toConverterRequest validates the public request and maps it onto the engine
// request. Validation failures are INVALID_CONFIG (design.md §13).
func toConverterRequest(req *Request) (engine.Request, error) {
	if req == nil {
		return engine.Request{}, newError(ErrInvalidConfig, "validate", "", errors.New("nil request"))
	}

	if req.InputPath == "" {
		return engine.Request{}, newError(ErrInvalidConfig, "validate", "", errors.New("InputPath is required"))
	}

	if req.OutputPath == "" {
		return engine.Request{}, newError(ErrInvalidConfig, "validate", "", errors.New("OutputPath is required"))
	}

	out := engine.Request{
		Source:           req.InputPath,
		Destination:      req.OutputPath,
		Format:           req.OutputFormat,
		AutoDetectFilter: true,
		FilterData:       req.FilterData,
		LoadOptions:      req.LoadOptions,
	}

	for key, value := range req.Options {
		if err := applyOption(&out, key, value); err != nil {
			return engine.Request{}, newError(ErrInvalidConfig, "validate", "", err)
		}
	}

	if out.Format == "" && out.FilterName == "" {
		return engine.Request{}, newError(ErrInvalidConfig, "validate", "", errors.New("OutputFormat or Options[\"filter\"] is required"))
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

		out.Timeout = d
	default:
		return fmt.Errorf("unknown option %q", key)
	}
	return nil
}
