// Copyright (c) 2026-2027 chaunsin
// SPDX-License-Identifier: Apache-2.0

package engine

// Integration tests run the SDK against a real LibreOffice runtime. They are
// skipped unless LO_TEST_ENDPOINT names the URP endpoint of a scratch
// instance (bare host:port, or a full UNO URL whose port is extracted).
// The SDK never starts LibreOffice itself (AGENTS.md H3); an operator starts
// it first, for example:
//
//	soffice --headless --norestore --nodefault --nofirststartwizard \
//	  '-env:UserInstallation=file:///tmp/lo-go-sdk-m0-profile' \
//	  '--accept=socket,host=127.0.0.1,port=2002;urp;StarOffice.ComponentContext'
//
// WARNING: TestIntegrationReconnectLifecycle kills the process listening on
// the endpoint port and respawns its own scratch runtime. Point
// LO_TEST_ENDPOINT only at an instance that may be killed.

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/chaunsin/go-libreoffice-convert/internal/container"
	"github.com/chaunsin/go-libreoffice-convert/internal/interaction"
	"github.com/chaunsin/go-libreoffice-convert/internal/uno"
	"github.com/chaunsin/go-libreoffice-convert/internal/worker"
)

const testEndpointEnv = "LO_TEST_ENDPOINT"

// sofficeBinEnv optionally overrides the LibreOffice binary used to respawn a
// scratch runtime in TestIntegrationReconnectLifecycle.
const sofficeBinEnv = "LO_TEST_SOFFICE"

// TestIntegrationConvertDocumentFamilies verifies the FR-04 split for the
// three document families (AC-002, AC-003): the auto-resolved filter names,
// the populated Result and a validated PDF output.
func TestIntegrationConvertDocumentFamilies(t *testing.T) {
	c := newConverterForTest(t)

	cases := []struct {
		name   string
		src    string
		filter string
	}{
		{"docx", "testdata/sample.docx", "writer_pdf_Export"},
		{"xlsx", "testdata/sample.xlsx", "calc_pdf_Export"},
		{"pptx", "testdata/sample.pptx", "impress_pdf_Export"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out := filepath.Join(t.TempDir(), "out.pdf")

			ctx, cancel := convertCtx()
			defer cancel()

			res, err := c.Convert(ctx, Request{
				Source:           tc.src,
				Destination:      out,
				Format:           "pdf",
				AutoDetectFilter: true,
				ReadOnly:         true,
			})
			if err != nil || res.Err != nil {
				t.Fatalf("convert %s: %v / %v", tc.src, err, res.Err)
			}

			if res.FilterName != tc.filter {
				t.Errorf("filter = %s, want %s", res.FilterName, tc.filter)
			}

			if res.Size <= 0 {
				t.Errorf("size = %d", res.Size)
			}

			if !res.OutputValidated {
				t.Error("pdf output must pass the signature table (OutputValidated)")
			}

			if res.Duration <= 0 || res.LoadDuration <= 0 || res.ExportDuration <= 0 {
				t.Errorf("timings not recorded: %+v", res)
			}

			assertPDF(t, out)
		})
	}
}

// TestIntegrationConvertFilterData verifies per-filter export options reach
// storeToURL as a typed sequence<PropertyValue> and are accepted by a real
// LibreOffice (FR-04 personalized parameters). The map exercises the three UNO
// scalar shapes the encoder emits: string (PageRange), boolean (ExportBookmarks)
// and long (Quality). A wrong UNO type would raise a remote exception here.
func TestIntegrationConvertFilterData(t *testing.T) {
	c := newConverterForTest(t)

	out := filepath.Join(t.TempDir(), "out.pdf")

	ctx, cancel := convertCtx()
	defer cancel()

	res, err := c.Convert(ctx, Request{
		Source: "testdata/sample.docx", Destination: out, Format: "pdf",
		AutoDetectFilter: true, ReadOnly: true,
		FilterData: map[string]any{
			"PageRange":       "1",
			"ExportBookmarks": true,
			"Quality":         int32(90),
		},
	})
	if err != nil || res.Err != nil {
		t.Fatalf("convert with FilterData: %v / %v", err, res.Err)
	}

	if res.Size <= 0 || !res.OutputValidated {
		t.Errorf("FilterData export not validated: %+v", res)
	}

	assertPDF(t, out)
}

// TestIntegrationConvertStreamIO covers the byte-stream path (FR-20): the
// input is staged, the validated export is streamed to the writer.
func TestIntegrationConvertStreamIO(t *testing.T) {
	c := newConverterForTest(t)

	src, err := os.ReadFile("testdata/sample.docx")
	if err != nil {
		t.Fatalf("read sample: %v", err)
	}

	var buf bytes.Buffer

	ctx, cancel := convertCtx()
	defer cancel()

	res, err := c.Convert(ctx, Request{
		SourceReader: bytes.NewReader(src), DestinationWriter: &buf,
		Format: "pdf", AutoDetectFilter: true,
	})
	if err != nil || res.Err != nil {
		t.Fatalf("stream convert: %v / %v", err, res.Err)
	}

	if res.Size <= 0 || int64(buf.Len()) != res.Size {
		t.Errorf("size = %d, buffer = %d", res.Size, buf.Len())
	}

	if !bytes.HasPrefix(buf.Bytes(), []byte("%PDF-")) {
		t.Error("streamed output does not start with the PDF signature")
	}
}

func TestIntegrationDirectStream(t *testing.T) {
	c := newConverterForTest(t)
	for _, extension := range []string{"docx", "xlsx", "pptx"} {
		t.Run(extension, func(t *testing.T) {
			input, err := os.ReadFile("testdata/sample." + extension)
			if err != nil {
				t.Fatal(err)
			}

			var out bytes.Buffer

			res, err := c.Convert(t.Context(), Request{
				SourceReader: bytes.NewReader(input), DestinationWriter: &out,
				Format: "pdf", AutoDetectFilter: true, ReadOnly: true, DirectStream: true,
			})
			if err != nil {
				t.Fatal(err)
			}

			if !res.OutputValidated || res.Size != int64(out.Len()) || !bytes.HasPrefix(out.Bytes(), []byte("%PDF-")) {
				t.Fatalf("invalid PDF result: %+v", res)
			}
		})
	}

	if m := c.Metrics(); m.StagedBytes != 0 || m.TempFilesLive != 0 || m.TempBytesLive != 0 {
		t.Fatalf("direct streaming staged data: %+v", m)
	}
}

