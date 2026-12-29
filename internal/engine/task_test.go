// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chaunsin/go-libreoffice-convert/internal/interaction"
	"github.com/chaunsin/go-libreoffice-convert/internal/uno"
	"github.com/chaunsin/go-libreoffice-convert/internal/unotype"
	"github.com/chaunsin/go-libreoffice-convert/internal/urp"
	"github.com/chaunsin/go-libreoffice-convert/internal/worker"
)

func TestResolveFormat(t *testing.T) {
	tests := []struct {
		name        string
		format      string
		destination string
		want        string
		wantErr     bool
	}{
		{name: "explicit and extension match", format: "pdf", destination: "out.pdf", want: "pdf"},
		{name: "normalized explicit matches uppercase extension", format: " .PDF ", destination: "/tmp/out.PDF", want: "pdf"},
		{name: "explicit with extensionless destination", format: "pdf", destination: "out", want: "pdf"},
		{name: "explicit with empty destination stream mode", format: "docx", destination: "", want: "docx"},
		{name: "inferred from lowercase extension", format: "", destination: "report.docx", want: "docx"},
		{name: "inferred from uppercase extension", format: "", destination: "report.PDF", want: "pdf"},
		{name: "inferred ignoring dot in parent directory", format: "", destination: "/tmp/dir.with.dot/report.odt", want: "odt"},
		{name: "inferred multi-dot basename uses last suffix", format: "", destination: "archive.tar.gz", want: "gz"},
		{name: "explicit with trailing dot destination", format: "pdf", destination: "out.", want: "pdf"},
		{name: "explicit with dotfile destination", format: "pdf", destination: ".hidden", want: "pdf"},
		{name: "explicit with internal type name", format: "pdf_Portable_Document_Format", destination: "out.pdf", wantErr: true},
		{name: "conflicting format and extension", format: "pdf", destination: "out.docx", wantErr: true},
		{name: "alias strings are treated as conflict", format: "jpeg", destination: "out.jpg", wantErr: true},
		{name: "both empty", format: "", destination: "", wantErr: true},
		{name: "empty format with extensionless path", format: "", destination: "/tmp/dir.with.dot/out", wantErr: true},
		{name: "empty format with dotfile path", format: "", destination: ".hidden", wantErr: true},
		{name: "empty format with dot path", format: "", destination: ".", wantErr: true},
		{name: "empty format with dot-dot path", format: "", destination: "..", wantErr: true},
		{name: "dot-extension-only filename is a dotfile", format: "", destination: ".docx", wantErr: true},
		{name: "inferred from double-dot filename", format: "", destination: "out..pdf", want: "pdf"},
		{name: "empty format with trailing dot path", format: "", destination: "out.", wantErr: true},
		{name: "dot-only format with noext rejected", format: " .. ", destination: "noext", wantErr: true},
		{name: "dot-only format with extension destination rejected", format: ".", destination: "out.pdf", wantErr: true},
		{name: "whitespace-only format infers from destination", format: "   ", destination: "out.pdf", want: "pdf"},
		{name: "trailing slash directory path has no extension", format: "", destination: "dir.pdf/", wantErr: true},
		{name: "trailing backslash directory path has no extension", format: "", destination: "dir.pdf\\", wantErr: true},
		{name: "explicit format with trailing slash path does not conflict", format: "docx", destination: "dir.pdf/", want: "docx"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ResolveFormat(tt.format, tt.destination)
			if tt.wantErr {
				if !errors.Is(err, ErrInvalidRequest) {
					t.Fatalf("ResolveFormat(%q, %q) err = %v, want ErrInvalidRequest", tt.format, tt.destination, err)
				}
				return
			}

			if err != nil || got != tt.want {
				t.Fatalf("ResolveFormat(%q, %q) = %q, err=%v, want %q", tt.format, tt.destination, got, err, tt.want)
			}
		})
	}
}

