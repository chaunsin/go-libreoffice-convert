// Copyright (c) 2026-2027 chaunsin
// SPDX-License-Identifier: Apache-2.0

package loconvert

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/chaunsin/go-libreoffice-convert/internal/engine"
)

func TestToConverterRequest(t *testing.T) {
	req := &Request{
		InputPath:    "in.docx",
		OutputPath:   "out.pdf",
		InputFormat:  "docx",
		OutputFormat: "pdf",
		Password:     "secret",
		FilterName:   "writer_pdf_Export",
		ReadOnly:     new(true),
		Overwrite:    new(true),
		Timeout:      5 * time.Second,
		StoreOptions: map[string]any{
			"FilterOptions": "UTF8,LF",
		},
	}

	creq, err := req.toConverterRequest()
	if err != nil {
		t.Fatalf("toConverterRequest: %v", err)
	}

	if creq.Source != "in.docx" || creq.Destination != "out.pdf" || creq.Format != "pdf" {
		t.Fatalf("paths/format = %+v", creq)
	}

	if creq.Password != "secret" || creq.FilterName != "writer_pdf_Export" {
		t.Fatalf("password/filter = %+v", creq)
	}

	if !creq.ReadOnly || !creq.Overwrite || !creq.AutoDetectFilter {
		t.Fatalf("flags = %+v", creq)
	}

	if creq.Timeout != 5*time.Second || creq.StoreOptions["FilterOptions"] != "UTF8,LF" {
		t.Fatalf("timeout = %v", creq.Timeout)
	}
}