func TestIntegrationTaskRetryBeforeDispatch(t *testing.T) {
	addr := testEndpoint(t)

	c, err := New(
		WithLogger(testLogger()),
		WithEndpoints([]string{"127.0.0.1:1", "127.0.0.1:2"}),
		WithPoolDial(func(ctx context.Context, _ string, log *slog.Logger) (worker.Session, error) {
			return worker.NewUnoSession(ctx, addr, log)
		}),
		WithRetryPolicy(RetryPolicy{MaxAttempts: 1}),
	)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = c.Close() })

	first, err := c.p.Acquire(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	other, err := c.p.Acquire(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	session, ok := first.UnoSession()
	if !ok {
		t.Fatal("expected real UNO session")
	}

	if closeErr := session.RawConn().Close(); closeErr != nil {
		t.Fatal(closeErr)
	}

	c.p.Release(first)
	c.p.Release(other)

	out := filepath.Join(t.TempDir(), "retry.pdf")

	res, err := c.Convert(t.Context(), Request{
		Source: "testdata/sample.docx", Destination: out,
		Format: "pdf", AutoDetectFilter: true, ReadOnly: true,
	})
	if err != nil || res.Worker != other.Endpoint() {
		t.Fatalf("convert after leasing a disconnected worker: result=%+v err=%v", res, err)
	}

	assertPDF(t, out)

	if m := c.Metrics(); m.TasksStarted != 1 || m.TasksSucceeded != 1 ||
		m.TaskRetries != 1 || m.TasksRetried != 1 || m.ExportCount != 1 {
		t.Fatalf("unexpected task replay metrics: %+v", m)
	}
}

// TestIntegrationEncryptedDocument verifies that loading a password
// protected document fails with ErrEncryptedDocument (AC-009 family).
func TestIntegrationEncryptedDocument(t *testing.T) {
	endpoint := testEndpoint(t)

	encPath := filepath.Join(t.TempDir(), "encrypted.odt")

	newEncryptedFixture(t, endpoint, encPath)

	c := newConverterForTest(t)

	ctx, cancel := convertCtx()
	defer cancel()

	res, err := c.Convert(ctx, Request{
		Source: encPath, Destination: filepath.Join(t.TempDir(), "out.pdf"),
		Format: "pdf", AutoDetectFilter: true, ReadOnly: true,
	})
	if err == nil || res.Err == nil {
		t.Fatalf("converting an encrypted document must fail; result %+v, err %v", res, err)
	}

	if !errors.Is(res.Err, ErrEncryptedDocument) {
		t.Fatalf("err = %v, want the ErrEncryptedDocument chain", res.Err)
	}
}

// TestIntegrationUnsupportedFormatAndUnknownFilter verifies the
// filter-resolution sentinels against the real capability table (AC-007).
func TestIntegrationUnsupportedFormatAndUnknownFilter(t *testing.T) {
	c := newConverterForTest(t)

	ctx, cancel := convertCtx()
	defer cancel()

	res, err := c.Convert(ctx, Request{
		Source: "testdata/sample.docx", Destination: filepath.Join(t.TempDir(), "out.xyz"),
		Format: "xyz", AutoDetectFilter: true, ReadOnly: true,
	})
	if err == nil || res.Err == nil {
		t.Fatalf("format xyz must fail; result %+v, err %v", res, err)
	}

	if !errors.Is(res.Err, ErrUnsupportedFormat) {
		t.Fatalf("err = %v, want the ErrUnsupportedFormat chain", res.Err)
	}

	res2, err2 := c.Convert(ctx, Request{
		Source:      "testdata/sample.docx",
		Destination: filepath.Join(t.TempDir(), "out.pdf"),
		FilterName:  "no_such_filter_xyz", ReadOnly: true,
	})
	if err2 == nil || res2.Err == nil {
		t.Fatalf("unknown filter must fail; result %+v, err %v", res2, err2)
	}

	if !errors.Is(res2.Err, ErrFilterNotFound) {
		t.Fatalf("err = %v, want the ErrFilterNotFound chain", res2.Err)
	}
}

// TestIntegrationUnwritableOutputDir verifies that a task whose destination
// directory rejects writes fails with a file-family code (AC-006 family).
func TestIntegrationUnwritableOutputDir(t *testing.T) {
	c := newConverterForTest(t)

	dir := t.TempDir()

	if err := os.Chmod(dir, 0o555); err != nil { //nolint:gosec // 0555 is the required read-only fixture mode.
		t.Fatalf("chmod: %v", err)
	}

	t.Cleanup(func() {
		_ = os.Chmod(dir, 0o700) //nolint:gosec // restore the fixture directory so t.TempDir cleanup can remove it.
	})

	ctx, cancel := convertCtx()
	defer cancel()

	res, err := c.Convert(ctx, Request{
		Source: "testdata/sample.docx", Destination: filepath.Join(dir, "out.pdf"),
		Format: "pdf", AutoDetectFilter: true, ReadOnly: true,
	})
	if err == nil || res.Err == nil {
		t.Fatalf("conversion into a read-only directory must fail; result %+v, err %v", res, err)
	}

	cerr, ok := errors.AsType[*Error](res.Err)
	if !ok {
		t.Fatalf("err = %v, want a *Error", res.Err)
	}

	if cerr.Code != CodeIO && cerr.Code != CodeOutputInvalid {
		t.Fatalf("code = %s, want IO or OUTPUT_INVALID; err %v", cerr.Code, res.Err)
	}
}

// TestIntegrationCapabilitiesAndRuntime verifies the public capability and
// runtime views against the live FilterFactory (AC-005, AC-014).
func TestIntegrationCapabilitiesAndRuntime(t *testing.T) {
	c := newConverterForTest(t)

	endpoint := testEndpoint(t)

	ctx, cancel := convertCtx()
	defer cancel()

	caps, err := c.Capabilities(ctx)
	if err != nil {
		t.Fatalf("Capabilities: %v", err)
	}

	if caps.Endpoint != endpoint {
		t.Errorf("endpoint = %s, want %s", caps.Endpoint, endpoint)
	}

	if len(caps.Filters) == 0 {
		t.Fatal("empty filter table")
	}

	found := false

	for _, f := range caps.Filters {
		if f.Name != "writer_pdf_Export" {
			continue
		}

		found = true

		if !f.Export {
			t.Errorf("writer_pdf_Export Export = false")
		}

		if f.DocumentService != "com.sun.star.text.TextDocument" {
			t.Errorf("DocumentService = %s", f.DocumentService)
		}
	}

	if !found {
		t.Error("writer_pdf_Export missing from the capability table")
	}

	rt, err := c.Runtime(ctx)
	if err != nil {
		t.Fatalf("Runtime: %v", err)
	}

	if rt.ProductName == "" || rt.Version == "" {
		t.Errorf("runtime identity incomplete: %+v", rt)
	}

	if rt.BuildID != "" {
		t.Errorf("BuildID = %q, want empty (M2 decision: no client version.ini)", rt.BuildID)
	}

	if err := c.RefreshCapabilities(ctx); err != nil {
		t.Errorf("RefreshCapabilities: %v", err)
	}
}

// TestIntegrationBatchWithCorruptItem verifies FR-10 against the live
// runtime: equal length, same order, one corrupt input fails alone.
func TestIntegrationBatchWithCorruptItem(t *testing.T) {
	c := newConverterForTest(t)

	corrupt := filepath.Join(t.TempDir(), "corrupt.docx")

	corruptZipFixture(t, corrupt)

	outdir := t.TempDir()

	requests := []Request{
		{Source: "testdata/sample.docx", Destination: filepath.Join(outdir, "a.pdf"), Format: "pdf", AutoDetectFilter: true, ReadOnly: true},
		{Source: corrupt, Destination: filepath.Join(outdir, "b.pdf"), Format: "pdf", AutoDetectFilter: true, ReadOnly: true},
		{Source: "testdata/sample.xlsx", Destination: filepath.Join(outdir, "c.pdf"), Format: "pdf", AutoDetectFilter: true, ReadOnly: true},
	}

	ctx, cancel := convertCtx()
	defer cancel()

	results, err := c.ConvertBatch(ctx, requests)
	if err != nil {
		t.Fatalf("wholesale error = %v, want nil for a partial failure", err)
	}

	if len(results) != len(requests) {
		t.Fatalf("len = %d, want %d", len(results), len(requests))
	}

	if results[0].Err != nil || results[2].Err != nil {
		t.Fatalf("healthy items failed: %v / %v", results[0].Err, results[2].Err)
	}

	if results[0].Size <= 0 || results[2].Size <= 0 {
		t.Error("healthy items produced empty output")
	}

	if results[1].Err == nil {
		t.Fatal("the corrupt item must fail")
	}

	t.Logf("corrupt item classified as %v", results[1].Err)
}

// TestIntegrationStreamSlowConsumer verifies FR-19 end to end: 100 live
// conversions delivered in input order while the consumer applies
// backpressure.
func TestIntegrationStreamSlowConsumer(t *testing.T) {
	c := newConverterForTest(t)

	outdir := t.TempDir()

	want := make([]string, 0, 100)

	for i := range 100 {
		want = append(want, filepath.Join(outdir, fmt.Sprintf("out-%03d.pdf", i)))
	}

	requests := make(chan Request)
	produced := make(chan struct{})

	go func() {
		defer close(produced)
		defer close(requests)

		for _, dst := range want {
			requests <- Request{Source: "testdata/sample.docx", Destination: dst, Format: "pdf", AutoDetectFilter: true, ReadOnly: true}
		}
	}()

	i := 0

	ctx, cancel := convertCtx()
	defer cancel()

	for res := range streamResults(ctx, c, requests) {
		time.Sleep(25 * time.Millisecond) // slow consumer drives the backpressure

		if res.Err != nil {
			t.Fatalf("item %d: %v", i, res.Err)
		}

		if i >= len(want) {
			t.Fatalf("result %d exceeds the input count", i)
		}

		if res.Destination != want[i] {
			t.Fatalf("out-of-order delivery at %d: got %s want %s", i, res.Destination, want[i])
		}

		i++
	}

	<-produced

	if i != len(want) {
		t.Fatalf("consumed %d results, want %d", i, len(want))
	}

	assertPDF(t, want[0])
}

// TestIntegrationStreamCancelAfterPrefix verifies that canceling after a
// prefix of results stops the input stream and releases the production
// without leaking the runtime.
func TestIntegrationStreamCancelAfterPrefix(t *testing.T) {
	// outdir must be registered before the converter so that the LIFO cleanup
	// order closes the converter (and its LO session) before RemoveAll runs;
	// otherwise LO still holds file handles on the PDFs and RemoveAll fails.
	outdir := t.TempDir()

	c := newConverterForTest(t)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	requests := make(chan Request)
	producerDone := make(chan struct{})

	go func() {
		defer close(producerDone)
		defer close(requests)

		for i := range 10 {
			select {
			case requests <- Request{
				Source:      "testdata/sample.docx",
				Destination: filepath.Join(outdir, fmt.Sprintf("out-%d.pdf", i)),
				Format:      "pdf", AutoDetectFilter: true, ReadOnly: true,
			}:
			case <-ctx.Done():
				return
			}
		}
	}()

	out := streamResults(ctx, c, requests)

	n := 0

	for res := range out {
		if res.Err != nil {
			t.Fatalf("item %d: %v", n, res.Err)
		}

		n++
		if n == 3 {
			cancel()
			break
		}
	}

	// Drain until RunStream closes out so workers exit before cleanup runs.
	for range out {
	}

	<-producerDone

	if n != 3 {
		t.Fatalf("consumed %d, want 3", n)
	}
}

// TestIntegrationReconnectLifecycle verifies FR-09 against a real runtime in
// both directions: a killed scratch runtime is recovered by reconnection,
// and a runtime that never comes back leaves the pool wholesale unavailable.
// It kills the process listening on the endpoint port, so LO_TEST_ENDPOINT
// must point at a disposable instance.
func TestIntegrationReconnectLifecycle(t *testing.T) {
	endpoint := testEndpoint(t)
	lsof := lsofPath(t)

	req := func(dst string) Request {
		return Request{
			Source: "testdata/sample.docx", Destination: dst,
			Format: "pdf", AutoDetectFilter: true, ReadOnly: true,
		}
	}

	// cResurrect retries reconnection long enough to outlive a cold soffice
	// start, so the pool recovers as soon as the respawned runtime listens.
	cResurrect := newConverterForTest(t,
		WithHealthCheck(200*time.Millisecond, 2*time.Second, 3),
		WithReconnectPolicy(worker.ReconnectPolicy{
			MaxAttempts: 240, InitialInterval: 250 * time.Millisecond,
			BackoffFactor: 1, MaxInterval: time.Second, TotalWindow: 120 * time.Second,
		}),
	)

	// cGiveUp removes its worker quickly once the endpoint stays dead.
	cGiveUp := newConverterForTest(t,
		WithHealthCheck(200*time.Millisecond, time.Second, 3),
		WithReconnectPolicy(worker.ReconnectPolicy{
			MaxAttempts: 1, InitialInterval: 200 * time.Millisecond,
			BackoffFactor: 2, MaxInterval: time.Second, TotalWindow: 3 * time.Second,
		}),
	)

	for i, cc := range []*Converter{cResurrect, cGiveUp} {
		ctx, cancel := convertCtx()

		res, err := cc.Convert(ctx, req(filepath.Join(t.TempDir(), fmt.Sprintf("sanity-%d.pdf", i))))

		cancel()

		if err != nil || res.Err != nil {
			t.Fatalf("sanity convert %d: %v / %v", i, err, res.Err)
		}
	}

	killLO(t, endpoint)

	// Phase A: nobody respawns the runtime. The give-up pool exhausts its
	// reconnect attempts, removes the worker and rejects new work wholesale.
	ctxA, cancelA := convertCtx()

	_, _ = cGiveUp.Convert(ctxA, req(filepath.Join(t.TempDir(), "dead.pdf")))

	cancelA()

	waitFor(t, 30*time.Second, "worker removal after reconnect exhaustion", func() bool {
		return cGiveUp.p.Stats().Removed == 1
	})

	ctxA2, cancelA2 := convertCtx()

	resA, errA := cGiveUp.Convert(ctxA2, req(filepath.Join(t.TempDir(), "dead2.pdf")))

	cancelA2()

	if errA == nil || resA.Err == nil {
		t.Fatalf("convert after exhaustion must fail; result %+v, err %v", resA, errA)
	}

	if !errors.Is(resA.Err, ErrWorkerUnavailable) {
		t.Fatalf("err = %v, want the ErrWorkerUnavailable chain", resA.Err)
	}

	// Phase B: respawn a fresh runtime; the resurrect pool recovers.
	spawnLO(t, endpoint)

	waitFor(t, 90*time.Second, "respawned runtime to listen", func() bool {
		return portListens(lsof, endpoint)
	})

	waitFor(t, 120*time.Second, "pool to reconnect and convert", func() bool {
		ctxB, cancelB := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancelB()

		res, err := cResurrect.Convert(ctxB, req(filepath.Join(t.TempDir(), "recovered.pdf")))

		return err == nil && res.Err == nil
	})

	if got := cResurrect.p.Stats().Reconnects; got == 0 {
		t.Errorf("stats.Reconnects = %d, want >= 1", got)
	}
}

// recordingPolicy answers password requests and records the events it saw.
type recordingPolicy struct {
	password string
	events   []interaction.Event
}

func (p *recordingPolicy) Handle(_ context.Context, ev interaction.Event) interaction.Response {
	p.events = append(p.events, ev)
	if interaction.IsPasswordEvent(ev.Type) {
		if ev.Mode == "PASSWORD_REENTER" {
			return interaction.Response{Choice: interaction.ChoiceAbort}
		}
		return interaction.Response{Choice: interaction.ChoicePassword, Password: p.password}
	}
	return interaction.Response{Choice: interaction.ChoiceAbort}
}

// TestIntegrationInteractionPasswordPath loads an encrypted ODT with a
// PasswordAware policy injected on the request. The handler is exported, LO
// calls back, and the policy supplies the password — proving the full reverse
// channel works end to end through the converter (AC-031 / AC-036).
func TestIntegrationInteractionPasswordPath(t *testing.T) {
	endpoint := testEndpoint(t)
	dir := t.TempDir()
	odf := filepath.Join(dir, "interaction.odt")
	newEncryptedFixtureWith(t, endpoint, odf, pwdODF, "writer8")

	policy := &recordingPolicy{password: pwdODF}
	c := newConverterForTestWithPolicy(t, policy)

	ctx, cancel := convertCtx()
	defer cancel()

	out := filepath.Join(dir, "out.pdf")
	req := encryptedRequest(odf, out, "") // no load property password; policy answers
	req.InteractionHandler = policy

	res, err := c.Convert(ctx, req)
	if err != nil || res.Err != nil {
		t.Fatalf("convert via interaction policy: err=%v res.Err=%v", err, res.Err)
	}

	assertPDF(t, out)

	if len(policy.events) == 0 {
		t.Fatal("policy saw no interaction events")
	}

	found := false

	for _, ev := range policy.events {
		if interaction.IsPasswordEvent(ev.Type) {
			found = true
		}
	}

	if !found {
		t.Fatalf("no password request among events: %+v", policy.events)
	}

	t.Logf("interaction events: %+v", policy.events)
}

// TestIntegrationInteractionWrongPassword injects a wrong password via policy
// and asserts the failure classifies as ErrWrongPassword (the new public code,
// AC-038). The handler observes PASSWORD_REENTER / repeated request.
func TestIntegrationInteractionWrongPassword(t *testing.T) {
	endpoint := testEndpoint(t)
	dir := t.TempDir()
	odf := filepath.Join(dir, "interaction-wrong.odt")
	newEncryptedFixtureWith(t, endpoint, odf, pwdODF, "writer8")

	policy := &recordingPolicy{password: "definitely-wrong"}
	c := newConverterForTestWithPolicy(t, policy)

	ctx, cancel := convertCtx()
	defer cancel()

	out := filepath.Join(dir, "out.pdf")
	req := encryptedRequest(odf, out, "")
	req.InteractionHandler = policy

	_, err := c.Convert(ctx, req)
	if err == nil {
		t.Fatal("expected failure with wrong password")
	}

	if !errors.Is(err, ErrWrongPassword) {
		t.Fatalf("err = %v, want ErrWrongPassword", err)
	}

	t.Logf("wrong-password events: %+v", policy.events)
}

const (
	pwdODF   = "alpha-secret"
	pwdOOXML = "beta-secret"
)

// TestIntegrationPasswordConversion proves LO-side decryption for both
// container families and the classified failure modes for missing/wrong
// passwords (AC-009 family).
func TestIntegrationPasswordConversion(t *testing.T) {
	endpoint := testEndpoint(t)

	dir := t.TempDir()
	odf, ooxml, _ := encryptedFixtures(t, endpoint, dir)

	c := newConverterForTest(t)

	ctx, cancel := convertCtx()
	defer cancel()

	cases := []struct {
		name string
		src  string
		pwd  string
		want error
	}{
		{"odf correct", odf, pwdODF, nil},
		{"odf missing", odf, "", ErrEncryptedDocument},
		{"odf wrong", odf, "not-the-password", ErrEncryptedDocument},
		{"ooxml correct", ooxml, pwdOOXML, nil},
		{"ooxml missing", ooxml, "", ErrEncryptedDocument},
		{"ooxml wrong", ooxml, "not-the-password", ErrEncryptedDocument},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out := filepath.Join(dir, tc.name+".pdf")

			res, err := c.Convert(ctx, encryptedRequest(tc.src, out, tc.pwd))
			if tc.want == nil {
				if err != nil || res.Err != nil {
					t.Fatalf("convert with correct password: %v / %v", err, res.Err)
				}

				assertPDF(t, out)
				return
			}

			if err == nil || !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
		})
	}
}

