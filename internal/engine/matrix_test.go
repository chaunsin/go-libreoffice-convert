// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package engine

// Version matrix suite (FR-16 / AC-019). TestVersionMatrix runs the FR-16
// checklist against whatever runtime LO_TEST_ENDPOINT points at, so the same
// test produces a comparable record for every version in the A3 matrix
// (26.8.x primary, 26.2.x compatibility floor). PDF quality is judged by
// signature and page count only — FR-16 forbids cross-version binary
// comparison and rendering metrics without a fixed machine/font set.

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"testing"
	"time"

	"github.com/chaunsin/go-libreoffice-convert/internal/uno"
	"github.com/chaunsin/go-libreoffice-convert/internal/unotype"
)

// pdfCountRe matches the page-tree /Count entries; the largest one is the
// document page count (the root Pages node carries the total for the flat
// page trees LibreOffice emits).
var pdfCountRe = regexp.MustCompile(`/Count\s+(\d+)`)

// TestVersionMatrix runs the FR-16 checklist and prints a MATRIX record line
// for the compatibility log (docs/compatibility.md).
func TestVersionMatrix(t *testing.T) {
	c := newConverterForTest(t)

	ctx, cancel := convertCtx()
	defer cancel()

	endpoint := testEndpoint(t)

	// Step 1+2: the URP connection and the ComponentContext are proven by
	// New() succeeding with a capability snapshot and a readable Runtime.
	caps, err := c.Capabilities(ctx)
	if err != nil {
		t.Fatalf("MATRIX step1/2 urp+componentcontext: %v", err)
	}

	filters := caps.Filters
	t.Logf("MATRIX step1 urp_connection PASS endpoint=%s filters=%d", endpoint, len(filters))
	t.Logf("MATRIX step2 component_context PASS product=%q version=%q buildID=%q", caps.ProductName, caps.Version, caps.BuildID)

	// Step 3+4: the Desktop load and the FR-16 interface query set.
	if err := matrixInterfaceProbe(t, endpoint); err != nil {
		t.Fatalf("MATRIX step3/4 desktop+interfaces: %v", err)
	}

	t.Log("MATRIX step3 desktop_load PASS")
	t.Log("MATRIX step4 interface_queries PASS (XServiceInfo XStorable XCloseable XMultiServiceFactory)")

	// Step 5: the three document families to PDF with page counts.
	cases := []struct {
		name string
		src  string
	}{
		{"docx", "testdata/sample.docx"},
		{"xlsx", "testdata/sample.xlsx"},
		{"pptx", "testdata/sample.pptx"},
	}

	for _, tc := range cases {
		out := filepath.Join(t.TempDir(), "matrix-"+tc.name+".pdf")

		start := time.Now()

		res, err := c.Convert(ctx, Request{
			Source: tc.src, Destination: out, Format: "pdf",
			AutoDetectFilter: true, ReadOnly: true,
		})
		if err != nil || res.Err != nil {
			t.Fatalf("MATRIX step5 %s: %v / %v", tc.name, err, res.Err)
		}

		data, err := os.ReadFile(out) //nolint:gosec // path is a t.TempDir output of this test.
		if err != nil {
			t.Fatalf("read %s output: %v", tc.name, err)
		}

		if !bytes.HasPrefix(data, []byte("%PDF-")) {
			t.Fatalf("MATRIX step5 %s: output lacks the PDF signature", tc.name)
		}

		pages := pdfPageCount(data)
		if pages <= 0 {
			t.Fatalf("MATRIX step5 %s: page count = %d", tc.name, pages)
		}

		t.Logf("MATRIX step5 %s PASS pages=%d size=%d duration=%s", tc.name, pages, res.Size, time.Since(start))
	}

	// Step 6: close-then-repeat — every family converts a second time right
	// after the first (no state residue between loads).
	for _, tc := range cases {
		out := filepath.Join(t.TempDir(), "matrix-repeat-"+tc.name+".pdf")

		res, err := c.Convert(ctx, Request{
			Source: tc.src, Destination: out, Format: "pdf",
			AutoDetectFilter: true, ReadOnly: true,
		})
		if err != nil || res.Err != nil {
			t.Fatalf("MATRIX step6 %s: %v / %v", tc.name, err, res.Err)
		}
	}

	t.Log("MATRIX step6 close_then_repeat PASS (docx/xlsx/pptx)")
	t.Logf("MATRIX RESULT version=%q product=%q buildID=%q filters=%d PASS", caps.Version, caps.ProductName, caps.BuildID, len(filters))
}

