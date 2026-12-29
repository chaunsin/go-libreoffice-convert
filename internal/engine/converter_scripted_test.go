// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chaunsin/go-libreoffice-convert/internal/container"
	"github.com/chaunsin/go-libreoffice-convert/internal/uno"
	"github.com/chaunsin/go-libreoffice-convert/internal/unotype"
	"github.com/chaunsin/go-libreoffice-convert/internal/urp"
	"github.com/chaunsin/go-libreoffice-convert/internal/worker"
)

// scriptedTransport implements uno.Transport with a deterministic in-process
// peer: it answers the bootstrap chain, returns a fake document, writes the
// export bytes on storeToURL and reports a clean desktop for the health probe.
// It is the unit-test counterpart of a real LibreOffice URP peer.
type scriptedTransport struct {
	mu sync.Mutex

	calls []string

	loadErr     error
	storeErr    error
	closeOnly   bool
	closeVetoes int
	closeCalls  int
	services    any
	output      []byte
	storeProps  []any
	closed      bool
}

func (s *scriptedTransport) Call(_ context.Context, oid string, _ *unotype.Type, m *unotype.Method, args []any) (any, []any, error) {
	s.mu.Lock()
	s.calls = append(s.calls, m.Name)
	s.mu.Unlock()

	switch m {
	case unotype.MethodQueryInterface:
		want, ok := args[0].(*unotype.Type)
		if !ok {
			return nil, nil, fmt.Errorf("scripted: queryInterface argument is %T, want *unotype.Type", args[0])
		}

		if oid == uno.ComponentContextName && want == uno.XInterface {
			return anyOf(uno.XInterface, "ctx-1"), nil, nil
		}

		if oid == "ctx-1" && want == uno.XComponentContext {
			return anyOf(uno.XComponentContext, "ctx-1"), nil, nil
		}

		if oid == "doc-1" && s.closeOnly && want != uno.XCloseable {
			return unotype.Any{Type: unotype.TypeVoid}, nil, nil
		}

		return anyOf(want, oid), nil, nil
	case uno.GetServiceManager:
		return unotype.Interface{OID: "sm-1", Type: uno.XMultiComponentFactory}, nil, nil
	case uno.CreateInstanceWithContext:
		name, _ := args[0].(string)
		if name != uno.DesktopService {
			return nil, nil, fmt.Errorf("scripted: unexpected service %q", name)
		}
		return unotype.Interface{OID: "desktop-1", Type: uno.XInterface}, nil, nil
	case uno.LoadComponentFromURL:
		if s.loadErr != nil {
			return nil, nil, s.loadErr
		}
		return unotype.Interface{OID: "doc-1", Type: uno.XComponent}, nil, nil
	case uno.GetSupportedServiceNames:
		return s.services, nil, nil
	case uno.StoreToURL:
		if s.storeErr != nil {
			return nil, nil, s.storeErr
		}

		if len(args) > 1 {
			if props, ok := args[1].([]any); ok {
				s.mu.Lock()

				s.storeProps = slices.Clone(props)
				s.mu.Unlock()
			}
		}

		raw, _ := args[0].(string)

		u, err := url.Parse(raw)
		if err != nil {
			return nil, nil, err
		}

		if err := os.WriteFile(u.Path, s.output, 0o600); err != nil {
			return nil, nil, err
		}
		return nil, nil, nil
	case uno.Close:
		s.mu.Lock()
		s.closeCalls++
		call := s.closeCalls
		s.mu.Unlock()

		if call <= s.closeVetoes {
			return nil, nil, &urp.RemoteError{Type: uno.CloseVetoException, Message: "scripted veto"}
		}
		return nil, nil, nil
	case uno.GetComponents:
		return unotype.Interface{OID: "access-1", Type: uno.XEnumerationAccess}, nil, nil
	case uno.CreateEnumeration:
		return unotype.Interface{OID: "enum-1", Type: uno.XEnumeration}, nil, nil
	case uno.HasMoreElements:
		return false, nil, nil
	case uno.NextElement:
		return nil, nil, nil
	default:
		return nil, nil, fmt.Errorf("scripted: unexpected call %s on %q", m.Name, oid)
	}
}