func TestToConverterRequestOptionalOutputFormat(t *testing.T) {
	cases := []struct {
		name       string
		req        *Request
		wantFormat string
		wantErr    bool
	}{
		{
			name:       "infer from OutputPath extension",
			req:        &Request{InputPath: "in.docx", OutputPath: "report.pdf"},
			wantFormat: "pdf",
		},
		{
			name:       "infer normalizes uppercase extension",
			req:        &Request{InputPath: "in.docx", OutputPath: "report.DOCX"},
			wantFormat: "docx",
		},
		{
			name:       "explicit format matching extension is normalized",
			req:        &Request{InputPath: "in.docx", OutputPath: "report.pdf", OutputFormat: " .PDF "},
			wantFormat: "pdf",
		},
		{
			name:       "explicit format with extensionless OutputPath",
			req:        &Request{InputPath: "in.docx", OutputPath: "report-noext", OutputFormat: "pdf"},
			wantFormat: "pdf",
		},
		{
			name:       "FilterName with extensionless OutputPath",
			req:        &Request{InputPath: "in.docx", OutputPath: "report-noext", FilterName: "writer_pdf_Export"},
			wantFormat: "",
		},
		{
			name:       "FilterName skips conflict check with OutputPath extension",
			req:        &Request{InputPath: "in.docx", OutputPath: "report.docx", FilterName: "writer_pdf_Export"},
			wantFormat: "",
		},
		{
			name:       "FilterName skips conflict check with explicit OutputFormat",
			req:        &Request{InputPath: "in.docx", OutputPath: "report.docx", OutputFormat: "pdf", FilterName: "writer_pdf_Export"},
			wantFormat: "pdf",
		},
		{
			name:       "DestinationWriter with FilterName only",
			req:        &Request{InputPath: "in.docx", DestinationWriter: io.Discard, FilterName: "writer_pdf_Export"},
			wantFormat: "",
		},
		{
			name:       "DestinationWriter with explicit OutputFormat",
			req:        &Request{InputPath: "in.docx", DestinationWriter: io.Discard, OutputFormat: "pdf"},
			wantFormat: "pdf",
		},
		{
			name:       "dotfile OutputPath without format fails",
			req:        &Request{InputPath: "in.docx", OutputPath: ".hidden"},
			wantFormat: "",
			wantErr:    true,
		},
		{
			name:       "extensionless OutputPath without format or FilterName fails",
			req:        &Request{InputPath: "in.docx", OutputPath: "noext"},
			wantFormat: "",
			wantErr:    true,
		},
		{
			name:       "DestinationWriter without format or FilterName fails",
			req:        &Request{InputPath: "in.docx", DestinationWriter: io.Discard},
			wantFormat: "",
			wantErr:    true,
		},
		{
			name:       "conflicting OutputFormat and OutputPath extension fails",
			req:        &Request{InputPath: "in.docx", OutputPath: "out.docx", OutputFormat: "pdf"},
			wantFormat: "",
			wantErr:    true,
		},
		{
			name:       "dot-only OutputFormat with extension OutputPath fails",
			req:        &Request{InputPath: "in.docx", OutputPath: "out.pdf", OutputFormat: "."},
			wantFormat: "",
			wantErr:    true,
		},
		{
			name:       "trailing slash OutputPath treated as extensionless",
			req:        &Request{InputPath: "in.docx", OutputPath: "dir.pdf/"},
			wantFormat: "",
			wantErr:    true,
		},
		{
			name:       "whitespace-only FilterName fails fast",
			req:        &Request{InputPath: "in.docx", OutputPath: "out.pdf", FilterName: "   "},
			wantFormat: "",
			wantErr:    true,
		},
		{
			name:       "padded FilterName fails fast",
			req:        &Request{InputPath: "in.docx", OutputPath: "out.pdf", FilterName: " writer_pdf_Export "},
			wantFormat: "",
			wantErr:    true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			creq, err := tc.req.toConverterRequest()
			if tc.wantErr {
				if !errors.Is(err, &Error{Code: ErrInvalidConfig}) {
					t.Fatalf("error = %v, want INVALID_CONFIG", err)
				}

				var pubErr *Error
				if !errors.As(err, &pubErr) || pubErr.Op != "validate" {
					t.Fatalf("error metadata = %+v, want Op=validate", pubErr)
				}
				return
			}

			if err != nil {
				t.Fatalf("toConverterRequest: %v", err)
			}

			if creq.Format != tc.wantFormat {
				t.Fatalf("Format = %q, want %q", creq.Format, tc.wantFormat)
			}
		})
	}

	t.Run("ExtractText ignores missing or conflicting output format", func(t *testing.T) {
		for _, req := range []*Request{
			{InputPath: "in.docx"},
			{InputPath: "in.docx", OutputPath: "out.docx", OutputFormat: "pdf"},
		} {
			creq, err := req.toEngineRequest(true)
			if err != nil || !creq.ExtractText || creq.Format != req.OutputFormat {
				t.Fatalf("extract request = %+v, err=%v, want Format=%q", creq, err, req.OutputFormat)
			}
		}
	})

	t.Run("ConvertBatch with all items invalid skips engine and preserves order", func(t *testing.T) {
		c := &Converter{} // nil engine: len(creqs)==0 must avoid dispatch.
		reqs := []*Request{
			{InputPath: "in1.docx", OutputPath: "b.docx", OutputFormat: "pdf"},
			{InputPath: "in2.docx", OutputPath: "noext"},
			{InputPath: "in3.docx", DestinationWriter: io.Discard},
		}

		results, err := c.ConvertBatch(context.Background(), reqs)
		if err != nil || len(results) != len(reqs) {
			t.Fatalf("ConvertBatch = (len=%d, err=%v), want %d results and nil error", len(results), err, len(reqs))
		}

		for i, res := range results {
			if res == nil || !errors.Is(res.Err, &Error{Code: ErrInvalidConfig}) || res.Status != TaskFailed {
				t.Fatalf("results[%d] = %+v (Err=%v), want TaskFailed with INVALID_CONFIG", i, res, res.Err)
			}

			if res.InputPath != reqs[i].InputPath || res.OutputPath != reqs[i].OutputPath {
				t.Fatalf("results[%d] paths = (%q, %q), want input order from %q", i, res.InputPath, res.OutputPath, reqs[i].InputPath)
			}
		}
	})

	t.Run("Convert returns nil result and INVALID_CONFIG on conflict", func(t *testing.T) {
		c := &Converter{}

		res, err := c.Convert(context.Background(), &Request{InputPath: "in.docx", OutputPath: "out.docx", OutputFormat: "pdf"})
		if res != nil || !errors.Is(err, &Error{Code: ErrInvalidConfig}) {
			t.Fatalf("Convert conflict = res=%+v err=%v, want nil result and INVALID_CONFIG", res, err)
		}
	})
}

