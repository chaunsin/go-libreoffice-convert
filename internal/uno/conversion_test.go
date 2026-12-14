// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package uno

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/chaunsin/go-libreoffice-convert/internal/unotype"
)

const (
	writerPDFExport     = "writer_pdf_Export"
	pdfType             = "pdf_Portable_Document_Format"
	textDocumentService = "com.sun.star.text.TextDocument"
)

// TestM2CapabilityProbe verifies the XNameAccess method table against the real
// FilterFactory and TypeDetection services, and re-confirms the M0 property
// findings (FR-04, AC-005, AC-022). Gated like TestM0RealLibreOffice.
func TestM2CapabilityProbe(t *testing.T) {
	s := dialForTest(t)

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	ff, err := s.Service(ctx, filterFactoryService, XNameAccess)
	if err != nil {
		t.Fatalf("create %s: %v", filterFactoryService, err)
	}

	names := stringSequence(t, call(ctx, t, ff, GetElementNames))
	if !slices.Contains(names, writerPDFExport) {
		t.Fatalf("FilterFactory has %d filters but not %s", len(names), writerPDFExport)
	}

	t.Logf("FilterFactory.getElementNames: %d filters", len(names))

	has, ok := call(ctx, t, ff, HasByName, writerPDFExport).(bool)
	if !ok || !has {
		t.Fatalf("hasByName(%s) = %v, want true", writerPDFExport, has)
	}

	props := propertyMap(t, call(ctx, t, ff, GetByName, writerPDFExport))

	flags, ok := props["Flags"].(int32)
	if !ok {
		t.Fatalf("Flags is %T, want int32 (UNO long)", props["Flags"])
	}
	// SfxFilterFlags::EXPORT (include/comphelper/documentconstants.hxx:96).
	if flags&0x2 == 0 {
		t.Errorf("%s Flags = %#x, want the EXPORT bit set", writerPDFExport, flags)
	}

	if got := props["Type"]; got != pdfType {
		t.Errorf("Type = %v, want %s", got, pdfType)
	}

	if got := props["DocumentService"]; got != textDocumentService {
		t.Errorf("DocumentService = %v, want %s", got, textDocumentService)
	}

	t.Logf("%s: Flags=%#x Type=%v DocumentService=%v", writerPDFExport, flags, props["Type"], props["DocumentService"])

	// H8: FilterFactory has no Extensions property; the hint lives on the type.
	if _, present := props["Extensions"]; present {
		t.Errorf("FilterFactory unexpectedly exposes Extensions; re-check H8")
	}

	td, err := s.Service(ctx, typeDetectionService, XNameAccess)
	if err != nil {
		t.Fatalf("create %s: %v", typeDetectionService, err)
	}

	typeProps := propertyMap(t, call(ctx, t, td, GetByName, pdfType))

	exts := stringSequence(t, typeProps["Extensions"])
	if !slices.Contains(exts, "pdf") {
		t.Fatalf("%s Extensions = %v, want to contain pdf", pdfType, exts)
	}

	t.Logf("%s Extensions = %v", pdfType, exts)
}

// TestM2LoadStoreClose verifies the XComponentLoader, XServiceInfo, XStorable and
// XCloseable method tables by converting a real DOCX to PDF (FR-05, AC-002/AC-004).
func TestM2LoadStoreClose(t *testing.T) {
	s := dialForTest(t)

	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()

	desktop, err := s.Desktop(ctx)
	if err != nil {
		t.Fatalf("Desktop: %v", err)
	}

	// The fixtures live with the converter package, which owns the business-level
	// conversion tests; this test only verifies the raw method tables.
	source, err := filepath.Abs(filepath.Join("..", "engine", "testdata", "sample.docx"))
	if err != nil {
		t.Fatalf("resolve fixture: %v", err)
	}

	srcURL, err := FileURL(source)
	if err != nil {
		t.Fatalf("FileURL(%q): %v", source, err)
	}

	props := []any{
		PropertyValueOf("Hidden", unotype.Any{Type: unotype.TypeBoolean, Value: true}),
		PropertyValueOf("ReadOnly", unotype.Any{Type: unotype.TypeBoolean, Value: true}),
		// MacroExecMode.NEVER_EXECUTE and UpdateDocMode.NO_UPDATE are UNO short.
		PropertyValueOf("MacroExecutionMode", unotype.Any{Type: unotype.TypeShort, Value: int16(0)}),
		PropertyValueOf("UpdateDocMode", unotype.Any{Type: unotype.TypeShort, Value: int16(0)}),
	}

	ret := call(ctx, t, desktop, LoadComponentFromURL, srcURL, "_blank", int32(0), props)

	ref, ok := ret.(unotype.Interface)
	if !ok || ref.OID == "" {
		t.Fatalf("loadComponentFromURL returned %T, want an interface", ret)
	}

	doc := &Object{session: s, oid: ref.OID, iface: XComponent}

	si, err := doc.QueryInterface(ctx, XServiceInfo)
	if err != nil {
		t.Fatalf("query XServiceInfo: %v", err)
	}

	services := stringSequence(t, call(ctx, t, si, GetSupportedServiceNames))
	if !slices.Contains(services, textDocumentService) {
		t.Fatalf("loaded document services %v do not contain %s", services, textDocumentService)
	}

	out := filepath.Join(t.TempDir(), "中文 输出#1.pdf")

	dstURL, err := FileURL(out)
	if err != nil {
		t.Fatalf("FileURL(%q): %v", out, err)
	}

	storable, err := doc.QueryInterface(ctx, XStorable)
	if err != nil {
		t.Fatalf("query XStorable: %v", err)
	}

	storeProps := []any{
		PropertyValueOf("FilterName", unotype.Any{Type: unotype.TypeString, Value: writerPDFExport}),
		PropertyValueOf("Overwrite", unotype.Any{Type: unotype.TypeBoolean, Value: true}),
	}

	call(ctx, t, storable, StoreToURL, dstURL, storeProps)

	//nolint:gosec // test-only: out is a t.TempDir() path built above
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatalf("read exported PDF: %v", err)
	}

	if len(data) == 0 || string(data[:5]) != "%PDF-" {
		t.Fatalf("exported file is %d bytes and does not start with %%PDF-", len(data))
	}

	t.Logf("storeToURL produced %d bytes at %q", len(data), out)

	closeable, err := doc.QueryInterface(ctx, XCloseable)
	if err != nil {
		t.Fatalf("query XCloseable: %v", err)
	}

	call(ctx, t, closeable, Close, false)
}