func (s *scriptedTransport) Release(string, *unotype.Type) error { return nil }

func (s *scriptedTransport) Close() error {
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
	return nil
}

func (s *scriptedTransport) closeCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.closeCalls
}

// serviceQueryCount reports the number of getSupportedServiceNames calls the
// scripted peer has answered.
func (s *scriptedTransport) serviceQueryCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()

	var n int

	for _, name := range s.calls {
		if name == uno.GetSupportedServiceNames.Name {
			n++
		}
	}
	return n
}

// setServices replaces the reply scripted for getSupportedServiceNames. Tests
// only call it between conversions, never while a conversion is in flight.
func (s *scriptedTransport) setServices(services any) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.services = services
}

func (s *scriptedTransport) lastStoreProps() []any {
	s.mu.Lock()
	defer s.mu.Unlock()

	return slices.Clone(s.storeProps)
}

func TestConvertPipelineSucceeds(t *testing.T) {
	var (
		tr  = newScriptedTransport()
		c   = newScriptedConverter(t, tr, scriptedCapabilities())
		req = scriptedRequest(t)
	)

	res, err := c.Convert(context.Background(), req)
	if err != nil {
		t.Fatalf("Convert: %v", err)
	}

	if res.Status != StatusSucceeded || res.Err != nil {
		t.Fatalf("result = %+v", res)
	}

	if res.FilterName != "writer_pdf_Export" || !res.OutputValidated {
		t.Fatalf("result = %+v", res)
	}

	data, err := os.ReadFile(req.Destination)
	if err != nil || !bytes.HasPrefix(data, []byte("%PDF-")) {
		t.Fatalf("destination = %q err=%v", data, err)
	}

	if tr.closeCount() != 1 {
		t.Fatalf("close calls = %d, want 1", tr.closeCount())
	}
}

func TestConvertPipelinePassesStoreOptionsAndFilterData(t *testing.T) {
	var (
		tr  = newScriptedTransport()
		c   = newScriptedConverter(t, tr, scriptedCapabilities())
		req = scriptedRequest(t)
	)

	req.FilterData = map[string]any{"PageRange": "1"}
	req.StoreOptions = map[string]any{
		"NoThumbnail":   true,
		"FilterOptions": "UTF8,LF",
	}

	res, err := c.Convert(context.Background(), req)
	if err != nil || res.Status != StatusSucceeded {
		t.Fatalf("Convert = (%+v, %v), want succeeded", res, err)
	}

	props := tr.lastStoreProps()

	wantNames := []string{"FilterName", "Overwrite", "FilterOptions", "NoThumbnail", "FilterData"}
	if len(props) != len(wantNames) {
		t.Fatalf("storeToURL props count = %d, want %d", len(props), len(wantNames))
	}

	for i, want := range wantNames {
		if got := propName(t, props[i]); got != want {
			t.Errorf("storeToURL prop[%d] = %q, want %q", i, got, want)
		}
	}

	st, ok := props[2].(*unotype.Struct)
	if !ok {
		t.Fatalf("FilterOptions prop is %T, want *unotype.Struct", props[2])
	}

	val, ok := st.Values[2].(unotype.Any)
	if !ok || val.Type != unotype.TypeString || val.Value != "UTF8,LF" {
		t.Fatalf("FilterOptions value = %#v, want string UTF8,LF", st.Values[2])
	}
}

func TestConvertPipelineStreamsToWriter(t *testing.T) {
	var (
		tr  = newScriptedTransport()
		c   = newScriptedConverter(t, tr, scriptedCapabilities())
		dir = t.TempDir()
		src = filepath.Join(dir, "source.bin")
	)

	if err := os.WriteFile(src, []byte("source bytes"), 0o600); err != nil {
		t.Fatalf("write source: %v", err)
	}

	var out bytes.Buffer

	res, err := c.Convert(context.Background(), Request{
		Source:            src,
		DestinationWriter: &out,
		Format:            "pdf",
		AutoDetectFilter:  true,
	})
	if err != nil {
		t.Fatalf("Convert: %v", err)
	}

	if res.Status != StatusSucceeded || !bytes.HasPrefix(out.Bytes(), []byte("%PDF-")) {
		t.Fatalf("result = %+v output=%q", res, out.Bytes())
	}
}