func TestConvertResolvesFormatFromDestinationExtension(t *testing.T) {
	tr := newScriptedTransport()
	c := newScriptedConverter(t, tr, scriptedCapabilities())

	t.Run("empty format inferred and reported in result", func(t *testing.T) {
		req := scriptedRequest(t)
		req.Format = ""

		res, err := c.Convert(t.Context(), req)
		if err != nil {
			t.Fatalf("Convert with inferred format failed: %v", err)
		}

		if res.Format != "pdf" || res.FilterName != "writer_pdf_Export" || !res.OutputValidated {
			t.Fatalf("unexpected result metadata: %+v", res)
		}
	})

	t.Run("conflict fails at validate before dispatch", func(t *testing.T) {
		req := scriptedRequest(t)
		req.Format = "docx"
		req.Destination = strings.TrimSuffix(req.Destination, filepath.Ext(req.Destination)) + ".odt"

		res, err := c.Convert(t.Context(), req)
		if err == nil || res.Status != StatusFailed {
			t.Fatalf("expected failure, got res=%+v err=%v", res, err)
		}

		classified, ok := errors.AsType[*Error](err)
		if !ok || classified.Code != CodeInvalidRequest || classified.Op != OpValidate || !errors.Is(err, ErrInvalidRequest) {
			t.Fatalf("classified error = %+v, want INVALID_REQUEST at validate", classified)
		}

		if res.Format != "docx" {
			t.Fatalf("conflict result Format = %q, want preserved docx", res.Format)
		}

		if _, statErr := os.Stat(req.Destination); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("destination must not be created on validation failure, stat err=%v", statErr)
		}
	})

	t.Run("extensionless stream without format or filter fails validation", func(t *testing.T) {
		res, err := c.Convert(t.Context(), Request{
			Source: scriptedRequest(t).Source, DestinationWriter: &strings.Builder{},
			AutoDetectFilter: true, ReadOnly: true,
		})

		classified, ok := errors.AsType[*Error](err)
		if !ok || classified.Op != OpValidate || classified.Code != CodeInvalidRequest || res.Status != StatusFailed || !errors.Is(err, ErrInvalidRequest) {
			t.Fatalf("expected ErrInvalidRequest at OpValidate, got res=%+v err=%v", res, err)
		}
	})

	t.Run("missing destination reports destination error before format check", func(t *testing.T) {
		_, err := c.Convert(t.Context(), Request{
			Source: scriptedRequest(t).Source, AutoDetectFilter: true, ReadOnly: true,
		})
		if !errors.Is(err, ErrInvalidRequest) || !strings.Contains(err.Error(), "Destination or DestinationWriter") {
			t.Fatalf("missing destination err = %v, want Destination/DestinationWriter error", err)
		}
	})

	t.Run("surrounding whitespace FilterName fails at validate before dispatch", func(t *testing.T) {
		req := scriptedRequest(t)
		req.FilterName = " writer_pdf_Export "

		res, err := c.Convert(t.Context(), req)

		classified, ok := errors.AsType[*Error](err)
		if !ok || classified.Op != OpValidate || classified.Code != CodeInvalidRequest || res.Status != StatusFailed {
			t.Fatalf("padded FilterName = res=%+v err=%v, want INVALID_REQUEST at OpValidate", res, err)
		}
	})
}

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
		tc{"pool reconnect canceled", OpAcquire, errors.Join(worker.ErrExhausted, context.Canceled), false, StatusFailed},
		tc{"nil/pre", OpExport, nil, false, StatusSucceeded},
		tc{"nil/post", OpExport, nil, true, StatusSucceeded},
	)

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := classify(c.op, "src.docx", c.cause).taskStatus(c.dispatched)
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

	if got := classified.taskStatus(false); got != StatusCanceled {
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
		passwordRemote   = &urp.RemoteError{Type: &unotype.Type{
			Class: unotype.ClassException,
			Name:  "com.sun.star.task.DocumentPasswordRequest",
		}}
		typeDetectionAborted = &urp.RemoteError{
			Type:    &unotype.Type{Class: unotype.ClassException, Name: "com.sun.star.lang.IllegalArgumentException"},
			Message: `Unsupported URL <file:///test.docx>: "type detection aborted"`,
		}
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
		{"type detection aborted on encrypted container", typeDetectionAborted, encryptedZip, nil, errEncryptedEvidence, false},
		{"type detection aborted on plain container", typeDetectionAborted, plainZip, nil, nil, true},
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
		&urp.RemoteError{Type: uno.MasterPasswordRequest},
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

// TestReusableFailure locks the FR-08 failure-closure classification: a
// failure that says nothing about the worker's state returns it to idle
// immediately; state-uncertain failures drain it. This merged table covers
// every Code, including those previously split into a second table.
func TestReusableFailure(t *testing.T) {
	cases := []struct {
		code Code
		want bool
	}{
		{CodeInvalidRequest, true},
		{CodeUnsupportedFormat, true},
		{CodeFilterNotFound, true},
		{CodeAmbiguousFilter, true},
		{CodeEncryptedDocument, true},
		{CodeWrongPassword, true},
		{CodeIO, true},
		{CodeOutputInvalid, true},
		{CodeClosed, false},
		{CodeTimeout, false},
		{CodeProtocol, false},
		{CodeConnection, false},
		{CodeWorkerUnavailable, false},
		{CodeQueueFull, false},
		{CodeCleanupFailed, false},
		{CodeInternal, false},
	}

	for _, tc := range cases {
		err := &Error{Code: tc.code}
		if got := err.IsReusable(); got != tc.want {
			t.Errorf("(&Error{Code: %s}).IsReusable() = %v, want %v", tc.code, got, tc.want)
		}
	}

	var nilErr *Error
	if nilErr.IsReusable() {
		t.Error("nil error must not be reusable")
	}
}

func TestCodeIsUncertain(t *testing.T) {
	cases := []struct {
		code Code
		want bool
	}{
		{CodeTimeout, true},
		{CodeConnection, true},
		{CodeProtocol, true},
		{CodeCleanupFailed, true},
		{CodeInvalidRequest, false},
		{CodeUnsupportedFormat, false},
		{CodeFilterNotFound, false},
		{CodeAmbiguousFilter, false},
		{CodeEncryptedDocument, false},
		{CodeWrongPassword, false},
		{CodeIO, false},
		{CodeOutputInvalid, false},
		{CodeClosed, false},
		{CodeWorkerUnavailable, false},
		{CodeQueueFull, false},
		{CodeInternal, false},
	}

	for _, tc := range cases {
		if got := tc.code.IsUncertain(); got != tc.want {
			t.Errorf("Code(%q).IsUncertain() = %v, want %v", tc.code, got, tc.want)
		}
	}
}

type classifyCaller struct {
	mode    int32
	replies chan struct{}
}

func (c *classifyCaller) Call(_ context.Context, _ string, _ *unotype.Type, m *unotype.Method, _ []any) (any, []any, error) {
	switch m {
	case uno.GetRequest:
		st := &unotype.Struct{
			Type:   uno.DocumentPasswordRequest2,
			Values: []any{"msg", unotype.Interface{}, int32(3), c.mode, "file:///x", false},
		}
		return unotype.Any{Type: uno.DocumentPasswordRequest2, Value: st}, nil, nil
	case uno.GetContinuations:
		return []any{unotype.Interface{OID: "c1", Type: uno.XInteractionAbort}}, nil, nil
	case unotype.MethodQueryInterface:
		return unotype.Any{Type: unotype.TypeVoid, Value: nil}, nil, nil
	default:
		return nil, nil, nil
	}
}

func (c *classifyCaller) SendReplyAsync(_ string, _ *unotype.Method, _ any, _ bool) error {
	select {
	case c.replies <- struct{}{}:
	default:
	}
	return nil
}

func (*classifyCaller) Release(string, *unotype.Type) error { return nil }

func TestValidateRequestWithSource(t *testing.T) {
	dir := t.TempDir()

	sourceFile := filepath.Join(dir, "input.docx")
	if err := os.WriteFile(sourceFile, []byte("hello"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}

	destFile := filepath.Join(dir, "output.pdf")

	c := &Converter{opts: defaultOptions()}

	t.Run("valid requests pass", func(t *testing.T) {
		cases := []struct {
			name       string
			req        Request
			wantFormat string
		}{
			{"format", Request{Source: sourceFile, Destination: destFile, Format: "pdf", AutoDetectFilter: true}, "pdf"},
			{"normalized format", Request{Source: sourceFile, Destination: destFile, Format: "  .PDF ", AutoDetectFilter: true}, "pdf"},
			{"inferred from destination extension", Request{Source: sourceFile, Destination: destFile, AutoDetectFilter: true}, "pdf"},
			{"filter name only", Request{Source: sourceFile, Destination: destFile, FilterName: "writer_pdf_Export"}, ""},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				_, gotFormat, err := c.validateRequestWithSource(tc.req)
				if err != nil {
					t.Fatalf("valid request rejected: %v", err)
				}

				if gotFormat != tc.wantFormat {
					t.Fatalf("resolved format = %q, want %q", gotFormat, tc.wantFormat)
				}
			})
		}
	})

	t.Run("invalid requests are rejected", func(t *testing.T) {
		noExtDest := filepath.Join(dir, "output-noext")

		cases := []struct {
			name string
			req  Request
		}{
			{"empty format and filter name on extensionless dest", Request{Source: sourceFile, Destination: noExtDest, AutoDetectFilter: true}},
			{"conflicting format and destination extension", Request{Source: sourceFile, Destination: destFile, Format: "docx", AutoDetectFilter: true}},
			{"dot-only format", Request{Source: sourceFile, Destination: destFile, Format: ".", AutoDetectFilter: true}},
			{"whitespace-only filter name", Request{Source: sourceFile, Destination: destFile, FilterName: "   "}},
			{"padded filter name", Request{Source: sourceFile, Destination: destFile, FilterName: " writer_pdf_Export "}},
			{"autodetect false without filter name", Request{Source: sourceFile, Destination: destFile, Format: "pdf", AutoDetectFilter: false}},
			{"no source or source reader", Request{Destination: destFile, Format: "pdf", AutoDetectFilter: true}},
			{"both source and source reader", Request{Source: sourceFile, SourceReader: strings.NewReader("data"), Destination: destFile, Format: "pdf", AutoDetectFilter: true}},
			{"missing source file", Request{Source: filepath.Join(dir, "missing.docx"), Destination: destFile, Format: "pdf", AutoDetectFilter: true}},
			{"no destination or destination writer", Request{Source: sourceFile, Format: "pdf", AutoDetectFilter: true}},
			{"both destination and destination writer", Request{Source: sourceFile, Destination: destFile, DestinationWriter: &bytes.Buffer{}, Format: "pdf", AutoDetectFilter: true}},
			{"protected load options", Request{Source: sourceFile, Destination: destFile, Format: "pdf", AutoDetectFilter: true, LoadOptions: map[string]any{"Hidden": false}}},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				if _, _, err := c.validateRequestWithSource(tc.req); !errors.Is(err, ErrInvalidRequest) {
					t.Fatalf("err = %v, want ErrInvalidRequest chain", err)
				}
			})
		}

		for _, key := range []string{"FilterName", "Unpacked", "URL"} {
			req := Request{
				Source:           sourceFile,
				Destination:      destFile,
				Format:           "pdf",
				AutoDetectFilter: true,
				StoreOptions:     map[string]any{key: "override"},
			}
			if _, _, err := c.validateRequestWithSource(req); !errors.Is(err, ErrInvalidRequest) {
				t.Fatalf("reserved StoreOptions[%q] err = %v, want ErrInvalidRequest", key, err)
			}
		}
	})

	t.Run("whitelisted paths", func(t *testing.T) {
		conv := &Converter{opts: defaultOptions()}
		conv.opts.Limits.AllowedDirs = []string{dir}
		conv.allowedDirs = resolveAllowedDirs(conv.opts.Limits.AllowedDirs)

		good := Request{Source: sourceFile, Destination: destFile, Format: "pdf", AutoDetectFilter: true}
		if _, _, err := conv.validateRequestWithSource(good); err != nil {
			t.Fatalf("inside whitelist rejected: %v", err)
		}

		outside := Request{Source: sourceFile, Destination: filepath.Join(t.TempDir(), "forbidden.pdf"), Format: "pdf", AutoDetectFilter: true}
		if _, _, err := conv.validateRequestWithSource(outside); !errors.Is(err, ErrInvalidRequest) {
			t.Fatalf("destination outside whitelist err = %v, want ErrInvalidRequest", err)
		}
	})
}