// TestIntegrationDifferentPasswordsBatch verifies the FR-10 batch path keeps
// one password per request: all three succeed, and a single wrong password
// fails only its own item.
func TestIntegrationDifferentPasswordsBatch(t *testing.T) {
	endpoint := testEndpoint(t)

	dir := t.TempDir()
	odf, ooxml, plain := encryptedFixtures(t, endpoint, dir)

	c := newConverterForTest(t)

	ctx, cancel := convertCtx()
	defer cancel()

	requests := []Request{
		encryptedRequest(odf, filepath.Join(dir, "batch-0.pdf"), pwdODF),
		encryptedRequest(ooxml, filepath.Join(dir, "batch-1.pdf"), pwdOOXML),
		encryptedRequest(plain, filepath.Join(dir, "batch-2.pdf"), ""),
	}

	results, err := c.ConvertBatch(ctx, requests)
	if err != nil {
		t.Fatalf("ConvertBatch overall failure: %v", err)
	}

	if len(results) != len(requests) {
		t.Fatalf("got %d results, want %d", len(results), len(requests))
	}

	for i, res := range results {
		if res.Err != nil {
			t.Fatalf("item %d (password %q) failed: %v", i, requests[i].Password, res.Err)
		}
	}

	// One wrong password must not affect the other two. Use fresh destinations
	// for all items: engine.Request.Overwrite defaults to false, so reusing the
	// first batch's paths would be refused as "already exists" and would mask
	// the per-item password isolation this test is checking.
	requests[0].Destination = filepath.Join(dir, "batch-again-0.pdf")
	requests[1].Password = "wrong"
	requests[1].Destination = filepath.Join(dir, "batch-wrong.pdf")
	requests[2].Destination = filepath.Join(dir, "batch-again-2.pdf")

	results, err = c.ConvertBatch(ctx, requests)
	if err != nil {
		t.Fatalf("ConvertBatch with one bad password: %v", err)
	}

	for i, res := range results {
		if i == 1 {
			if !errors.Is(res.Err, ErrEncryptedDocument) {
				t.Fatalf("item 1 err = %v, want ErrEncryptedDocument", res.Err)
			}

			continue
		}

		if res.Err != nil {
			t.Fatalf("item %d must still succeed: %v", i, res.Err)
		}
	}
}