func TestConvertPipelineLoadFailure(t *testing.T) {
	tr := newScriptedTransport()
	tr.loadErr = errors.New("uno: scripted load failure")

	res, err := newScriptedConverter(t, tr, scriptedCapabilities()).Convert(context.Background(), scriptedRequest(t))
	if err == nil {
		t.Fatal("Convert accepted a failed load")
	}

	if res.Status != StatusFailed || !strings.Contains(err.Error(), "scripted load failure") {
		t.Fatalf("result = %+v err=%v", res, err)
	}
}

func TestConvertPipelineStagingQuota(t *testing.T) {
	storeErr := errors.New("store failed")
	for _, tc := range []struct {
		name              string
		quota, outputCap  int64
		pdf               string
		storeErr, wantErr error
	}{
		{"exact fit", 16, 8, "%PDF-1.7", nil, nil},
		{"no output cap", 16, 0, "%PDF-1.7", nil, nil},
		{"no space left", 8, 8, "%PDF-1.7", nil, ErrIO},
		{"over quota", 15, 0, "%PDF-1.7", nil, ErrIO},
		{"over output limit", 17, 8, "%PDF-1.7\n", nil, ErrOutputInvalid},
		{"store failed", 17, 8, "", storeErr, storeErr},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tr := newScriptedTransport()
			tr.output, tr.storeErr = []byte(tc.pdf), tc.storeErr
			c := newScriptedConverter(t, tr, scriptedCapabilities())
			c.temp.quota = tc.quota
			c.opts.MaxTempFileSize = 8
			c.opts.Limits.MaxOutputSize = tc.outputCap

			var output bytes.Buffer

			_, err := c.Convert(t.Context(), Request{
				SourceReader: strings.NewReader("12345678"), DestinationWriter: &output, Format: "pdf", AutoDetectFilter: true,
			})
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("Convert error = %v, want %v", err, tc.wantErr)
			}

			if err == nil && output.String() != tc.pdf || err != nil && output.Len() != 0 {
				t.Fatalf("unexpected published output %q", output.String())
			}

			entries, err := os.ReadDir(c.temp.dir)
			if err != nil || len(entries) != 0 || c.temp.liveBytes() != 0 || c.temp.liveFiles() != 0 || tr.closeCount() != 1 {
				t.Fatalf("cleanup: entries=%v err=%v held=%d files=%d closes=%d", entries, err, c.temp.liveBytes(), c.temp.liveFiles(), tr.closeCount())
			}
		})
	}
}

func TestConvertPipelineFilterFailure(t *testing.T) {
	var (
		tr  = newScriptedTransport()
		c   = newScriptedConverter(t, tr, scriptedCapabilities())
		req = scriptedRequest(t)
	)

	req.Format = "docx"
	req.Destination = strings.TrimSuffix(req.Destination, filepath.Ext(req.Destination)) + ".docx"

	res, err := c.Convert(context.Background(), req)
	if err == nil || res.Status != StatusFailed {
		t.Fatalf("result = %+v err=%v", res, err)
	}

	if !errors.Is(err, ErrUnsupportedFormat) {
		t.Fatalf("err = %v, want ErrUnsupportedFormat", err)
	}
}

// FR-07/08: an unsupported document can still be closed and its worker reused.
func TestExtractUnsupportedDocumentReleasesWorker(t *testing.T) {
	tr := newScriptedTransport()
	tr.closeOnly = true
	c := newScriptedConverter(t, tr, scriptedCapabilities())

	res, err := c.Convert(t.Context(), Request{Source: scriptedRequest(t).Source, ExtractText: true})
	if res.Status != StatusFailed || !errors.Is(err, ErrUnsupportedFormat) || !errors.Is(err, uno.ErrUnsupportedInterface) {
		t.Fatalf("unexpected extraction result: %+v, %v", res, err)
	}

	if strings.Count(err.Error(), ErrUnsupportedFormat.Error()) != 1 {
		t.Errorf("expected one unsupported format message, got %v", err)
	}

	classified, ok := errors.AsType[*Error](err)
	if !ok || classified.Code != CodeUnsupportedFormat || !classified.IsReusable() {
		t.Errorf("extraction error = %v, want reusable UNSUPPORTED_FORMAT", err)
	}

	if stats := c.p.WorkerStats(); tr.closeCount() != 1 || len(stats) != 1 || stats[0].Tasks != 1 {
		t.Fatalf("close calls = %d, worker stats = %+v, want one close and one release", tr.closeCount(), stats)
	}
}