func TestFormatKey(t *testing.T) {
	filter := uno.Filter{Extensions: []string{"pdf", "x"}}
	if got := formatKey("pdf", filter); got != "pdf" {
		t.Fatalf("formatKey with explicit format got %q, want pdf", got)
	}

	filterSingle := uno.Filter{Extensions: []string{"DOCX"}}
	if got := formatKey("", filterSingle); got != "docx" {
		t.Fatalf("formatKey with single extension got %q, want docx", got)
	}

	filterMulti := uno.Filter{Extensions: []string{"docx", "doc"}}
	if got := formatKey("", filterMulti); got != "" {
		t.Fatalf("formatKey with multi extensions got %q, want empty", got)
	}

	filterNone := uno.Filter{Extensions: nil}
	if got := formatKey("", filterNone); got != "" {
		t.Fatalf("formatKey with no extensions got %q, want empty", got)
	}
}

// TestServiceFamilyConsistency covers the two pure helpers behind the C7
// miss-time cache check: matching families keep the cached entry, known-but-
// differing families invalidate it, and unknowns disable the check entirely.
func TestServiceFamilyConsistency(t *testing.T) {
	const (
		text    = "com.sun.star.text.TextDocument"
		generic = "com.sun.star.text.GenericTextDocument"
		sheet   = "com.sun.star.sheet.SpreadsheetDocument"
		pres    = "com.sun.star.presentation.PresentationDocument"
	)

	cases := []struct {
		name        string
		hint        string
		services    []string
		wantHint    string
		wantService string
	}{
		{"odf text / text", "odf:text", []string{text}, familyText, familyText},
		{"ooxml word / generic text", "ooxml:word", []string{generic}, familyText, familyText},
		{"text wins over generic", "ole:word", []string{generic, text}, familyText, familyText},
		{"odf sheet / spreadsheet", "odf:spreadsheet", []string{sheet}, familySpreadsheet, familySpreadsheet},
		{"ooxml excel / spreadsheet", "ooxml:excel", []string{sheet}, familySpreadsheet, familySpreadsheet},
		{"odf presentation / presentation", "odf:presentation", []string{pres}, familyPresentation, familyPresentation},
		{"powerpoint hint / presentation", "ooxml:powerpoint", []string{pres}, familyPresentation, familyPresentation},
		{"text hint / sheet services mismatch", "odf:text", []string{sheet}, familyText, familySpreadsheet},
		{"sheet hint / presentation services mismatch", "ole:excel", []string{pres}, familySpreadsheet, familyPresentation},
		{"empty hint stays unknown", "", []string{text}, "", familyText},
		{"unrecognized hint stays unknown", "pdf", []string{text}, "", familyText},
		{"unrecognized services stay unknown", "odf:text", []string{"com.sun.star.foo.Bar"}, familyText, ""},
		{"empty services stay unknown", "odf:presentation", nil, familyPresentation, ""},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			hf := hintFamily(tc.hint)
			if hf != tc.wantHint {
				t.Errorf("hintFamily(%q) = %q, want %q", tc.hint, hf, tc.wantHint)
			}

			sf := serviceFamily(tc.services)
			if sf != tc.wantService {
				t.Errorf("serviceFamily(%v) = %q, want %q", tc.services, sf, tc.wantService)
			}

			wantInvalidate := tc.wantHint != "" && tc.wantService != "" && tc.wantHint != tc.wantService

			gotInvalidate := hf != "" && sf != "" && hf != sf
			if gotInvalidate != wantInvalidate {
				t.Errorf("invalidate for hint %q / services %v = %v, want %v",
					tc.hint, tc.services, gotInvalidate, wantInvalidate)
			}
		})
	}
}