// TestM2ConvertOfficeDocumentsToPDF drives the full M2 path for DOCX/XLSX/PPTX:
// capability snapshot, automatic .PDF resolution per loaded document's services,
// export to a Chinese/space/# output path, %PDF- check and close (FR-03~FR-05,
// AC-002/AC-006/AC-021). The Writer fixture is copied to an input path that
// itself contains Chinese, space and '#' (AC-003).
func TestM2ConvertOfficeDocumentsToPDF(t *testing.T) {
	s := dialForTest(t)

	ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
	defer cancel()

	capabilities, err := s.DiscoverCapabilities(ctx)
	if err != nil {
		t.Fatalf("DiscoverCapabilities: %v", err)
	}

	runtime := capabilities.Runtime()
	t.Logf("runtime=%s %s; filters=%d", runtime.ProductName, runtime.Version, len(capabilities.Filters()))

	desktop, err := s.Desktop(ctx)
	if err != nil {
		t.Fatalf("Desktop: %v", err)
	}

	loadProps := []any{
		PropertyValueOf("Hidden", unotype.Any{Type: unotype.TypeBoolean, Value: true}),
		PropertyValueOf("ReadOnly", unotype.Any{Type: unotype.TypeBoolean, Value: true}),
		PropertyValueOf("MacroExecutionMode", unotype.Any{Type: unotype.TypeShort, Value: int16(0)}),
		PropertyValueOf("UpdateDocMode", unotype.Any{Type: unotype.TypeShort, Value: int16(0)}),
	}

	fixtures := []struct {
		name        string
		file        string
		service     string
		wantFilter  string
		specialPath bool
	}{
		{
			name: "Writer", file: "sample.docx",
			service: "com.sun.star.text.TextDocument", wantFilter: writerPDFExport, specialPath: true,
		},
		{
			name: "Calc", file: "sample.xlsx",
			service: "com.sun.star.sheet.SpreadsheetDocument", wantFilter: "calc_pdf_Export",
		},
		{
			name: "Impress", file: "sample.pptx",
			service: "com.sun.star.presentation.PresentationDocument", wantFilter: "impress_pdf_Export",
		},
	}

	for _, f := range fixtures {
		t.Run(f.name, func(t *testing.T) {
			source := fixturePath(t, f.file)
			if f.specialPath {
				// AC-003: at least one input path must exercise Chinese, space and '#'.
				dir := filepath.Join(t.TempDir(), "中文 素材#目录")
				if err := os.MkdirAll(dir, 0o750); err != nil {
					t.Fatalf("mkdir: %v", err)
				}

				special := filepath.Join(dir, "样 本#1"+filepath.Ext(f.file))

				data, err := os.ReadFile(source)
				if err != nil {
					t.Fatalf("read fixture: %v", err)
				}

				//nolint:gosec // test-only: special is a t.TempDir() path built from fixed segments
				if err := os.WriteFile(special, data, 0o600); err != nil {
					t.Fatalf("copy fixture to special path: %v", err)
				}

				source = special
			}

			srcURL, err := FileURL(source)
			if err != nil {
				t.Fatalf("FileURL(%q): %v", source, err)
			}

			ret := call(ctx, t, desktop, LoadComponentFromURL, srcURL, "_blank", int32(0), loadProps)

			ref, ok := ret.(unotype.Interface)
			if !ok || ref.OID == "" {
				t.Fatalf("loadComponentFromURL returned %T, want an interface", ret)
			}

			doc := &Object{session: s, oid: ref.OID, iface: XComponent}

			closeable, err := doc.QueryInterface(ctx, XCloseable)
			if err != nil {
				t.Fatalf("query XCloseable: %v", err)
			}
			// The loaded document is always closed, even when resolution or export fails.
			closed := false

			t.Cleanup(func() {
				if !closed {
					call(ctx, t, closeable, Close, false)
				}
			})

			si, err := doc.QueryInterface(ctx, XServiceInfo)
			if err != nil {
				t.Fatalf("query XServiceInfo: %v", err)
			}

			services := stringSequence(t, call(ctx, t, si, GetSupportedServiceNames))
			t.Logf("%s services: %v", f.name, services)

			filter, err := capabilities.ResolveFilter(services, " .PDF ", "", true)
			if err != nil {
				t.Fatalf("ResolveFilter(%s, .PDF): %v", f.name, err)
			}

			if filter.Name != f.wantFilter {
				t.Fatalf("%s resolved to %q, want %q", f.name, filter.Name, f.wantFilter)
			}

			out := filepath.Join(t.TempDir(), "中文 输出#1.pdf")

			dstURL, err := FileURL(out)
			if err != nil {
				t.Fatalf("FileURL(%q): %v", out, err)
			}

			storable, err := doc.QueryInterface(ctx, XStorable)
			if err != nil {
				t.Fatalf("query XStorable: %v", err)
			}

			storeProps := []any{
				PropertyValueOf("FilterName", unotype.Any{Type: unotype.TypeString, Value: filter.Name}),
				PropertyValueOf("Overwrite", unotype.Any{Type: unotype.TypeBoolean, Value: true}),
			}

			call(ctx, t, storable, StoreToURL, dstURL, storeProps)

			//nolint:gosec // test-only: out is a t.TempDir() path built above
			data, err := os.ReadFile(out)
			if err != nil {
				t.Fatalf("read exported PDF: %v", err)
			}

			if len(data) == 0 || string(data[:5]) != "%PDF-" {
				t.Fatalf("exported file is %d bytes and does not start with %%PDF-", len(data))
			}

			t.Logf("%s: %s -> %s produced %d bytes", f.name, f.file, filter.Name, len(data))

			call(ctx, t, closeable, Close, false)

			closed = true
		})
	}
}