func TestConvertPipelineExportFailure(t *testing.T) {
	tr := newScriptedTransport()
	tr.storeErr = errors.New("urp: scripted store failure")
	c := newScriptedConverter(t, tr, scriptedCapabilities())

	res, err := c.Convert(context.Background(), scriptedRequest(t))
	if err == nil {
		t.Fatal("Convert accepted a failed export")
	}

	if res.Status != StatusUnknown || !errors.Is(err, ErrProtocol) {
		t.Fatalf("result = %+v err=%v", res, err)
	}
}

func TestConvertPipelineInvalidOutput(t *testing.T) {
	tr := newScriptedTransport()
	tr.output = []byte("not a pdf")
	c := newScriptedConverter(t, tr, scriptedCapabilities())

	res, err := c.Convert(context.Background(), scriptedRequest(t))
	if err == nil {
		t.Fatal("Convert accepted an invalid export")
	}

	if res.Status != StatusFailed || !errors.Is(err, ErrOutputInvalid) {
		t.Fatalf("result = %+v err=%v", res, err)
	}
}

func TestConvertPipelineCloseVetoRetried(t *testing.T) {
	tr := newScriptedTransport()
	tr.closeVetoes = 1
	c := newScriptedConverter(t, tr, scriptedCapabilities())

	res, err := c.Convert(context.Background(), scriptedRequest(t))
	if err != nil {
		t.Fatalf("Convert: %v", err)
	}

	if res.Status != StatusSucceeded || tr.closeCount() != 2 {
		t.Fatalf("result = %+v close calls=%d", res, tr.closeCount())
	}
}

func TestConvertPipelineCloseVetoExhausted(t *testing.T) {
	tr := newScriptedTransport()
	tr.closeVetoes = closeRetryAttempts
	c := newScriptedConverter(t, tr, scriptedCapabilities())

	res, err := c.Convert(context.Background(), scriptedRequest(t))
	if err == nil {
		t.Fatal("Convert accepted an exhausted close veto")
	}

	if res.Status != StatusUnknown || !errors.Is(err, ErrCleanupFailed) {
		t.Fatalf("result = %+v err=%v", res, err)
	}

	if got := tr.closeCount(); got != closeRetryAttempts {
		t.Fatalf("close called %d times, want %d", got, closeRetryAttempts)
	}
}

// FR-05/08: a secondary close failure makes the worker unsafe even when
// the filter error presented to the caller is normally reusable.
func TestConvertPipelineFilterFailureAndCloseVeto(t *testing.T) {
	tr := newScriptedTransport()
	tr.closeVetoes = closeRetryAttempts
	c := newScriptedConverter(t, tr, scriptedCapabilities())
	req := scriptedRequest(t)
	req.Format = "docx"
	req.Destination = strings.TrimSuffix(req.Destination, filepath.Ext(req.Destination)) + ".docx"

	res, err := c.Convert(t.Context(), req)
	if !errors.Is(err, ErrUnsupportedFormat) || res.Status != StatusFailed || tr.closeCount() != closeRetryAttempts {
		t.Fatalf("result = %+v err=%v close calls=%d", res, err, tr.closeCount())
	}
	// Only Release increments the recycling counter. Drain may already
	// have finished its health probe by the time Convert returns.
	if stats := c.p.WorkerStats(); len(stats) != 1 || stats[0].Tasks != 0 {
		t.Fatalf("worker released without a health check after veto: %+v", stats)
	}
}