// TestIntegrationDifferentPasswordsStream verifies the FR-19 streaming path
// carries a distinct password on every request and stays in input order.
func TestIntegrationDifferentPasswordsStream(t *testing.T) {
	endpoint := testEndpoint(t)

	dir := t.TempDir()
	odf, ooxml, plain := encryptedFixtures(t, endpoint, dir)

	c := newConverterForTest(t)

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	requests := make(chan Request, 3)
	requests <- encryptedRequest(odf, filepath.Join(dir, "stream-0.pdf"), pwdODF)

	requests <- encryptedRequest(ooxml, filepath.Join(dir, "stream-1.pdf"), pwdOOXML)

	requests <- encryptedRequest(plain, filepath.Join(dir, "stream-2.pdf"), "")

	close(requests)

	seen := 0

	for res := range streamResults(ctx, c, requests) {
		if res.Err != nil {
			t.Fatalf("stream item %d failed: %v", seen, res.Err)
		}

		seen++
	}

	if seen != 3 {
		t.Fatalf("stream produced %d results, want 3", seen)
	}
}

// TestIntegrationProbeRealLOContainers records the W8 measured matrix. The
// important negative case is a plain legacy .doc: it is an OLE2 compound file,
// which the old 8-byte magic sniff misclassified as encrypted. An encrypted
// legacy .doc also has no EncryptionInfo stream (Word uses its own encryption),
// so the probe correctly leaves it to the interaction channel — that is why the
// CFB check is only a degradation path, never the primary evidence (SPEC §6.3).
func TestIntegrationProbeRealLOContainers(t *testing.T) {
	endpoint := testEndpoint(t)
	dir := t.TempDir()

	s, ctx, done := realOfficeSession(t, endpoint)
	defer done()

	cases := []struct {
		name, file, filter, password string
		want                         bool
	}{
		{"plain-legacy-doc", "plain.doc", "MS Word 97", "", false},
		{"encrypted-legacy-doc", "enc.doc", "MS Word 97", "secret", false},
		{"plain-ooxml", "plain.docx", "Office Open XML Text", "", false},
		{"encrypted-ooxml", "enc.docx", "Office Open XML Text", "secret", true},
		{"plain-odf", "plain.odt", "writer8", "", false},
		{"encrypted-odf", "enc.odt", "writer8", "secret", true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := storeRealContainer(ctx, t, s, dir, tc.file, tc.filter, tc.password)

			info, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}

			start := time.Now()
			got := container.ProbeEncrypted(path)
			elapsed := time.Since(start)

			if got != tc.want {
				t.Fatalf("ProbeEncrypted(%s) = %v, want %v", tc.file, got, tc.want)
			}

			t.Logf("W8 probe: file=%s size=%d elapsed=%v encrypted=%v", tc.file, info.Size(), elapsed, got)
		})
	}
}