// pdfPageCount extracts the page count from a PDF produced by LibreOffice.
func pdfPageCount(data []byte) int {
	count := 0

	for _, m := range pdfCountRe.FindAllSubmatch(data, -1) {
		if n, err := strconv.Atoi(string(m[1])); err == nil && n > count {
			count = n
		}
	}
	return count
}

// matrixInterfaceProbe dials a private session, loads a document through the
// Desktop and queries the FR-16 interface set.
func matrixInterfaceProbe(t *testing.T, endpoint string) error {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	session, err := uno.Dial(ctx, unoURLForTest(endpoint), testLogger())
	if err != nil {
		return fmt.Errorf("dial: %w", err)
	}

	defer func() { _ = session.Close() }()

	src, err := filepath.Abs("testdata/sample.docx")
	if err != nil {
		return fmt.Errorf("abs path: %w", err)
	}

	url, err := uno.FileURL(src)
	if err != nil {
		return fmt.Errorf("file url: %w", err)
	}

	doc, err := session.LoadComponent(ctx, url, []any{
		uno.PropertyValueOf("Hidden", unotype.Any{Type: unotype.TypeBoolean, Value: true}),
		uno.PropertyValueOf("ReadOnly", unotype.Any{Type: unotype.TypeBoolean, Value: true}),
		uno.PropertyValueOf("MacroExecutionMode", unotype.Any{Type: unotype.TypeShort, Value: int16(0)}),
		uno.PropertyValueOf("UpdateDocMode", unotype.Any{Type: unotype.TypeShort, Value: int16(0)}),
	})
	if err != nil {
		return fmt.Errorf("load: %w", err)
	}

	si, err := doc.QueryInterface(ctx, uno.XServiceInfo)
	if err != nil {
		return fmt.Errorf("XServiceInfo: %w", err)
	}

	if _, _, callErr := si.Call(ctx, uno.GetSupportedServiceNames); callErr != nil {
		return fmt.Errorf("getSupportedServiceNames: %w", callErr)
	}

	storable, err := doc.QueryInterface(ctx, uno.XStorable)
	if err != nil {
		return fmt.Errorf("XStorable: %w", err)
	}

	_ = storable

	closeable, err := doc.QueryInterface(ctx, uno.XCloseable)
	if err != nil {
		return fmt.Errorf("XCloseable: %w", err)
	}

	mf, err := doc.QueryInterface(ctx, uno.XMultiServiceFactory)
	if err != nil {
		return fmt.Errorf("XMultiServiceFactory: %w", err)
	}

	if _, _, callErr := mf.Call(ctx, uno.GetAvailableServiceNames); callErr != nil {
		return fmt.Errorf("getAvailableServiceNames: %w", callErr)
	}

	if _, _, callErr := closeable.Call(ctx, uno.Close, false); callErr != nil {
		return fmt.Errorf("close: %w", callErr)
	}
	return nil
}

// unoURLForTest builds the UNO connection URL for a bare host:port endpoint.
func unoURLForTest(endpoint string) string {
	host, port, err := net.SplitHostPort(endpoint)
	if err != nil {
		return "uno:socket,host=" + endpoint + ";urp;StarOffice.ComponentContext"
	}

	return fmt.Sprintf("uno:socket,host=%s,port=%s;urp;StarOffice.ComponentContext", host, port)
}