func TestToConverterRequestFilterOnly(t *testing.T) {
	req := &Request{InputPath: "in", OutputPath: "out", FilterName: "writer_pdf_Export"}
	if _, err := req.toConverterRequest(); err != nil {
		t.Fatalf("filter-only request rejected: %v", err)
	}
}

// TestToConverterRequestOverwriteDefault verifies the root SDK default and
// explicit typed overrides.
func TestToConverterRequestOverwriteDefault(t *testing.T) {
	base := func(overwrite *bool) engine.Request {
		creq, err := (&Request{InputPath: "in", OutputPath: "out", OutputFormat: "pdf", Overwrite: overwrite}).toConverterRequest()
		if err != nil {
			t.Fatalf("toConverterRequest: %v", err)
		}
		return creq
	}

	if !base(nil).Overwrite {
		t.Fatal("absent overwrite option must default to true")
	}

	if !base(new(true)).Overwrite {
		t.Fatal("overwrite=true not mapped")
	}

	if base(new(false)).Overwrite {
		t.Fatal("overwrite=false not mapped")
	}
}

// TestToConverterRequestReadOnlyDefault verifies A4: the root SDK defaults
// ReadOnly to true (matching the CLI and design.md §14.1), while explicit
// false via the typed field loads editable.
func TestToConverterRequestReadOnlyDefault(t *testing.T) {
	cases := []struct {
		name string
		req  *Request
		want bool
	}{
		{
			name: "absent defaults true",
			req:  &Request{InputPath: "in", OutputPath: "out", OutputFormat: "pdf"},
			want: true,
		},
		{
			name: "typed true",
			req:  &Request{InputPath: "in", OutputPath: "out", OutputFormat: "pdf", ReadOnly: new(true)},
			want: true,
		},
		{
			name: "typed false",
			req:  &Request{InputPath: "in", OutputPath: "out", OutputFormat: "pdf", ReadOnly: new(false)},
			want: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			creq, err := tc.req.toConverterRequest()
			if err != nil {
				t.Fatalf("toConverterRequest: %v", err)
			}

			if creq.ReadOnly != tc.want {
				t.Fatalf("ReadOnly = %t, want %t", creq.ReadOnly, tc.want)
			}
		})
	}
}

func TestToConverterRequestValidation(t *testing.T) {
	cases := []struct {
		name string
		req  *Request
	}{
		{"nil", nil},
		{"no input", &Request{OutputPath: "out", OutputFormat: "pdf"}},
		{"no output", &Request{InputPath: "in", OutputFormat: "pdf"}},
		{"no format or filter", &Request{InputPath: "in", OutputPath: "out"}},
		{"path and reader", &Request{InputPath: "in", SourceReader: strings.NewReader("x"), OutputPath: "out", OutputFormat: "pdf"}},
		{"path and writer", &Request{InputPath: "in", OutputPath: "out", DestinationWriter: io.Discard, OutputFormat: "pdf"}},
		{"reader without output", &Request{SourceReader: strings.NewReader("x"), OutputFormat: "pdf"}},
		{"writer without input", &Request{DestinationWriter: io.Discard, OutputFormat: "pdf"}},
		{"negative typed timeout", &Request{InputPath: "in", OutputPath: "out", OutputFormat: "pdf", Timeout: -time.Second}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := tc.req.toConverterRequest()

			if e, ok := errors.AsType[*Error](err); !ok || e.Code != ErrInvalidConfig {
				t.Fatalf("err = %v, want INVALID_CONFIG", err)
			}
		})
	}
}