func TestConvertPipelineWriterFailure(t *testing.T) {
	var (
		tr  = newScriptedTransport()
		c   = newScriptedConverter(t, tr, scriptedCapabilities())
		dir = t.TempDir()
		src = filepath.Join(dir, "source.bin")
	)

	if err := os.WriteFile(src, []byte("source bytes"), 0o600); err != nil {
		t.Fatalf("write source: %v", err)
	}

	res, err := c.Convert(context.Background(), Request{
		Source:            src,
		DestinationWriter: failingWriter{},
		Format:            "pdf",
		AutoDetectFilter:  true,
	})
	if err == nil {
		t.Fatal("Convert accepted a failing writer")
	}

	if res.Status != StatusFailed || !errors.Is(err, ErrIO) {
		t.Fatalf("result = %+v err=%v", res, err)
	}
}

// The following tests exercise the C7 connection-level service-name cache
// through the full scripted conversion pipeline (no live LibreOffice). The
// scripted peer counts getSupportedServiceNames roundtrips, which is the
// observable signal that a cache hit avoided remote traffic.

func TestConvertPipelineServiceCacheSameClassReuses(t *testing.T) {
	var (
		tr  = newScriptedTransport()
		c   = newScriptedConverter(t, tr, cacheTestCapabilities())
		src = cacheTestFixture(t, "sample.docx")
	)

	cacheTestClass(t, src)
	tr.setServices([]any{"com.sun.star.text.TextDocument"})

	for i := range 2 {
		res, err := c.Convert(context.Background(), cacheTestRequest(t, src, "writer_pdf_Export"))
		if err != nil {
			t.Fatalf("conversion %d: %v", i+1, err)
		}

		if res.FilterName != "writer_pdf_Export" {
			t.Fatalf("conversion %d filter = %q, want writer_pdf_Export", i+1, res.FilterName)
		}
	}

	if got := tr.serviceQueryCount(); got != 1 {
		t.Fatalf("getSupportedServiceNames calls = %d, want 1 (first conversion only)", got)
	}
}

func TestConvertPipelineServiceCacheStaleEntryFallsBack(t *testing.T) {
	t.Run("authoritative query recovers the correct filter", func(t *testing.T) {
		var (
			tr  = newScriptedTransport()
			c   = newScriptedConverter(t, tr, cacheTestCapabilities())
			src = cacheTestFixture(t, "sample.docx")
		)

		cacheTestClass(t, src)

		// The first authoritative answer populates the cache with a service
		// list that only fits the calc filter (a misclassified cache entry).
		tr.setServices([]any{"com.sun.star.sheet.SpreadsheetDocument"})

		primed, err := c.Convert(context.Background(), cacheTestRequest(t, src, "calc_pdf_Export"))
		if err != nil {
			t.Fatalf("prime conversion: %v", err)
		}

		if primed.FilterName != "calc_pdf_Export" {
			t.Fatalf("prime filter = %q, want calc_pdf_Export", primed.FilterName)
		}

		// The mismatched entry is invalidated at prime time, so the next
		// conversion must issue a fresh authoritative query and resolve the
		// writer filter correctly.
		tr.setServices([]any{"com.sun.star.text.TextDocument"})

		res, err := c.Convert(context.Background(), cacheTestRequest(t, src, "writer_pdf_Export"))
		if err != nil {
			t.Fatalf("fallback conversion: %v", err)
		}

		if res.FilterName != "writer_pdf_Export" {
			t.Fatalf("fallback filter = %q, want writer_pdf_Export", res.FilterName)
		}

		if got := tr.serviceQueryCount(); got != 2 {
			t.Fatalf("getSupportedServiceNames calls = %d, want 2 (prime + authoritative fallback)", got)
		}
	})

	t.Run("authoritative query failure stays an OpFilter protocol error", func(t *testing.T) {
		var (
			tr  = newScriptedTransport()
			c   = newScriptedConverter(t, tr, cacheTestCapabilities())
			src = cacheTestFixture(t, "sample.docx")
		)

		cacheTestClass(t, src)

		tr.setServices([]any{"com.sun.star.sheet.SpreadsheetDocument"})

		if _, err := c.Convert(context.Background(), cacheTestRequest(t, src, "calc_pdf_Export")); err != nil {
			t.Fatalf("prime conversion: %v", err)
		}

		// A malformed service reply makes the authoritative query fail after
		// the stale cache entry broke filter resolution.
		tr.setServices("not a service sequence")

		res, err := c.Convert(context.Background(), cacheTestRequest(t, src, "writer_pdf_Export"))
		if err == nil {
			t.Fatal("conversion accepted a failed authoritative service query")
		}

		if !errors.Is(err, ErrProtocol) {
			t.Fatalf("err = %v, want ErrProtocol", err)
		}

		if res.Status != StatusFailed {
			t.Fatalf("status = %v, want Failed", res.Status)
		}

		cerr, ok := errors.AsType[*Error](err)
		if !ok {
			t.Fatalf("err = %v, want *engine.Error", err)
		}

		if cerr.Op != OpFilter || cerr.Code != CodeProtocol {
			t.Fatalf("error op/code = %s/%s, want %s/%s", cerr.Op, cerr.Code, OpFilter, CodeProtocol)
		}
	})
}