// TestIntegrationCorruptLegacyDocIsIO is the AC-038 regression: a truncated
// legacy .doc keeps the OLE2 magic but has no directory chain. The old sniff
// reported ENCRYPTED_DOCUMENT; the bounded CFB directory walk finds no
// EncryptionInfo/EncryptedPackage, so the load failure stays IO.
func TestIntegrationCorruptLegacyDocIsIO(t *testing.T) {
	endpoint := testEndpoint(t)
	dir := t.TempDir()

	s, ctx, done := realOfficeSession(t, endpoint)
	defer done()

	path := storeRealContainer(ctx, t, s, dir, "corrupt.doc", "MS Word 97", "")

	done() // close the fixture session before starting the converter pool

	if err := os.Truncate(path, 512); err != nil {
		t.Fatalf("truncate: %v", err)
	}

	if container.ProbeEncrypted(path) {
		t.Fatal("truncated legacy .doc must not be probed as encrypted")
	}

	convCtx, cancel := convertCtx()
	defer cancel()

	res, err := newConverterForTest(t).Convert(convCtx, encryptedRequest(path, filepath.Join(dir, "out.pdf"), ""))
	if err == nil && res.Err == nil {
		t.Fatal("truncated .doc unexpectedly converted")
	}

	// Deterministic request-level failures surface as a call-level error,
	// others through Result.Err; both carry the *Error classification.
	classified := err
	if classified == nil {
		classified = res.Err
	}

	cerr, ok := errors.AsType[*Error](classified)
	if !ok {
		t.Fatalf("err = %v, want *Error", classified)
	}

	if cerr.Code != CodeIO {
		t.Fatalf("code = %s, want IO (not ENCRYPTED_DOCUMENT); err %v", cerr.Code, classified)
	}
}