// TestToConverterRequestStream checks the FR-20 byte-stream mapping: readers
// and writers pass through untouched and replace the path fields.
func TestToConverterRequestStream(t *testing.T) {
	reader := strings.NewReader("docx bytes")
	writer := &bytes.Buffer{}

	req := &Request{
		SourceReader:      reader,
		DestinationWriter: writer,
		OutputFormat:      "pdf",
		ReadOnly:          new(true),
	}

	creq, err := req.toConverterRequest()
	if err != nil {
		t.Fatalf("toConverterRequest: %v", err)
	}

	if creq.SourceReader != reader || creq.DestinationWriter != writer {
		t.Fatalf("stream fields not mapped: %+v", creq)
	}

	if creq.Source != "" || creq.Destination != "" || !creq.AutoDetectFilter || !creq.ReadOnly {
		t.Fatalf("stream request = %+v", creq)
	}
}

// TestToConverterRequestMixed checks one path end plus one stream end.
func TestToConverterRequestMixed(t *testing.T) {
	req := &Request{InputPath: "in.docx", DestinationWriter: io.Discard, OutputFormat: "pdf"}

	creq, err := req.toConverterRequest()
	if err != nil {
		t.Fatalf("toConverterRequest: %v", err)
	}

	if creq.Source != "in.docx" || creq.DestinationWriter != io.Discard || creq.Destination != "" {
		t.Fatalf("mixed request = %+v", creq)
	}
}

func TestToConverterRequestTypedFields(t *testing.T) {
	t.Run("typed only", func(t *testing.T) {
		readOnly, overwrite := true, false
		req := &Request{
			InputPath:          "in.docx",
			OutputPath:         "out.pdf",
			Password:           "typed-secret",
			FilterName:         "writer_pdf_Export",
			Timeout:            7 * time.Second,
			ReadOnly:           &readOnly,
			Overwrite:          &overwrite,
			InteractionHandler: &AbortAllInteractionHandler{},
			OutputFormat:       "pdf",
		}

		creq, err := req.toConverterRequest()
		if err != nil {
			t.Fatalf("toConverterRequest: %v", err)
		}

		if creq.Password != "typed-secret" || creq.FilterName != "writer_pdf_Export" || creq.Timeout != 7*time.Second {
			t.Fatalf("typed fields = %+v", creq)
		}

		if !creq.ReadOnly || creq.Overwrite {
			t.Fatalf("typed bools = %+v", creq)
		}

		if creq.InteractionHandler == nil {
			t.Fatal("typed interaction handler was not mapped")
		}
	})

	t.Run("explicit bool pointers", func(t *testing.T) {
		req := &Request{
			InputPath:    "in.docx",
			OutputPath:   "out.pdf",
			OutputFormat: "pdf",
			Password:     "typed-secret",
			FilterName:   "typed_filter",
			Timeout:      2 * time.Second,
			Overwrite:    new(true),
			ReadOnly:     new(false),
		}

		creq, err := req.toConverterRequest()
		if err != nil {
			t.Fatalf("toConverterRequest: %v", err)
		}

		if creq.Password != "typed-secret" || creq.FilterName != "typed_filter" || creq.Timeout != 2*time.Second {
			t.Fatalf("typed string fields were not mapped: %+v", creq)
		}

		if !creq.Overwrite {
			t.Fatal("typed overwrite=true was not mapped")
		}

		if creq.ReadOnly {
			t.Fatal("typed readOnly=false was not mapped")
		}
	})
}