func TestConvertPipelineServiceCacheIsPerClass(t *testing.T) {
	var (
		tr       = newScriptedTransport()
		c        = newScriptedConverter(t, tr, cacheTestCapabilities())
		textSrc  = cacheTestFixture(t, "sample.docx")
		sheetSrc = cacheTestFixture(t, "sample.xlsx")
	)

	textHint := cacheTestClass(t, textSrc)
	sheetHint := cacheTestClass(t, sheetSrc)

	if textHint == sheetHint {
		t.Fatalf("fixtures share class hint %q; distinct classes are required", textHint)
	}

	tr.setServices([]any{"com.sun.star.text.TextDocument"})

	res, err := c.Convert(context.Background(), cacheTestRequest(t, textSrc, "writer_pdf_Export"))
	if err != nil || res.FilterName != "writer_pdf_Export" {
		t.Fatalf("text conversion: res=%+v err=%v", res, err)
	}

	if got := tr.serviceQueryCount(); got != 1 {
		t.Fatalf("after text conversion calls = %d, want 1", got)
	}

	tr.setServices([]any{"com.sun.star.sheet.SpreadsheetDocument"})

	res, err = c.Convert(context.Background(), cacheTestRequest(t, sheetSrc, "calc_pdf_Export"))
	if err != nil || res.FilterName != "calc_pdf_Export" {
		t.Fatalf("sheet conversion: res=%+v err=%v", res, err)
	}

	if got := tr.serviceQueryCount(); got != 2 {
		t.Fatalf("after sheet conversion calls = %d, want 2 (different classes must not share entries)", got)
	}

	// Repeating the first class must reuse its own entry; a wrong reply here
	// would force a fallback and increase the query count (or change the filter).
	tr.setServices([]any{"com.sun.star.sheet.SpreadsheetDocument"})

	res, err = c.Convert(context.Background(), cacheTestRequest(t, textSrc, "writer_pdf_Export"))
	if err != nil || res.FilterName != "writer_pdf_Export" {
		t.Fatalf("repeated text conversion: res=%+v err=%v", res, err)
	}

	if got := tr.serviceQueryCount(); got != 2 {
		t.Fatalf("after repeated text conversion calls = %d, want 2", got)
	}
}

// TestConvertPipelineServiceCacheRejectsInconsistentMiss closes the silent
// wrong-filter hole: a text-hinted source whose miss-time authoritative reply
// reports spreadsheet services must not leave that mapping cached. An
// auto-detect conversion of the same source would otherwise pick
// calc_pdf_Export from the stale entry without any remote re-query.
func TestConvertPipelineServiceCacheRejectsInconsistentMiss(t *testing.T) {
	var (
		tr  = newScriptedTransport()
		c   = newScriptedConverter(t, tr, cacheTestCapabilities())
		src = cacheTestFixture(t, "sample.docx")
	)

	cacheTestClass(t, src)

	tr.setServices([]any{"com.sun.star.sheet.SpreadsheetDocument"})

	primed, err := c.Convert(context.Background(), cacheTestRequest(t, src, "calc_pdf_Export"))
	if err != nil || primed.FilterName != "calc_pdf_Export" {
		t.Fatalf("prime conversion: res=%+v err=%v", primed, err)
	}

	// The mismatch was detected on the miss, so the wrong entry is gone.
	tr.setServices([]any{"com.sun.star.text.TextDocument"})

	autoReq := cacheTestRequest(t, src, "")
	autoReq.AutoDetectFilter = true

	res, err := c.Convert(context.Background(), autoReq)
	if err != nil {
		t.Fatalf("auto-detect conversion: %v", err)
	}

	if res.FilterName != "writer_pdf_Export" {
		t.Fatalf("auto-detect filter = %q, want writer_pdf_Export", res.FilterName)
	}

	if got := tr.serviceQueryCount(); got != 2 {
		t.Fatalf("getSupportedServiceNames calls = %d, want 2 (wrong entry was invalidated)", got)
	}
}