// TestIntegrationEncryptedLegacyDocViaInteraction covers the CFB probe's blind
// spot: Word-97 encryption is only discoverable through the interaction
// channel. With a policy injected, the password request is observed and the
// conversion succeeds.
func TestIntegrationEncryptedLegacyDocViaInteraction(t *testing.T) {
	endpoint := testEndpoint(t)
	dir := t.TempDir()

	s, ctx, done := realOfficeSession(t, endpoint)
	defer done()

	path := storeRealContainer(ctx, t, s, dir, "enc-legacy.doc", "MS Word 97", "secret")
	if container.ProbeEncrypted(path) {
		t.Fatal("encrypted legacy .doc is not expected to carry EncryptionInfo")
	}

	policy := &recordingPolicy{password: "secret"}
	c := newConverterForTestWithPolicy(t, policy)

	convCtx, cancel := convertCtx()
	defer cancel()

	out := filepath.Join(dir, "out.pdf")
	req := encryptedRequest(path, out, "")
	req.InteractionHandler = policy

	res, err := c.Convert(convCtx, req)
	if err != nil || res.Err != nil {
		t.Fatalf("convert encrypted .doc via interaction: err=%v res.Err=%v", err, res.Err)
	}

	assertPDF(t, out)

	found := false

	for _, ev := range policy.events {
		if interaction.IsPasswordEvent(ev.Type) {
			found = true
		}
	}

	if !found {
		t.Fatalf("no password request observed: %+v", policy.events)
	}
}

// encryptedFixtures creates one ODF and one OOXML encrypted document with
// different passwords, plus the path of the plain DOCX fixture.
func encryptedFixtures(t *testing.T, endpoint, dir string) (string, string, string) {
	t.Helper()

	odf := filepath.Join(dir, "encrypted-alpha.odt")
	ooxml := filepath.Join(dir, "encrypted-beta.docx")
	plain := "testdata/sample.docx"

	newEncryptedFixtureWith(t, endpoint, odf, pwdODF, "writer8")
	newEncryptedFixtureWith(t, endpoint, ooxml, pwdOOXML, "MS Word 2007 XML")
	return odf, ooxml, plain
}

func encryptedRequest(src, dst, password string) Request {
	return Request{
		Source: src, Destination: dst, Format: "pdf",
		AutoDetectFilter: true, ReadOnly: true, Password: password,
	}
}

// newConverterForTestWithPolicy builds a converter with a config-level policy;
// the per-request field overrides it in the tests above.
func newConverterForTestWithPolicy(t *testing.T, p interaction.Policy) *Converter {
	t.Helper()
	endpoint := testEndpoint(t)

	c, err := New(
		WithEndpoint(endpoint),
		WithLogger(testLogger()),
		WithInteractionHandler(p),
	)
	if err != nil {
		t.Fatalf("New converter with policy: %v", err)
	}

	t.Cleanup(func() { _ = c.Close() })
	return c
}