func TestToConverterRequestCarriesPropertyMaps(t *testing.T) {
	req := &Request{
		InputPath: "in.docx", OutputPath: "out.pdf", OutputFormat: "pdf",
		Password:    "secret",
		FilterData:  map[string]any{"PageRange": "1"},
		LoadOptions: map[string]any{"Zoom": int16(100)},
		StoreOptions: map[string]any{
			"FilterOptions": "UTF8,LF",
		},
	}

	creq, err := req.toConverterRequest()
	if err != nil {
		t.Fatalf("toConverterRequest: %v", err)
	}

	if creq.Password != "secret" || creq.FilterData["PageRange"] != "1" ||
		creq.LoadOptions["Zoom"] != int16(100) || creq.StoreOptions["FilterOptions"] != "UTF8,LF" {
		t.Fatalf("mapped request = %+v", creq)
	}

	req.FilterData["PageRange"] = "2"
	req.LoadOptions["Zoom"] = int16(200)
	req.StoreOptions["FilterOptions"] = "UTF16,LF"

	if creq.FilterData["PageRange"] != "1" ||
		creq.LoadOptions["Zoom"] != int16(100) ||
		creq.StoreOptions["FilterOptions"] != "UTF8,LF" {
		t.Fatal("property maps were not cloned during request conversion")
	}
}

func TestToConverterRequestRejectsInvalidPropertyMaps(t *testing.T) {
	cases := []struct {
		name string
		req  *Request
	}{
		{
			name: "protected load option OpenFlags",
			req: &Request{
				InputPath:    "in.docx",
				OutputPath:   "out.pdf",
				OutputFormat: "pdf",
				LoadOptions:  map[string]any{"OpenFlags": "-H"},
			},
		},
		{
			name: "request-owned store option FilterName",
			req: &Request{
				InputPath:    "in.docx",
				OutputPath:   "out.pdf",
				OutputFormat: "pdf",
				StoreOptions: map[string]any{"FilterName": "writer_pdf_Export"},
			},
		},
		{
			name: "protected store option Unpacked",
			req: &Request{
				InputPath:    "in.docx",
				OutputPath:   "out.pdf",
				OutputFormat: "pdf",
				StoreOptions: map[string]any{"Unpacked": true},
			},
		},
		{
			name: "protected store option EncryptFile",
			req: &Request{
				InputPath:    "in.docx",
				OutputPath:   "out.pdf",
				OutputFormat: "pdf",
				StoreOptions: map[string]any{"EncryptFile": true},
			},
		},
		{
			name: "protected store option DocumentOpenPassword",
			req: &Request{
				InputPath:    "in.docx",
				OutputPath:   "out.pdf",
				OutputFormat: "pdf",
				StoreOptions: map[string]any{"DocumentOpenPassword": "secret"},
			},
		},
		{
			name: "protected store option InteractionHandler",
			req: &Request{
				InputPath:    "in.docx",
				OutputPath:   "out.pdf",
				OutputFormat: "pdf",
				StoreOptions: map[string]any{"InteractionHandler": "x"},
			},
		},
		{
			name: "blank FilterData key",
			req: &Request{
				InputPath:    "in.docx",
				OutputPath:   "out.pdf",
				OutputFormat: "pdf",
				FilterData:   map[string]any{" ": "1"},
			},
		},
		{
			name: "unsupported StoreOptions value type",
			req: &Request{
				InputPath:    "in.docx",
				OutputPath:   "out.pdf",
				OutputFormat: "pdf",
				StoreOptions: map[string]any{"FilterOptions": []string{"UTF8"}},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := tc.req.toConverterRequest()
			if !errors.Is(err, &Error{Code: ErrInvalidConfig}) {
				t.Fatalf("toConverterRequest err = %v, want INVALID_CONFIG", err)
			}
		})
	}
}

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
			res := c.mapResult(nil, &tc.cres)

			if res.Status != tc.wantStatus {
				t.Errorf("Status = %s, want %s", res.Status, tc.wantStatus)
			}

			if tc.wantCode == "" {
				if res.Err != nil {
					t.Errorf("Err = %v, want nil", res.Err)
				}
				return
			}

			if !errors.Is(res.Err, &Error{Code: tc.wantCode}) {
				t.Errorf("Err = %v, want %s", res.Err, tc.wantCode)
			}
		})
	}
}