// TestConvertPipelineServiceCacheBypassedByLoadOptions closes the C7 gap where
// a custom MediaDescriptor could force LibreOffice to load the same bytes as a
// different document type: the content-class cache key (derived from local
// sniffing) would then hit and return the first document family's services even
// though the authoritative reply reports another family. With an explicit
// export filter of the cached family, ResolveFilter would succeed and silently
// export with the wrong filter. Any non-empty LoadOptions now disable the hint,
// so the second task takes an authoritative query and writes no cache entry.
func TestConvertPipelineServiceCacheBypassedByLoadOptions(t *testing.T) {
	var (
		tr  = newScriptedTransport()
		c   = newScriptedConverter(t, tr, cacheTestCapabilities())
		src = cacheTestFixture(t, "sample.docx")
	)

	cacheTestClass(t, src)

	// Default load: the authoritative text-family answer populates the cache
	// under the source's content class ("ooxml:word" → text family).
	tr.setServices([]any{serviceTextDocument})

	primed, err := c.Convert(context.Background(), cacheTestRequest(t, src, "writer_pdf_Export"))
	if err != nil || primed.FilterName != "writer_pdf_Export" {
		t.Fatalf("prime conversion: res=%+v err=%v", primed, err)
	}

	if got := tr.serviceQueryCount(); got != 1 {
		t.Fatalf("after prime: getSupportedServiceNames calls = %d, want 1", got)
	}

	// LoadOptions.FilterName forces a different document type from the same
	// bytes; the scripted peer now reports spreadsheet services for the load.
	tr.setServices([]any{serviceSpreadsheetDocument})

	req := cacheTestRequest(t, src, "")
	req.AutoDetectFilter = true
	req.LoadOptions = map[string]any{"FilterName": "writer8"}

	res, err := c.Convert(context.Background(), req)
	if err != nil {
		t.Fatalf("LoadOptions conversion: %v", err)
	}

	// The authoritative spreadsheet services (not the cached text list) drive
	// auto-detection, so calc_pdf_Export is selected. Without the bypass the
	// first conversion's entry would be hit and writer_pdf_Export chosen.
	if res.FilterName != "calc_pdf_Export" {
		t.Fatalf("LoadOptions conversion filter = %q, want calc_pdf_Export", res.FilterName)
	}

	if got := tr.serviceQueryCount(); got != 2 {
		t.Fatalf("getSupportedServiceNames calls = %d, want 2 (LoadOptions must bypass the cache)", got)
	}

	// A plain third conversion must still reuse the original entry: the bypass
	// neither wrote a new entry nor evicted the existing one.
	tr.setServices([]any{servicePresentationDocument}) // wrong reply; must not be consulted

	plain, err := c.Convert(context.Background(), cacheTestRequest(t, src, "writer_pdf_Export"))
	if err != nil || plain.FilterName != "writer_pdf_Export" {
		t.Fatalf("plain conversion after bypass: res=%+v err=%v", plain, err)
	}

	if got := tr.serviceQueryCount(); got != 2 {
		t.Fatalf("getSupportedServiceNames calls = %d, want 2 (plain task must hit cache)", got)
	}
}

func newScriptedTransport() *scriptedTransport {
	return &scriptedTransport{
		services: []any{"com.sun.star.text.TextDocument"},
		output:   []byte("%PDF-1.7 scripted\n"),
	}
}

func anyOf(t *unotype.Type, oid string) unotype.Any {
	return unotype.Any{Type: t, Value: unotype.Interface{OID: oid, Type: t}}
}