// newConverterForTest builds a Converter bound to the test endpoint and
// closes it when the test ends.
func newConverterForTest(t *testing.T, opts ...Option) *Converter {
	t.Helper()

	all := append([]Option{
		WithEndpoint(testEndpoint(t)),
		WithLogger(testLogger()),
	}, opts...)

	c, err := New(all...)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	t.Cleanup(func() { _ = c.Close() })

	return c
}

func convertCtx() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), 2*time.Minute)
}

// waitFor polls cond until it holds or the budget is spent.
func waitFor(t *testing.T, d time.Duration, what string, cond func() bool) {
	t.Helper()

	deadline := time.Now().Add(d)

	for time.Now().Before(deadline) {
		if cond() {
			return
		}

		time.Sleep(100 * time.Millisecond)
	}

	t.Fatalf("%s did not happen within %s", what, d)
}

func portOf(endpoint string) string {
	_, port, err := net.SplitHostPort(endpoint)
	if err != nil {
		if i := strings.LastIndex(endpoint, ":"); i >= 0 {
			return endpoint[i+1:]
		}

		return endpoint
	}

	return port
}

// lsofPath resolves the lsof executable used to find the process listening on
// a scratch endpoint. A missing lsof fails the test instead of skipping it:
// silently skipping would turn a blocking gate into a no-op (Q-06 / AC-132).
func lsofPath(t *testing.T) string {
	t.Helper()

	path, err := exec.LookPath("lsof")
	if err != nil {
		t.Fatalf("lsof is required to locate the process listening on a scratch endpoint: %v", err)
	}

	return path
}

// portListens reports whether a process listens on the endpoint port.
func portListens(lsof, endpoint string) bool {
	out, err := exec.Command(lsof, "-t", "-iTCP:"+portOf(endpoint), "-sTCP:LISTEN").Output() //nolint:gosec // lsof and endpoint come from the test-controlled environment.
	return err == nil && len(bytes.TrimSpace(out)) > 0
}

// listenerPIDs returns the PIDs listening on endpoint. An empty result is not
// an error: callers decide whether a missing listener is fatal.
func listenerPIDs(t *testing.T, endpoint string) []int {
	t.Helper()

	lsof := lsofPath(t)

	out, err := exec.Command(lsof, "-t", "-iTCP:"+portOf(endpoint), "-sTCP:LISTEN").Output() //nolint:gosec // lsof and endpoint come from the test-controlled environment.
	if err != nil || len(bytes.TrimSpace(out)) == 0 {
		return nil
	}

	var pids []int

	for field := range strings.FieldsSeq(string(out)) {
		pid, perr := strconv.Atoi(field)
		if perr != nil {
			t.Fatalf("lsof printed %q: %v", field, perr)
		}

		pids = append(pids, pid)
	}

	return pids
}

// killPIDs terminates scratch runtime processes by PID.
func killPIDs(t *testing.T, pids []int) {
	t.Helper()

	for _, pid := range pids {
		proc, perr := os.FindProcess(pid)
		if perr != nil {
			t.Fatalf("find pid %d: %v", pid, perr)
		}

		if perr := proc.Signal(os.Kill); perr != nil {
			t.Fatalf("kill pid %d: %v", pid, perr)
		}

		t.Logf("killed scratch runtime pid %d", pid)
	}
}

// killLO terminates the process listening on the endpoint port. Only a
// scratch instance pointed at by LO_TEST_ENDPOINT may be killed.
func killLO(t *testing.T, endpoint string) {
	t.Helper()

	pids := listenerPIDs(t, endpoint)
	if len(pids) == 0 {
		t.Fatalf("no process listens on %s", endpoint)
	}

	killPIDs(t, pids)

	waitFor(t, 10*time.Second, "endpoint port to close", func() bool {
		return !portListens(lsofPath(t), endpoint)
	})
}

// spawnLO starts a fresh headless LibreOffice scratch runtime with a new
// profile on the test endpoint. The process is killed when the test ends.
func spawnLO(t *testing.T, endpoint string) {
	t.Helper()

	bin := os.Getenv(sofficeBinEnv)
	if bin == "" {
		bin = "/Applications/LibreOffice.app/Contents/MacOS/soffice"
	}

	if _, err := os.Stat(bin); err != nil { //nolint:gosec // bin comes from the test-controlled LO_TEST_SOFFICE.
		t.Skipf("LibreOffice binary %q unavailable (%v); set %s", bin, err, sofficeBinEnv)
	}

	host, port, _ := net.SplitHostPort(endpoint)
	if host == "" {
		host = "127.0.0.1"
	}

	cmd := exec.Command(bin, //nolint:gosec // bin comes from the test-controlled LO_TEST_SOFFICE.
		"--headless", "--norestore", "--nodefault", "--nofirststartwizard",
		"-env:UserInstallation=file://"+filepath.Join(t.TempDir(), "profile"),
		"--accept=socket,host="+host+",port="+port+";urp;StarOffice.ComponentContext")

	cmd.Stdout = io.Discard
	cmd.Stderr = io.Discard

	if err := cmd.Start(); err != nil {
		t.Fatalf("spawn soffice: %v", err)
	}

	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_, _ = cmd.Process.Wait()

		// On Linux the soffice launcher forks soffice.bin, which is the
		// process that actually holds the URP listener. Killing only the
		// launcher leaves the endpoint occupied and breaks the next
		// destructive case, so release the listener as well.
		killPIDs(t, listenerPIDs(t, endpoint))
		waitFor(t, 10*time.Second, "spawned runtime endpoint to close", func() bool {
			return !portListens(lsofPath(t), endpoint)
		})
	})

	t.Logf("spawned scratch runtime pid %d", cmd.Process.Pid)
}

func assertPDF(t *testing.T, path string) {
	t.Helper()

	magic, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read output: %v", err)
	}

	if !bytes.HasPrefix(magic, []byte("%PDF-")) {
		t.Fatalf("output %s does not start with the PDF signature", path)
	}
}