// fixturePath resolves a converter fixture relative to this test's package dir.
func fixturePath(t *testing.T, name string) string {
	t.Helper()

	path, err := filepath.Abs(filepath.Join("..", "engine", "testdata", name))
	if err != nil {
		t.Fatalf("resolve fixture %s: %v", name, err)
	}

	return path
}

// dialForTest skips unless LO_TEST_ENDPOINT is set and returns a live session.
func dialForTest(t *testing.T) *Session {
	t.Helper()

	raw := os.Getenv(endpointEnv)
	if raw == "" {
		t.Skipf("%s not set; this test needs a real LibreOffice runtime", endpointEnv)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	s, err := Dial(ctx, unoURL(t, raw), discardLogger())
	if err != nil {
		t.Fatalf("Dial(%q): %v", raw, err)
	}

	t.Cleanup(func() { _ = s.Close() })

	return s
}

func call(ctx context.Context, t *testing.T, o *Object, m *unotype.Method, args ...any) any {
	t.Helper()

	ret, _, err := o.Call(ctx, m, args...)
	if err != nil {
		t.Fatalf("%s on %s: %v", m.Name, o.Interface().Name, err)
	}

	return ret
}

func stringSequence(t *testing.T, v any) []string {
	t.Helper()

	seq, ok := v.([]any)
	if !ok {
		t.Fatalf("value is %T, want a sequence", v)
	}

	out := make([]string, 0, len(seq))

	for _, e := range seq {
		s, ok := e.(string)
		if !ok {
			t.Fatalf("sequence element is %T, want string", e)
		}

		out = append(out, s)
	}

	return out
}

// propertyMap flattens a sequence<PropertyValue> as returned by getByName.
func propertyMap(t *testing.T, v any) map[string]any {
	t.Helper()

	a, ok := v.(unotype.Any)
	if !ok {
		t.Fatalf("getByName returned %T, want unotype.Any", v)
	}

	seq, ok := a.Value.([]any)
	if !ok {
		t.Fatalf("any holds %T, want a sequence", a.Value)
	}

	m := make(map[string]any, len(seq))

	for _, e := range seq {
		st, ok := e.(*unotype.Struct)
		if !ok {
			t.Fatalf("sequence element is %T, want *unotype.Struct", e)
		}

		name, ok := st.Values[0].(string)
		if !ok {
			t.Fatalf("PropertyValue.Name is %T, want string", st.Values[0])
		}

		val, ok := st.Values[2].(unotype.Any)
		if !ok {
			t.Fatalf("PropertyValue.Value is %T, want unotype.Any", st.Values[2])
		}

		m[name] = val.Value
	}

	return m
}