func scriptedCapabilities() *uno.Capabilities {
	return uno.NewCapabilities(uno.RuntimeInfo{ProductName: "LibreOffice", Version: "26.8.0.0"}, []uno.Filter{
		{
			Name:            "writer_pdf_Export",
			UIName:          "PDF",
			DocumentService: "com.sun.star.text.TextDocument",
			Type:            "writer_pdf_Export",
			Flags:           uno.FilterExport,
			Extensions:      []string{"pdf"},
		},
	})
}

func cacheTestCapabilities() *uno.Capabilities {
	return uno.NewCapabilities(uno.RuntimeInfo{ProductName: "LibreOffice", Version: "26.8.0.0"}, []uno.Filter{
		{
			Name:            "writer_pdf_Export",
			DocumentService: "com.sun.star.text.TextDocument",
			Type:            "writer_pdf_Export",
			Flags:           uno.FilterExport,
			Extensions:      []string{"pdf"},
		},
		{
			Name:            "calc_pdf_Export",
			DocumentService: "com.sun.star.sheet.SpreadsheetDocument",
			Type:            "calc_pdf_Export",
			Flags:           uno.FilterExport,
			Extensions:      []string{"pdf"},
		},
	})
}

// cacheTestFixture copies a real document fixture into a private temp dir so
// the classifier sees its true container content instead of a scratch file.
func cacheTestFixture(t *testing.T, name string) string {
	t.Helper()

	data, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}

	path := filepath.Join(t.TempDir(), name)

	if err := os.WriteFile(path, data, 0o600); err != nil { //nolint:gosec // path is a t.TempDir output built from a fixed fixture name.
		t.Fatalf("write fixture %s: %v", name, err)
	}
	return path
}

// cacheTestClass asserts the fixture produces a usable class hint (the cache
// is keyed by hint; ClassUnknown always goes straight to the authoritative
// query and cannot exercise caching).
func cacheTestClass(t *testing.T, path string) string {
	t.Helper()

	hint := string(container.Classify(path))
	if hint == "" {
		t.Fatalf("container.Classify(%q) = ClassUnknown; need a classified source for the C7 cache", path)
	}
	return hint
}

func cacheTestRequest(t *testing.T, src, filterName string) Request {
	t.Helper()

	return Request{
		Source:      src,
		Destination: filepath.Join(t.TempDir(), "out.pdf"),
		Format:      "pdf",
		FilterName:  filterName,
		Overwrite:   true,
	}
}

// newScriptedConverter builds a Converter whose worker session is backed by
// tr, so the full convert pipeline runs without LibreOffice.
func newScriptedConverter(t *testing.T, tr *scriptedTransport, caps *uno.Capabilities) *Converter {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	sess, err := uno.NewSessionWithTransport(ctx, tr, uno.ComponentContextName, testLogger())
	if err != nil {
		t.Fatalf("NewSessionWithTransport: %v", err)
	}

	us := worker.NewUnoSessionWithCapabilities(sess, caps)
	dial := func(context.Context, string, *slog.Logger) (worker.Session, error) { return us, nil }

	staging := filepath.Join(t.TempDir(), "staging")
	if mkdirErr := os.Mkdir(staging, 0o700); mkdirErr != nil {
		t.Fatalf("mkdir staging: %v", mkdirErr)
	}

	c, err := NewWithContext(ctx,
		WithEndpoint("127.0.0.1:2002"),
		WithPoolDial(dial),
		WithTempDir(staging),
		WithWorkerTimeout(5*time.Second),
		WithMaxWorkers(1),
		WithQueueSize(1),
		WithLogger(testLogger()),
	)
	if err != nil {
		t.Fatalf("NewWithContext: %v", err)
	}

	t.Cleanup(func() { _ = c.Close() })

	return c
}

func scriptedRequest(t *testing.T) Request {
	t.Helper()

	dir := t.TempDir()

	src := filepath.Join(dir, "source.bin")
	if err := os.WriteFile(src, []byte("source bytes"), 0o600); err != nil {
		t.Fatalf("write source: %v", err)
	}

	return Request{
		Source:           src,
		Destination:      filepath.Join(dir, "out.pdf"),
		Format:           "pdf",
		AutoDetectFilter: true,
		Overwrite:        true,
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("scripted writer failure") }