// newEncryptedFixture creates a password-protected ODF text document with a
// private UNO session and closes everything before the converter's health
// probes run (the pool requires a runtime without resident components).
func newEncryptedFixture(t *testing.T, endpoint, path string) {
	t.Helper()
	newEncryptedFixtureWith(t, endpoint, path, "geheim", "writer8")
}

// newEncryptedFixtureWith stores a password-protected document using the
// given password and internal Filter name. Verified against 26.8.3.1: ODF
// ("writer8") produces a zip with manifest encryption-data, OOXML
// ("MS Word 2007 XML") produces an OLE2 encrypted package.
func newEncryptedFixtureWith(t *testing.T, endpoint, path, password, filter string) {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	url := fmt.Sprintf("uno:socket,host=%s,port=%s;urp;StarOffice.ComponentContext", "127.0.0.1", portOf(endpoint))

	// LO's protocol-property handshake can transiently fail when a previous
	// connection was just torn down and LO's acceptor is still settling.
	// Retry with brief back-off before surfacing the error (not a fixture bug).
	const maxDialAttempts = 3

	var s *uno.Session

	for attempt := range maxDialAttempts {
		var dialErr error

		s, dialErr = uno.Dial(ctx, url, testLogger())
		if dialErr == nil {
			break
		}

		if attempt < maxDialAttempts-1 {
			time.Sleep(time.Duration(attempt+1) * 100 * time.Millisecond)
		} else {
			t.Fatalf("uno.Dial for fixture generation: %v", dialErr)
		}
	}

	defer func() {
		if s != nil {
			_ = s.Close()
		}
	}()

	doc, err := s.LoadComponent(ctx, "private:factory/swriter", []any{
		uno.PropertyValueOf("Hidden", unoBool(true)),
	})
	if err != nil {
		t.Fatalf("create writer document: %v", err)
	}

	fileURL, ferr := uno.FileURL(path)
	if ferr != nil {
		t.Fatalf("file url: %v", ferr)
	}

	props := []any{
		uno.PropertyValueOf("FilterName", unoString(filter)),
		uno.PropertyValueOf("Overwrite", unoBool(true)),
		uno.PropertyValueOf("Password", unoString(password)),
	}

	if err := storeToURL(ctx, doc, fileURL, props); err != nil {
		t.Fatalf("store encrypted fixture: %v", err)
	}

	if err := closeDocument(doc, testLogger()); err != nil {
		t.Fatalf("close fixture document: %v", err)
	}

	if _, err := os.Stat(path); err != nil {
		t.Fatalf("fixture missing after store: %v", err)
	}
}

// corruptZipFixture writes a structurally valid zip archive holding a single
// non-document entry under a .docx name. LibreOffice refuses this load with a
// null component reference, which makes the batch item fail deterministically
// (diagnostic matrix, docs/decisions-and-open-questions.md §6.5; garbage
// bytes and empty files are NOT rejected — the text fallback imports them).
func corruptZipFixture(t *testing.T, path string) {
	t.Helper()

	var buf bytes.Buffer

	zw := zip.NewWriter(&buf)

	w, err := zw.Create("readme.txt")
	if err != nil {
		t.Fatalf("zip entry: %v", err)
	}

	if _, err := w.Write([]byte("hello")); err != nil {
		t.Fatalf("zip write: %v", err)
	}

	if err := zw.Close(); err != nil {
		t.Fatalf("zip close: %v", err)
	}

	if err := os.WriteFile(path, buf.Bytes(), 0o600); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
}

// testEndpoint resolves the integration endpoint from LO_TEST_ENDPOINT. It
// accepts both host:port and the full UNO URL shape (extracting port=NNN).
func testEndpoint(t *testing.T) string {
	t.Helper()

	raw := os.Getenv(testEndpointEnv)
	if raw == "" {
		t.Skipf("%s not set; integration tests need a real LibreOffice runtime", testEndpointEnv)
	}

	if _, _, err := net.SplitHostPort(raw); err == nil {
		return raw
	}

	if _, rest, found := strings.Cut(raw, "port="); found {
		port, _, _ := strings.Cut(rest, ",")

		if end := strings.IndexAny(port, ";"); end >= 0 {
			port = port[:end]
		}

		if _, err := strconv.Atoi(port); err == nil {
			return "127.0.0.1:" + port
		}
	}

	t.Skipf("%s=%q is not a host:port or a UNO URL", testEndpointEnv, raw)

	return ""
}

// storeRealContainer asks a live office to write one document so the probe is
// exercised against genuine containers rather than hand-crafted byte layouts.
func storeRealContainer(ctx context.Context, t *testing.T, s *uno.Session, dir, name, filter, password string) string {
	t.Helper()

	doc, err := s.LoadComponent(ctx, "private:factory/swriter", []any{
		uno.PropertyValueOf("Hidden", unoBool(true)),
	})
	if err != nil {
		t.Fatalf("%s: create writer document: %v", name, err)
	}

	path := filepath.Join(dir, name)

	fileURL, err := uno.FileURL(path)
	if err != nil {
		t.Fatalf("%s: file url: %v", name, err)
	}

	props := []any{
		uno.PropertyValueOf("FilterName", unoString(filter)),
		uno.PropertyValueOf("Overwrite", unoBool(true)),
	}
	if password != "" {
		props = append(props, uno.PropertyValueOf("Password", unoString(password)))
	}

	if err := storeToURL(ctx, doc, fileURL, props); err != nil {
		_ = closeDocument(doc, testLogger())

		t.Fatalf("%s: store: %v", name, err)
	}

	if err := closeDocument(doc, testLogger()); err != nil {
		t.Fatalf("%s: close: %v", name, err)
	}
	return path
}

func realOfficeSession(t *testing.T, endpoint string) (*uno.Session, context.Context, context.CancelFunc) {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	url := fmt.Sprintf("uno:socket,host=127.0.0.1,port=%s;urp;StarOffice.ComponentContext", portOf(endpoint))

	s, err := uno.Dial(ctx, url, testLogger())
	if err != nil {
		cancel()
		t.Fatalf("uno.Dial: %v", err)
	}
	return s, ctx, func() { _ = s.Close(); cancel() }
}