func TestIsExplicitLoadFaultDisposedAndProtocol(t *testing.T) {
	disposed := &urp.RemoteError{
		Type:    &unotype.Type{Class: unotype.ClassException, Name: "com.sun.star.lang.DisposedException"},
		Message: "bridge disposed",
	}
	protoErr := urp.MarkProtocol(errors.New("urp: invalid frame"))

	for _, tc := range []struct {
		name string
		err  error
		code Code
	}{
		{"disposed", disposed, CodeConnection},
		{"protocol", protoErr, CodeProtocol},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if !isExplicitLoadFault(tc.err) {
				t.Fatalf("isExplicitLoadFault(%v) = false, want true", tc.err)
			}

			c := &Converter{opts: defaultOptions()}
			h := handlerWithEvidence(t, 1) // EvidenceEncrypted

			got := c.classifyLoadFailure(tc.err, "", h)
			if errors.Is(got, errEncryptedEvidence) || errors.Is(got, ErrWrongPassword) {
				t.Fatalf("explicit load fault was reclassified as encrypted/password: %v", got)
			}

			if classified := classify(OpLoad, "src.docx", got); classified.Code != tc.code {
				t.Fatalf("code = %s, want %s", classified.Code, tc.code)
			}
		})
	}
}

func TestTaskNilLoggerSafety(t *testing.T) {
	c := &Converter{opts: defaultOptions(), temp: newTempSpace(t.TempDir(), 1<<20)}
	c.logResult(&Result{Source: "a.docx", Status: StatusSucceeded})
	c.logResult(&Result{Source: "a.docx", Err: errors.New("boom"), Status: StatusFailed})
	cleanupTemp([]string{filepath.Join(t.TempDir(), "nonexistent")}, nil)
}