func TestMapResultClassifiesErr(t *testing.T) {
	c := &Converter{}

	res := c.mapResult(nil, &engine.Result{
		Source: "in",
		Err:    &engine.Error{Op: "convert", Code: engine.CodeClosed, Err: engine.ErrClosed},
	})
	if res.InputPath != "in" || !errors.Is(res.Err, &Error{Code: ErrClosed}) {
		t.Fatalf("mapResult = %+v", res)
	}

	if res.Status != TaskUnknown {
		t.Fatalf("mapResult Status = %s, want unknown (unclassified engine status)", res.Status)
	}
}

// TestMapResultProjection checks the full engine→public Result projection,
// including the A10 OutputValidated degradation flag and the FR-06 stage
// durations.
func TestMapResultProjection(t *testing.T) {
	c := &Converter{version: VersionInfo{Major: 26, Minor: 2, Patch: 1}}

	res := c.mapResult(&Request{InputFormat: "docx"}, &engine.Result{
		Source:          "in.docx",
		Destination:     "out.pdf",
		Format:          "pdf",
		FilterName:      "writer_pdf_Export",
		Status:          engine.StatusSucceeded,
		Size:            42,
		Duration:        3 * time.Second,
		LoadDuration:    time.Second,
		ExportDuration:  2 * time.Second,
		OutputValidated: true,
		Worker:          "127.0.0.1:2002",
		Version:         "26.2.1",
	})

	if res.FilterName != "writer_pdf_Export" || !res.OutputValidated {
		t.Fatalf("filter/validated = %q/%t", res.FilterName, res.OutputValidated)
	}

	if res.LoadDuration != time.Second || res.ExportDuration != 2*time.Second || res.Duration != 3*time.Second {
		t.Fatalf("durations = %s/%s/%s", res.LoadDuration, res.ExportDuration, res.Duration)
	}

	if res.InputFormat != "docx" || res.WorkerID != "127.0.0.1:2002" || res.LibreOfficeVersion.Major != 26 {
		t.Fatalf("projection = %+v", res)
	}

	if res.Status != TaskSucceeded {
		t.Fatalf("Status = %s, want succeeded (projected from engine status)", res.Status)
	}
}

func TestConvertStreamItemInfersFormatFromExtension(t *testing.T) {
	c := &Converter{}
	called := false

	res := c.convertStreamItem(t.Context(), &Request{
		InputPath:  "in.docx",
		OutputPath: "out.docx",
	}, func(_ context.Context, req engine.Request) engine.Result {
		called = true

		if req.Format != "docx" {
			t.Errorf("engine request Format = %q, want inferred docx", req.Format)
		}
		return engine.Result{
			Source:      req.Source,
			Destination: req.Destination,
			Format:      req.Format,
			Status:      engine.StatusSucceeded,
		}
	})

	if !called || res.Err != nil || res.OutputFormat != "docx" {
		t.Fatalf("convertStreamItem inferred result = (OutputFormat=%q, Err=%v), engine called=%v", res.OutputFormat, res.Err, called)
	}

	called = false
	res = c.convertStreamItem(t.Context(), &Request{
		InputPath:    "in.docx",
		OutputPath:   "out.docx",
		OutputFormat: "pdf",
	}, func(_ context.Context, _ engine.Request) engine.Result {
		called = true
		return engine.Result{}
	})

	if called || !errors.Is(res.Err, &Error{Code: ErrInvalidConfig}) {
		t.Fatalf("conflicting convertStreamItem = (Err=%v, engine called=%v), want ErrInvalidConfig without engine call", res.Err, called)
	}
}