// writeZip builds a zip file from name→content entries and returns its path.
func writeZip(t *testing.T, entries map[string]string) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "doc.zip")

	f, err := os.Create(path) //nolint:gosec // path is a t.TempDir output of this test.
	if err != nil {
		t.Fatalf("create zip: %v", err)
	}

	w := zip.NewWriter(f)

	for name, content := range entries {
		fw, err := w.Create(name)
		if err != nil {
			t.Fatalf("create entry %q: %v", name, err)
		}

		if _, err := fw.Write([]byte(content)); err != nil {
			t.Fatalf("write entry %q: %v", name, err)
		}
	}

	if err := w.Close(); err != nil {
		t.Fatalf("close zip writer: %v", err)
	}

	if err := f.Close(); err != nil {
		t.Fatalf("close zip file: %v", err)
	}

	return path
}

func sampleNetError() error { return &net.OpError{Op: "write", Err: io.ErrClosedPipe} }

func samplePasswordRemote() error {
	return &urp.RemoteError{Type: &unotype.Type{Class: unotype.ClassException, Name: "com.sun.star.task.PasswordRequest"}}
}

func handlerWithEvidence(t *testing.T, mode int32) *interaction.Interaction {
	t.Helper()

	fc := &classifyCaller{mode: mode, replies: make(chan struct{}, 4)}
	h := interaction.NewInteraction(context.Background(), fc, interaction.AbortAllHandler{}, nil)
	t.Cleanup(h.Close)

	call := &urp.IncomingCall{
		TID: "classify", OID: "exported", Iface: uno.XInteractionHandler,
		Method: uno.Handle, FunctionID: 3,
		Args: []any{unotype.Interface{OID: "req", Type: uno.XInteractionRequest}},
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
