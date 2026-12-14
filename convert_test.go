// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package loconvert

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/chaunsin/go-libreoffice-convert/internal/engine"
	"github.com/chaunsin/go-libreoffice-convert/internal/uno"
	"github.com/chaunsin/go-libreoffice-convert/internal/worker"
	"github.com/chaunsin/go-libreoffice-convert/transport"
)

func TestNewRemoteDialFailure(t *testing.T) {
	cfg := Config{
		Mode: ModeRemote,
		Remote: RemoteConfig{
			Endpoints: []Endpoint{{ID: "w1", Address: "127.0.0.1:1"}},
			Transport: failingTransport{err: errors.New("tunnel down")},
		},
	}

	_, err := New(WithConfig(cfg))

	e, ok := errors.AsType[*Error](err)
	if !ok {
		t.Fatalf("New err = %v, want *Error", err)
	}

	if e.Code != ErrUNOConnect {
		t.Fatalf("New code = %s, want %s", e.Code, ErrUNOConnect)
	}
}

func TestIntegrationTextContent(t *testing.T) {
	endpoint := os.Getenv("LO_TEST_ENDPOINT")
	if endpoint == "" {
		t.Skip("set LO_TEST_ENDPOINT to a disposable LibreOffice instance")
	}

	cfg := Config{Mode: ModeRemote, Remote: RemoteConfig{
		Endpoints: []Endpoint{{Address: endpoint, Metadata: RuntimeMetadata{BuildID: "tested-build", Platform: "tested-platform"}}},
		Transport: transport.NewTCP(),
	}}

	client, err := NewWithContext(t.Context(), WithConfig(cfg))
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = client.Close() })

	info, err := client.Runtime(t.Context())
	if err != nil || info.BuildID != "tested-build" || info.Platform != "tested-platform" {
		t.Fatalf("runtime metadata: %+v, %v", info, err)
	}

	for _, ext := range []string{"docx", "xlsx", "pptx"} {
		t.Run(ext, func(t *testing.T) {
			req := &Request{InputPath: filepath.Join("testdata", "sample."+ext)}

			sections, extractErr := client.ExtractText(t.Context(), req)
			if extractErr != nil || len(sections) == 0 || strings.TrimSpace(sections[0].Text) == "" {
				t.Fatalf("text extraction result: %+v, %v", sections, extractErr)
			}

			req.OutputPath = filepath.Join(t.TempDir(), "preview.pdf")

			res, previewErr := client.Preview(t.Context(), req)
			if previewErr != nil || !res.OutputValidated {
				t.Fatalf("preview result: %+v, %v", res, previewErr)
			}
		})
	}
}

func TestIntegrationPreviewOnePage(t *testing.T) {
	endpoint := os.Getenv("LO_TEST_ENDPOINT")
	if endpoint == "" {
		t.Skip("set LO_TEST_ENDPOINT to a disposable LibreOffice instance")
	}

	client, err := NewWithContext(t.Context(), WithConfig(Config{Mode: ModeRemote, Remote: RemoteConfig{
		Endpoints: []Endpoint{{Address: endpoint}}, Transport: transport.NewTCP(),
	}}))
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = client.Close() })

	page := regexp.MustCompile(`/Type\s*/Page\b`)

	for file, property := range map[string]string{
		"preview.fods": "SinglePageSheets",
		"sample.pptx":  "ExportNotesPages",
	} {
		t.Run(file, func(t *testing.T) {
			var pdf bytes.Buffer

			opts := map[string]any{property: true, "PageRange": "1"}

			req := &Request{
				InputPath: filepath.Join("testdata", file), DestinationWriter: &pdf, OutputFormat: "pdf", FilterData: opts,
			}
			if _, err := client.Convert(t.Context(), req); err != nil {
				t.Fatal(err)
			}

			if pages := len(page.FindAll(pdf.Bytes(), -1)); pages != 2 {
				t.Fatalf("ordinary PDF export has %d pages, want 2", pages)
			}

			pdf.Reset()

			if _, err := client.Preview(t.Context(), req); err != nil {
				t.Fatal(err)
			}

			if pages := len(page.FindAll(pdf.Bytes(), -1)); pages != 1 {
				t.Fatalf("preview PDF has %d pages, want 1", pages)
			}

			if opts[property] != true {
				t.Fatalf("preview mutated %s in the original request", property)
			}
		})
	}
}

func TestIntegrationPipe(t *testing.T) {
	address := os.Getenv("LO_TEST_ENDPOINT")
	if !strings.HasPrefix(address, "pipe://") {
		t.Skip("set LO_TEST_ENDPOINT to pipe://NAME for a disposable LibreOffice acceptor")
	}

	c, err := NewWithContext(t.Context(), WithConfig(Config{Mode: ModeRemote, Remote: RemoteConfig{
		Endpoints: []Endpoint{{Address: address}},
	}}))
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = c.Close() })

	res, err := c.Convert(t.Context(), &Request{
		InputPath: filepath.Join("testdata", "sample.docx"), OutputPath: filepath.Join(t.TempDir(), "pipe.pdf"), OutputFormat: "pdf",
	})
	if err != nil || !res.OutputValidated {
		t.Fatalf("pipe conversion: %+v, %v", res, err)
	}
}

func TestIntegrationStandaloneRSS(t *testing.T) {
	exe := os.Getenv("LO_TEST_SOFFICE")
	if exe == "" {
		t.Skip("set LO_TEST_SOFFICE to a LibreOffice executable for Standalone RSS testing")
	}

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()

	c, err := NewWithContext(ctx, WithConfig(Config{
		Mode:       ModeStandalone,
		Standalone: StandaloneConfig{Executable: exe, RestartBackoff: 2 * time.Second},
		Pool:       PoolConfig{MaxMemoryBytes: 1},
		Health:     HealthConfig{Timeout: 500 * time.Millisecond},
	}))
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = c.Close() })

	dir := t.TempDir()
	for _, name := range []string{"before-recycle.pdf", "after-recycle.pdf"} {
		r, err := c.Convert(ctx, &Request{
			InputPath:  filepath.Join("testdata", "sample.docx"),
			OutputPath: filepath.Join(dir, name), OutputFormat: "pdf",
		})
		if err != nil || !r.OutputValidated {
			t.Fatalf("convert across RSS recycle: %+v, %v", r, err)
		}
	}

	if c.Metrics().Reconnects == 0 {
		t.Fatal("expected an RSS-driven worker restart and reconnect")
	}
}

func TestIntegrationConcurrentStreamConversion(t *testing.T) {
	exe := os.Getenv("LO_TEST_SOFFICE")
	if exe == "" {
		t.Skip("set LO_TEST_SOFFICE to a LibreOffice executable for Standalone stream testing")
	}

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()

	staging := filepath.Join(t.TempDir(), "staging")
	if err := os.Mkdir(staging, 0o700); err != nil {
		t.Fatal(err)
	}

	c, err := NewWithContext(ctx, WithConfig(Config{
		Mode:       ModeStandalone,
		Standalone: StandaloneConfig{Executable: exe, WorkerCount: 2},
		Stream:     StreamConfig{TempDir: staging},
	}))
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = c.Close() })

	input, err := os.ReadFile(filepath.Join("testdata", "sample.docx"))
	if err != nil {
		t.Fatal(err)
	}

	for _, direct := range []bool{false, true} {
		name := "disk"
		if direct {
			name = "direct"
		}

		t.Run(name, func(t *testing.T) {
			release := make(chan struct{})

			unblock := sync.OnceFunc(func() { close(release) })
			defer unblock()

			w := &heldOutputWriter{writing: make(chan struct{}), release: release}
			firstDone := make(chan error, 1)

			go func() {
				_, err := c.Convert(ctx, &Request{
					SourceReader: bytes.NewReader(input), DestinationWriter: w, OutputFormat: "pdf", DirectStream: direct,
				})
				firstDone <- err
			}()

			select {
			case <-w.writing:
			case err := <-firstDone:
				t.Fatalf("first conversion returned before writing: %v", err)
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}

			var pdf bytes.Buffer

			res, err := c.Convert(ctx, &Request{
				SourceReader: bytes.NewReader(input), DestinationWriter: &pdf, OutputFormat: "pdf", DirectStream: direct,
				Timeout: 3 * time.Second,
			})
			if err != nil || !res.OutputValidated {
				t.Fatalf("second conversion while first Writer is blocked: %+v, %v", res, err)
			}

			unblock()

			if err := <-firstDone; err != nil {
				t.Fatal(err)
			}

			if m := c.Metrics(); m.TempFilesLive != 0 || m.TempBytesLive != 0 {
				t.Fatalf("conversion left staging reservations: %+v", m)
			}
		})
	}
}

type heldOutputWriter struct {
	once    sync.Once
	writing chan struct{}
	release <-chan struct{}
}

func (w *heldOutputWriter) Write(p []byte) (int, error) {
	w.once.Do(func() { close(w.writing) })
	<-w.release
	return len(p), nil
}

func TestNewInvalidMode(t *testing.T) {
	_, err := New(WithConfig(Config{Mode: Mode(99)}))

	if e, ok := errors.AsType[*Error](err); !ok || e.Code != ErrInvalidConfig {
		t.Fatalf("New err = %v, want INVALID_CONFIG", err)
	}
}

func TestNewWithContextCanceled(t *testing.T) {
	cfg := Config{
		Mode: ModeRemote,
		Remote: RemoteConfig{
			Endpoints: []Endpoint{{ID: "w1", Address: "127.0.0.1:1"}},
			Transport: contextTransport{},
		},
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := NewWithContext(ctx, WithConfig(cfg))
	if !errors.Is(err, &Error{Code: ErrCanceled}) {
		t.Fatalf("NewWithContext error = %v, want CONVERSION_CANCELED", err)
	}
}

func TestNewStartupTransportErrorKeepsCode(t *testing.T) {
	cfg := Config{
		Mode: ModeRemote,
		Remote: RemoteConfig{
			Endpoints: []Endpoint{{ID: "w1", Address: "127.0.0.1:1"}},
			Transport: failingTransport{err: transport.ErrSSHHostKey},
		},
	}

	_, err := NewWithContext(context.Background(), WithConfig(cfg))
	if !errors.Is(err, &Error{Code: ErrSSHHostKey}) {
		t.Fatalf("NewWithContext error = %v, want SSH_HOST_KEY_INVALID", err)
	}
}

func TestConverterAccessorsAndClose(t *testing.T) {
	c, rt := newAccessorConverter(t)
	ctx := context.Background()

	if got := c.Version(); got.Major != 26 || got.Minor != 8 || got.BuildID != "build-1" {
		t.Fatalf("Version = %+v", got)
	}

	if err := c.HealthCheck(ctx); err != nil {
		t.Fatalf("HealthCheck: %v", err)
	}

	caps, err := c.Capabilities(ctx)
	if err != nil || caps == nil || caps.ProductName != "LibreOffice" {
		t.Fatalf("Capabilities = %+v, %v", caps, err)
	}

	info, err := c.Runtime(ctx)
	if err != nil || info == nil || info.Platform != "test" {
		t.Fatalf("Runtime = %+v, %v", info, err)
	}

	if err := c.RefreshCapabilities(ctx); err != nil {
		t.Fatalf("RefreshCapabilities: %v", err)
	}

	// Metrics is a zero-valued snapshot before any task; it remains readable
	// here and after Close.
	if got := c.Metrics(); got.TasksStarted != 0 {
		t.Fatalf("Metrics.TasksStarted = %d, want 0", got.TasksStarted)
	}

	if err := c.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	if err := c.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}

	if !rt.closed {
		t.Fatal("runtime was not closed")
	}

	if _, err := c.Capabilities(ctx); !errors.Is(err, &Error{Code: ErrClosed}) {
		t.Fatalf("Capabilities after Close = %v", err)
	}

	if _, err := c.Runtime(ctx); !errors.Is(err, &Error{Code: ErrClosed}) {
		t.Fatalf("Runtime after Close = %v", err)
	}

	if err := c.RefreshCapabilities(ctx); !errors.Is(err, &Error{Code: ErrClosed}) {
		t.Fatalf("RefreshCapabilities after Close = %v", err)
	}
}

// TestRefreshCapabilitiesUpdatesVersion checks that an explicit refresh swaps
// both Version() and Result.LibreOfficeVersion to the newly connected runtime
// instead of leaving a stale snapshot behind (A7).
func TestRefreshCapabilitiesUpdatesVersion(t *testing.T) {
	ctx := context.Background()

	initial := uno.NewCapabilities(
		uno.RuntimeInfo{ProductName: "LibreOffice", Version: "26.8.3.1", BuildID: "build-1", Platform: "test"},
		nil,
	)
	refreshed := uno.NewCapabilities(
		uno.RuntimeInfo{ProductName: "LibreOffice", Version: "27.2.1.1", BuildID: "build-2", Platform: "test"},
		nil,
	)
	session := &stubSession{caps: initial, refreshCaps: refreshed}

	eng, err := engine.NewWithContext(ctx,
		engine.WithEndpoint("127.0.0.1:2002"),
		engine.WithPoolDial(func(context.Context, string, *slog.Logger) (worker.Session, error) {
			return session, nil
		}),
		engine.WithLogger(slog.New(slog.DiscardHandler)),
	)
	if err != nil {
		t.Fatalf("engine.NewWithContext: %v", err)
	}

	c := &Converter{engine: eng, rt: &stubRuntime{}, version: parseVersion("26.8.3.1", "build-1")}
	defer func() { _ = c.Close() }()

	if got := c.Version(); got.Major != 26 || got.BuildID != "build-1" {
		t.Fatalf("initial Version = %+v", got)
	}
	// The stale snapshot must also reach results before the refresh.
	if got := c.mapResult(nil, &engine.Result{}).LibreOfficeVersion.Major; got != 26 {
		t.Fatalf("initial result version major = %d, want 26", got)
	}

	if err := c.RefreshCapabilities(ctx); err != nil {
		t.Fatalf("RefreshCapabilities: %v", err)
	}

	want := parseVersion("27.2.1.1", "build-2")
	if got := c.Version(); got != want {
		t.Errorf("Version after refresh = %+v, want %+v", got, want)
	}

	if got := c.mapResult(nil, &engine.Result{}).LibreOfficeVersion; got != want {
		t.Errorf("result version after refresh = %+v, want %+v", got, want)
	}
}

func TestResultReportsLeasedWorkerVersion(t *testing.T) {
	const (
		first  = "127.0.0.1:2002"
		second = "127.0.0.1:2003"
	)

	caps := map[string]*uno.Capabilities{
		first:  uno.NewCapabilities(uno.RuntimeInfo{Version: "26.8.3.1"}, nil),
		second: uno.NewCapabilities(uno.RuntimeInfo{Version: "26.8.3.1", BuildID: "runtime-b"}, nil),
	}

	eng, err := engine.NewWithContext(t.Context(), engine.WithEndpoints([]string{first, second}),
		engine.WithPoolDial(func(_ context.Context, endpoint string, _ *slog.Logger) (worker.Session, error) {
			return &stubSession{caps: caps[endpoint]}, nil
		}),
	)
	if err != nil {
		t.Fatal(err)
	}

	c := &Converter{
		engine: eng, version: parseVersion("26.8.3.1", "deployment-a"),
		cfg: Config{Mode: ModeRemote, Remote: RemoteConfig{Endpoints: []Endpoint{
			{Address: first, Metadata: RuntimeMetadata{BuildID: "deployment-a"}},
			{Address: second, Metadata: RuntimeMetadata{BuildID: "deployment-b"}},
		}}},
	}

	t.Cleanup(func() { _ = c.Close() })

	src := filepath.Join(t.TempDir(), "source.docx")
	if err := os.WriteFile(src, []byte("mock input"), 0o600); err != nil {
		t.Fatal(err)
	}

	want := map[string]VersionInfo{
		first:  parseVersion("26.8.3.1", "deployment-a"),
		second: parseVersion("26.8.3.1", "runtime-b"),
	}
	for range len(want) {
		// The stubs stop short of UNO dispatch. A partial result still carries
		// the identity of the worker the engine leased for the attempt.
		res, err := c.Convert(t.Context(), &Request{
			InputPath: src, DestinationWriter: &bytes.Buffer{}, OutputFormat: "pdf",
		})
		if err == nil || res == nil {
			t.Fatalf("expected a partial result from the stub session, got %+v, %v", res, err)
		}

		v, ok := want[res.WorkerID]
		if !ok || res.LibreOfficeVersion != v {
			t.Fatalf("worker %q reported %+v; remaining expected versions: %+v", res.WorkerID, res.LibreOfficeVersion, want)
		}

		delete(want, res.WorkerID)
	}
}

func TestPeriodicCapabilityRefresh(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		initial := uno.NewCapabilities(uno.RuntimeInfo{Version: "26.8.3.1"}, nil)
		next := uno.NewCapabilities(uno.RuntimeInfo{Version: "26.8.4.1"}, nil)
		session := &stubSession{caps: initial, refreshCaps: next, refreshErr: errors.New("probe unavailable")}
		logger := slog.New(slog.DiscardHandler)
		address := "127.0.0.1:2002"

		eng, err := engine.NewWithContext(t.Context(), engine.WithEndpoint(address), engine.WithLogger(logger),
			engine.WithPoolDial(func(context.Context, string, *slog.Logger) (worker.Session, error) { return session, nil }),
		)
		if err != nil {
			t.Fatal(err)
		}

		refreshCtx, cancel := context.WithCancel(t.Context())

		c := &Converter{
			engine: eng, version: parseVersion("26.8.3.1", ""),
			cfg: Config{
				Mode: ModeRemote, logger: logger, CapabilityRefreshInterval: 10 * time.Millisecond,
				Remote: RemoteConfig{Endpoints: []Endpoint{{Address: address, Metadata: RuntimeMetadata{BuildID: "verified"}}}},
			},
			refreshDone: make(chan struct{}), stopRefresh: cancel,
		}
		defer func() { _ = c.Close() }()

		go c.refreshCapabilitiesPeriodically(refreshCtx)

		time.Sleep(11 * time.Millisecond)
		synctest.Wait()

		if c.Version() != parseVersion("26.8.3.1", "") {
			t.Fatal("failed refresh discarded the known runtime version")
		}

		session.mu.Lock()
		session.refreshErr = nil
		session.mu.Unlock()

		time.Sleep(10 * time.Millisecond)
		synctest.Wait()

		if c.Version() != parseVersion("26.8.4.1", "verified") {
			t.Fatalf("periodic refresh and endpoint metadata: %+v", c.Version())
		}

		if err := c.Close(); err != nil {
			t.Fatal(err)
		}

		select {
		case <-c.refreshDone:
		default:
			t.Fatal("periodic refresh still active after Close")
		}
	})
}

// TestRuntimeMetricsRefresh exercises the FR-14 / AC-030 delegations against
// the fake engine and the SDK_CLOSED contract after Close.
func TestRuntimeMetricsRefresh(t *testing.T) {
	c := newFakeEngineConverter(t)
	ctx := context.Background()

	info, err := c.Runtime(ctx)
	if err != nil {
		t.Fatalf("Runtime: %v", err)
	}

	// M2: no stable remote source, so Platform (like BuildID) stays empty.
	if info.Platform != "" || info.BuildID != "" {
		t.Fatalf("RuntimeInfo = %+v, want empty Platform/BuildID", info)
	}

	if m := c.Metrics(); m.TasksStarted != 0 || m.TempFilesLive != 0 {
		t.Fatalf("Metrics = %+v, want zero counters", m)
	}

	if err := c.RefreshCapabilities(ctx); err != nil {
		t.Fatalf("RefreshCapabilities: %v", err)
	}

	c.closed.Store(true)

	if _, err := c.Runtime(ctx); !errors.Is(err, &Error{Code: ErrClosed}) {
		t.Fatalf("Runtime after Close = %v, want SDK_CLOSED", err)
	}

	if err := c.RefreshCapabilities(ctx); !errors.Is(err, &Error{Code: ErrClosed}) {
		t.Fatalf("RefreshCapabilities after Close = %v, want SDK_CLOSED", err)
	}
}

func TestClosedConverter(t *testing.T) {
	c := &Converter{}
	c.closed.Store(true)

	ctx := context.Background()

	if _, err := c.Convert(ctx, &Request{InputPath: "in", OutputPath: "out", OutputFormat: "pdf"}); !errors.Is(err, &Error{Code: ErrClosed}) {
		t.Fatalf("Convert after Close = %v, want SDK_CLOSED", err)
	}

	if err := c.HealthCheck(ctx); !errors.Is(err, &Error{Code: ErrClosed}) {
		t.Fatalf("HealthCheck after Close = %v, want SDK_CLOSED", err)
	}

	if _, err := c.Capabilities(ctx); !errors.Is(err, &Error{Code: ErrClosed}) {
		t.Fatalf("Capabilities after Close = %v, want SDK_CLOSED", err)
	}
}

// TestConverterCloseErrors checks that Close joins the engine and runtime
// errors, returns the first error to every subsequent caller, and shares that
// first error across concurrent callers (the close is idempotent).
func TestConverterCloseErrors(t *testing.T) {
	want := errors.New("runtime close failed")

	newConverter := func(t *testing.T) *Converter {
		t.Helper()

		eng, err := engine.NewWithContext(context.Background(),
			engine.WithEndpoint("127.0.0.1:2002"),
			engine.WithPoolDial(func(context.Context, string, *slog.Logger) (worker.Session, error) {
				return &stubSession{}, nil
			}),
		)
		if err != nil {
			t.Fatalf("engine.NewWithContext: %v", err)
		}
		return &Converter{engine: eng, rt: &closeErrorRuntime{err: want}}
	}

	t.Run("joins engine and runtime errors", func(t *testing.T) {
		c := newConverter(t)
		if got := c.Close(); !errors.Is(got, want) {
			t.Fatalf("Close = %v, want %v", got, want)
		}
	})

	t.Run("repeats first error", func(t *testing.T) {
		c := newConverter(t)

		first := c.Close()
		second := c.Close()

		if !errors.Is(first, want) {
			t.Errorf("first Close = %v, want wrapped %v", first, want)
		}

		if !errors.Is(second, want) {
			t.Errorf("second Close = %v, want wrapped %v", second, want)
		}
	})

	t.Run("concurrent callers share first error", func(t *testing.T) {
		c := newConverter(t)

		const n = 8

		errs := make([]error, n)

		var wg sync.WaitGroup
		for i := range errs {
			wg.Go(func() {
				errs[i] = c.Close()
			})
		}

		wg.Wait()

		for i, got := range errs {
			if !errors.Is(got, want) {
				t.Errorf("Close call %d = %v, want wrapped %v", i, got, want)
			}
		}
	})
}

func TestConvertRejectsInvalidRequest(t *testing.T) {
	c, _ := newAccessorConverter(t)
	defer func() { _ = c.Close() }()

	if _, err := c.Convert(context.Background(), nil); err == nil {
		t.Fatal("Convert accepted a nil request")
	}

	res, err := c.Convert(context.Background(), &Request{
		InputPath:    "input.docx",
		OutputFormat: "pdf",
	})
	if err == nil {
		t.Fatal("Convert accepted a request without an output path")
	}

	if res != nil && res.Status != TaskFailed {
		t.Fatalf("Convert = %+v, %v", res, err)
	}
}

func TestConvertBatchClosed(t *testing.T) {
	c := &Converter{}
	c.closed.Store(true)

	if _, err := c.ConvertBatch(context.Background(), nil); !errors.Is(err, &Error{Code: ErrClosed}) {
		t.Fatalf("ConvertBatch after Close = %v, want SDK_CLOSED", err)
	}
}

func TestConvertBatchAllInvalid(t *testing.T) {
	c, _ := newAccessorConverter(t)
	defer func() { _ = c.Close() }()

	results, err := c.ConvertBatch(context.Background(), []*Request{
		nil,
		{InputPath: "in.docx"},
	})
	if err != nil {
		t.Fatalf("ConvertBatch: %v", err)
	}

	if len(results) != 2 || results[0].Err == nil || results[1].Err == nil {
		t.Fatalf("results = %+v", results)
	}
}

// TestConvertBatchInvalidItems exercises the per-item error path without
// LibreOffice: every request fails root validation, so the batch short-circuits
// before touching the engine and each Result carries INVALID_CONFIG in order.
func TestConvertBatchInvalidItems(t *testing.T) {
	c := &Converter{}

	results, err := c.ConvertBatch(context.Background(), []*Request{
		{InputPath: "", OutputPath: "x.pdf", OutputFormat: "pdf"},
		nil,
	})
	if err != nil {
		t.Fatalf("ConvertBatch aggregate err = %v, want nil", err)
	}

	if len(results) != 2 {
		t.Fatalf("got %d results, want 2", len(results))
	}

	for i, res := range results {
		if !errors.Is(res.Err, &Error{Code: ErrInvalidConfig}) {
			t.Errorf("result %d Err = %v, want INVALID_CONFIG", i, res.Err)
		}

		if res.Status != TaskFailed {
			t.Errorf("result %d Status = %s, want failed (never dispatched)", i, res.Status)
		}
	}
}

func TestConvertStreamClosed(t *testing.T) {
	c := &Converter{}
	c.closed.Store(true)

	out := c.ConvertStream(context.Background(), make(chan *Request))

	res, ok := <-out
	if !ok {
		t.Fatal("ConvertStream after Close yielded no result, want one SDK_CLOSED result")
	}

	if !errors.Is(res.Err, &Error{Code: ErrClosed}) {
		t.Fatalf("ConvertStream after Close Err = %v, want SDK_CLOSED", res.Err)
	}

	if res.Status != TaskFailed {
		t.Fatalf("ConvertStream after Close Status = %s, want failed", res.Status)
	}

	if _, ok := <-out; ok {
		t.Fatal("ConvertStream after Close yielded a second result, want a closed channel")
	}
}

func TestConvertStreamOnClosedConverter(t *testing.T) {
	c, _ := newAccessorConverter(t)
	if err := c.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	var count int
	for res := range c.ConvertStream(context.Background(), nil) {
		count++

		if res.Err == nil || res.Status != TaskFailed {
			t.Fatalf("result = %+v", res)
		}
	}

	if count != 1 {
		t.Fatalf("results = %d, want 1", count)
	}
}

// TestConvertStreamValidationErrorsVisible checks that a request rejected by
// root validation keeps its original error (not the engine's substitute) and
// still occupies its input-order slot.
func TestConvertStreamValidationErrorsVisible(t *testing.T) {
	c := newFakeEngineConverter(t)

	dir := t.TempDir()
	src := filepath.Join(dir, "in.docx")

	if err := os.WriteFile(src, []byte("not really a docx"), 0o600); err != nil {
		t.Fatalf("write fixture: %v", err)
	}

	dst := filepath.Join(dir, "out.pdf")
	reqs := []*Request{
		{InputPath: src, OutputPath: dst},                      // no format/filter: root validation
		{InputPath: src, OutputPath: dst, OutputFormat: "pdf"}, // valid root, fails in engine
		{InputPath: src, OutputPath: dst, OutputFormat: "pdf", StoreOptions: map[string]any{"FilterName": "bogus"}},
	}

	in := make(chan *Request)
	out := c.ConvertStream(context.Background(), in)

	go func() {
		defer close(in)

		for _, req := range reqs {
			in <- req
		}
	}()

	var results []*Result
	for res := range out {
		results = append(results, res)
	}

	if len(results) != len(reqs) {
		t.Fatalf("got %d results, want %d", len(results), len(reqs))
	}

	for i, res := range results {
		if res.InputPath != src {
			t.Errorf("result %d InputPath = %q, want %q", i, res.InputPath, src)
		}

		if res.Err == nil {
			t.Errorf("result %d Err = nil, want a failure", i)
		}

		if res.Status != TaskFailed {
			t.Errorf("result %d Status = %s, want failed (pre-dispatch failure)", i, res.Status)
		}
	}

	if !strings.Contains(results[0].Err.Error(), "OutputFormat or FilterName") {
		t.Errorf("result 0 lost the original validation error: %v", results[0].Err)
	}

	if strings.Contains(results[1].Err.Error(), "OutputFormat or FilterName") {
		t.Errorf("result 1 carries a validation error, want the engine failure: %v", results[1].Err)
	}

	if !strings.Contains(results[2].Err.Error(), "StoreOptions") {
		t.Errorf("result 2 lost the original property validation error: %v", results[2].Err)
	}
}

// FR-19 / AC-027: root validation failures must not fill an unbounded
// reorder buffer while a previous request is blocked reading its input.
func TestConvertStreamValidationBackpressure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newFakeEngineConverter(t)

		reader, writer := io.Pipe()
		defer func() { _ = reader.Close() }()

		in := make(chan *Request, 8)
		in <- &Request{SourceReader: reader, DestinationWriter: io.Discard, OutputFormat: "pdf"}

		for range cap(in) - 1 {
			in <- nil
		}

		close(in)

		out := c.ConvertStream(t.Context(), in)

		synctest.Wait()

		if got := cap(in) - len(in); got != 3 {
			t.Errorf("read %d inputs while first task blocked, want 1 worker + 2 prefetched", got)
		}

		if err := writer.Close(); err != nil {
			t.Fatal(err)
		}

		for i := range cap(in) {
			res, ok := <-out
			if !ok || res.Err == nil || (i > 0 && !errors.Is(res.Err, &Error{Code: ErrInvalidConfig})) {
				t.Fatalf("result %d = %+v, open=%v", i, res, ok)
			}
		}

		if _, ok := <-out; ok || c.Metrics().TasksStarted != 1 {
			t.Fatalf("extra result=%v, tasks started=%d, want false, 1", ok, c.Metrics().TasksStarted)
		}
	})
}

// TestConvertStreamCancelReleasesPump checks that canceling ctx releases the
// stream even when the caller never closes the input channel (C-L4 leak).
func TestConvertStreamCancelReleasesPump(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newFakeEngineConverter(t)

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		in := make(chan *Request)
		out := c.ConvertStream(ctx, in)

		in <- &Request{InputPath: "in.docx", OutputPath: "out.pdf"} // invalid: no format

		if res := <-out; res.Err == nil {
			t.Fatal("invalid request yielded success")
		}

		cancel()

		for range out {
		}
	})
}

func TestConvertIterClosed(t *testing.T) {
	c := &Converter{}
	c.closed.Store(true)

	count := 0
	for _, err := range c.ConvertIter(context.Background(), func(yield func(*Request) bool) {}) {
		count++

		if !errors.Is(err, &Error{Code: ErrClosed}) {
			t.Errorf("ConvertIter after Close yielded %v, want SDK_CLOSED", err)
		}
	}

	if count != 1 {
		t.Fatalf("ConvertIter after Close yielded %d results, want 1", count)
	}
}

func TestConvertIterAllInvalid(t *testing.T) {
	c, _ := newAccessorConverter(t)
	defer func() { _ = c.Close() }()

	in := func(yield func(*Request) bool) {
		yield(&Request{InputPath: "in.docx"})
	}

	var count int
	for res, err := range c.ConvertIter(context.Background(), in) {
		count++

		if err == nil || res.Status != TaskFailed {
			t.Fatalf("result = %+v, err = %v", res, err)
		}
	}

	if count != 1 {
		t.Fatalf("results = %d, want 1", count)
	}
}

// TestConvertIterBreakCancels checks that breaking out of the iter.Seq2 loop
// cancels production and releases the iterator and stream workers.
func TestConvertIterBreakCancels(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newFakeEngineConverter(t)

		seq := c.ConvertIter(context.Background(), func(yield func(*Request) bool) {
			for range 5 {
				if !yield(&Request{InputPath: "in.docx", OutputPath: "out.pdf", OutputFormat: "pdf"}) {
					return
				}
			}
		})

		seen := 0

		for res, err := range seq {
			if !errors.Is(err, res.Err) {
				t.Fatalf("iter yielded error %v, want Result.Err %v", err, res.Err)
			}

			seen++

			break
		}

		if seen != 1 {
			t.Fatalf("consumed %d results, want 1", seen)
		}
	})
}

func TestNewBuildConfigErrorsReturnInvalidConfig(t *testing.T) {
	cases := []struct {
		name  string
		cfg   Config
		cause error
	}{
		{
			name:  "missing ssh key file",
			cause: os.ErrNotExist,
			cfg: Config{
				Mode: ModeRemote,
				Remote: RemoteConfig{
					Endpoints: []Endpoint{{ID: "w1", Address: "127.0.0.1:2002"}},
					SSH: transport.SSHConfig{
						Address:        "ssh.example.com:22",
						User:           "uno",
						PrivateKeyPath: filepath.Join(t.TempDir(), "missing-key"),
						KnownHostsPath: filepath.Join(t.TempDir(), "known_hosts"),
					},
				},
			},
		},
		{
			name: "invalid endpoint containing dial error text",
			cfg: Config{
				Mode: ModeRemote,
				Remote: RemoteConfig{
					Endpoints: []Endpoint{{ID: "w1", Address: "pool: dial bad:address"}},
					Transport: failingTransport{err: errors.New("should not dial")},
				},
			},
		},
		{
			name: "duplicate remote endpoints",
			cfg: Config{
				Mode: ModeRemote,
				Remote: RemoteConfig{
					Endpoints: []Endpoint{
						{ID: "w1", Address: "127.0.0.1:2002"},
						{ID: "w2", Address: "127.0.0.1:2002"},
					},
					Transport: failingTransport{err: errors.New("should not dial")},
				},
			},
		},
		{
			name:  "missing shared directory",
			cause: os.ErrNotExist,
			cfg: Config{
				Mode: ModeRemote,
				Remote: RemoteConfig{
					Endpoints:   []Endpoint{{Address: "127.0.0.1:2002"}},
					Transport:   failingTransport{err: errors.New("should not dial")},
					SharedPaths: []SharedPath{{LocalRoot: filepath.Join(t.TempDir(), "missing-mount"), RemoteRoot: "/remote"}},
				},
			},
		},
		{
			name:  "missing stream temp dir",
			cause: os.ErrNotExist,
			cfg: Config{
				Mode: ModeRemote,
				Remote: RemoteConfig{
					Endpoints: []Endpoint{{ID: "w1", Address: "127.0.0.1:2002"}},
					Transport: failingTransport{err: errors.New("should not dial")},
				},
				Stream: StreamConfig{
					TempDir: filepath.Join(t.TempDir(), "nonexistent-dir"),
				},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := NewWithContext(t.Context(), WithConfig(tc.cfg))
			if !errors.Is(err, &Error{Code: ErrInvalidConfig}) {
				t.Errorf("NewWithContext err = %v, want INVALID_CONFIG", err)
			}

			if tc.cause != nil && !errors.Is(err, tc.cause) {
				t.Errorf("NewWithContext err = %v, want cause %v", err, tc.cause)
			}
		})
	}
}

func TestConvertErrorSameInstance(t *testing.T) {
	c := newFakeEngineConverter(t)

	res, err := c.Convert(t.Context(), &Request{
		InputPath:    filepath.Join(t.TempDir(), "missing.docx"),
		OutputPath:   filepath.Join(t.TempDir(), "out.pdf"),
		OutputFormat: "pdf",
	})
	if err == nil {
		t.Fatal("Convert succeeded for missing input, want error")
	}

	if res == nil || res.Err == nil {
		t.Fatalf("Convert Result = %+v, want non-nil Result.Err", res)
	}

	if !errors.Is(err, res.Err) {
		t.Fatalf("Convert returned err (%p) != res.Err (%p)", err, res.Err)
	}
}

func TestConvertBatchInvalidItemsMetadata(t *testing.T) {
	c := &Converter{version: VersionInfo{Major: 26, Minor: 8, Raw: "26.8"}}

	results, err := c.ConvertBatch(t.Context(), []*Request{
		{
			InputPath:    "in.docx",
			OutputPath:   "out.pdf",
			InputFormat:  "docx",
			OutputFormat: "pdf",
			FilterName:   "writer_pdf_Export",
			StoreOptions: map[string]any{"FilterName": "bogus"},
		},
		nil,
	})
	if err != nil {
		t.Fatalf("ConvertBatch aggregate err = %v, want nil", err)
	}

	r0 := results[0]
	if r0.InputPath != "in.docx" || r0.OutputPath != "out.pdf" ||
		r0.InputFormat != "docx" || r0.OutputFormat != "pdf" ||
		r0.FilterName != "writer_pdf_Export" || r0.LibreOfficeVersion.Raw != "26.8" {
		t.Fatalf("invalid result metadata incomplete: %+v", r0)
	}
}

func TestConvertStreamInvalidRequestsBypassEngineMetrics(t *testing.T) {
	c := newFakeEngineConverter(t)
	dir := t.TempDir()
	src := filepath.Join(dir, "in.docx")

	if err := os.WriteFile(src, []byte("not really a docx"), 0o600); err != nil {
		t.Fatalf("write fixture: %v", err)
	}

	in := make(chan *Request)
	out := c.ConvertStream(t.Context(), in)

	reqs := []*Request{
		{InputPath: src, OutputPath: filepath.Join(dir, "0.pdf")},                      // invalid
		{InputPath: src, OutputPath: filepath.Join(dir, "1.pdf"), OutputFormat: "pdf"}, // valid -> engine
		nil, // invalid
		{InputPath: src, OutputPath: filepath.Join(dir, "3.pdf"), FilterName: "f"},                  // valid -> engine
		{InputPath: src, OutputPath: filepath.Join(dir, "4.pdf"), OutputFormat: "pdf", Timeout: -1}, // invalid
	}

	go func() {
		defer close(in)

		for _, r := range reqs {
			in <- r
		}
	}()

	var got []*Result
	for res := range out {
		got = append(got, res)
	}

	if len(got) != len(reqs) {
		t.Fatalf("got %d results, want %d", len(got), len(reqs))
	}

	if m := c.Metrics(); m.TasksStarted != 2 {
		t.Fatalf("TasksStarted = %d, want 2 (root-invalid requests must bypass engine)", m.TasksStarted)
	}

	if got[0].OutputPath != reqs[0].OutputPath || !errors.Is(got[0].Err, &Error{Code: ErrInvalidConfig}) {
		t.Errorf("result[0] = %+v", got[0])
	}

	if got[2].Err == nil || !errors.Is(got[2].Err, &Error{Code: ErrInvalidConfig}) {
		t.Errorf("result[2] = %+v", got[2])
	}

	if got[4].OutputPath != reqs[4].OutputPath || !errors.Is(got[4].Err, &Error{Code: ErrInvalidConfig}) {
		t.Errorf("result[4] = %+v", got[4])
	}
}

func TestInvalidStoreOptionsBypassEngineMetrics(t *testing.T) {
	c := newFakeEngineConverter(t)
	dir := t.TempDir()
	src := filepath.Join(dir, "in.docx")

	if err := os.WriteFile(src, []byte("fixture"), 0o600); err != nil {
		t.Fatalf("write fixture: %v", err)
	}

	badReq := &Request{
		InputPath:    src,
		OutputPath:   filepath.Join(dir, "out.pdf"),
		OutputFormat: "pdf",
		StoreOptions: map[string]any{"Unpacked": true},
	}

	if res, err := c.Convert(t.Context(), badReq); res != nil || !errors.Is(err, &Error{Code: ErrInvalidConfig}) {
		t.Fatalf("Convert = (%+v, %v), want (nil, INVALID_CONFIG)", res, err)
	}

	batchRes, err := c.ConvertBatch(t.Context(), []*Request{badReq})
	if err != nil || len(batchRes) != 1 || !errors.Is(batchRes[0].Err, &Error{Code: ErrInvalidConfig}) {
		t.Fatalf("ConvertBatch = (%+v, %v), want single INVALID_CONFIG item", batchRes, err)
	}

	in := make(chan *Request, 1)
	in <- badReq

	close(in)

	var streamCount int
	for res := range c.ConvertStream(t.Context(), in) {
		streamCount++

		if !errors.Is(res.Err, &Error{Code: ErrInvalidConfig}) {
			t.Fatalf("ConvertStream result = %+v, want INVALID_CONFIG", res)
		}
	}

	if streamCount != 1 {
		t.Fatalf("ConvertStream emitted %d results, want 1", streamCount)
	}

	if m := c.Metrics(); m.TasksStarted != 0 {
		t.Fatalf("TasksStarted = %d, want 0 (invalid StoreOptions must fail at root validation)", m.TasksStarted)
	}
}

// TestConvertStreamCancelDrainsUpstream exercises cancellation under output
// backpressure (FR-19, AC-027). The bubble also checks for leaked goroutines.
func TestConvertStreamCancelDrainsUpstream(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newFakeEngineConverter(t)

		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()

		in := make(chan *Request, 3)
		in <- &Request{InputPath: "in.docx", OutputPath: "out1.pdf", OutputFormat: "pdf"}

		in <- &Request{InputPath: "in.docx", OutputPath: "out2.pdf", OutputFormat: "pdf"}

		in <- &Request{InputPath: "in.docx", OutputPath: "out3.pdf"}

		out := c.ConvertStream(ctx, in)
		if _, ok := <-out; !ok {
			t.Fatal("ConvertStream closed before yielding the first result")
		}

		// Let the next result block on delivery, then cancel while leaving in
		// open and out unread. All workers must exit without a reader.
		synctest.Wait()
		cancel()
		synctest.Wait()

		select {
		case _, ok := <-out:
			if ok {
				t.Fatal("ConvertStream still has a result blocked on delivery after cancel")
			}
		default:
			t.Fatal("ConvertStream did not close the result channel after cancel")
		}
	})
}

func TestNilAndZeroConverterCloseMetrics(t *testing.T) {
	var nilConv *Converter
	if err := nilConv.Close(); err != nil {
		t.Fatalf("(*Converter)(nil).Close() = %v", err)
	}

	if m := nilConv.Metrics(); m.TasksStarted != 0 || len(m.Workers) != 0 {
		t.Fatalf("(*Converter)(nil).Metrics() = %+v, want zero", m)
	}

	zero := &Converter{}
	if err := zero.Close(); err != nil {
		t.Fatalf("(&Converter{}).Close() = %v", err)
	}

	if m := zero.Metrics(); m.TasksStarted != 0 || len(m.Workers) != 0 {
		t.Fatalf("(&Converter{}).Metrics() = %+v, want zero", m)
	}
}

// BenchmarkConcurrentReaderConversions measures pairs of Reader-to-PDF tasks
// with the SDK defaults for staging. Set LO_TEST_SOFFICE to a local binary.
func BenchmarkConcurrentReaderConversions(b *testing.B) {
	exe := os.Getenv("LO_TEST_SOFFICE")
	if exe == "" {
		b.Skip("set LO_TEST_SOFFICE for the two-worker benchmark")
	}

	doc, err := os.ReadFile(filepath.Join("testdata", "sample.docx"))
	if err != nil {
		b.Fatal(err)
	}

	client, err := NewWithContext(b.Context(), WithConfig(Config{
		Standalone: StandaloneConfig{Executable: exe, WorkerCount: 2, RuntimeDir: b.TempDir()},
	}))
	if err != nil {
		b.Fatal(err)
	}

	b.Cleanup(func() {
		if closeErr := client.Close(); closeErr != nil {
			b.Error(closeErr)
		}
	})

	run := func() error {
		_, convertErr := client.Convert(b.Context(), &Request{SourceReader: bytes.NewReader(doc), DestinationWriter: io.Discard, OutputFormat: "pdf"})
		return convertErr
	}
	// Warm both sessions and the PDF filters outside the timed loop.
	for range 2 {
		if warmErr := run(); warmErr != nil {
			b.Fatal(warmErr)
		}
	}

	before := client.Metrics()
	done := make(chan error, 2)

	b.ReportAllocs()

	for b.Loop() {
		for range 2 {
			go func() { done <- run() }()
		}

		if convertErr := errors.Join(<-done, <-done); convertErr != nil {
			b.Fatal(convertErr)
		}
	}

	after := client.Metrics()
	if after.TempBytesLive != 0 || after.TempFilesLive != 0 || after.TasksSucceeded-before.TasksSucceeded != uint64(b.N)*2 {
		b.Fatalf("unexpected task or staging counters: %+v", after)
	}

	b.ReportMetric(float64(after.BackpressureNs-before.BackpressureNs)/float64(time.Millisecond)/float64(b.N), "ms-wait/pair")
}

// Helpers and test doubles

// failingTransport stands in for a tunnel that cannot reach the remote UNO
// target, exercising the New orchestration error path without LibreOffice.
type failingTransport struct{ err error }

func (f failingTransport) DialContext(context.Context, string, string) (net.Conn, error) {
	return nil, f.err
}

// contextTransport fails with the caller's context error, standing in for a
// dial that was canceled during startup.
type contextTransport struct{}

func (contextTransport) DialContext(ctx context.Context, _, _ string) (net.Conn, error) {
	return nil, ctx.Err()
}

// stubRuntime satisfies runtime.Runtime without starting any process. The
// engine is built directly in these tests, so Transport is never dialed.
type stubRuntime struct {
	closed bool
}

func (s *stubRuntime) Start(context.Context) error { return nil }

func (s *stubRuntime) Endpoints() []string { return []string{"127.0.0.1:2002"} }

func (s *stubRuntime) Transport() transport.Transport { return nil }

func (s *stubRuntime) Close() error {
	s.closed = true
	return nil
}

type closeErrorRuntime struct {
	stubRuntime

	err error
}

func (s *closeErrorRuntime) Close() error {
	s.closed = true
	return s.err
}

// stubSession is a worker.Session carrying a capability snapshot. Conversion
// requests never reach a real UNO peer in these accessor tests. When
// refreshCaps is set, RefreshCapabilities swaps it in so the engine observes a
// different runtime build without a live LibreOffice instance (A7). The mutex
// keeps that swap race-free against concurrent capability reads.
type stubSession struct {
	mu          sync.RWMutex
	caps        *uno.Capabilities
	refreshCaps *uno.Capabilities
	refreshErr  error
}

func (s *stubSession) Probe(context.Context) error { return nil }

func (s *stubSession) Capabilities() *uno.Capabilities {
	s.mu.RLock()
	defer s.mu.RUnlock()

	return s.caps
}

func (s *stubSession) RefreshCapabilities(context.Context) (*uno.Capabilities, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.refreshErr != nil {
		return nil, s.refreshErr
	}

	if s.refreshCaps != nil {
		s.caps = s.refreshCaps
	}
	return s.caps, nil
}

func (s *stubSession) Close() error { return nil }

// fakeSession satisfies worker.Session without LibreOffice so the stream
// dispatch path can be exercised end to end. Conversions fail after request
// validation (the session is not uno-backed), which is enough to observe
// ordering, error provenance and cancellation.
type fakeSession struct{}

func (fakeSession) Probe(context.Context) error { return nil }

func (fakeSession) Capabilities() *uno.Capabilities { return &uno.Capabilities{} }

func (fakeSession) RefreshCapabilities(context.Context) (*uno.Capabilities, error) {
	return &uno.Capabilities{}, nil
}

func (fakeSession) Close() error { return nil }

func newAccessorConverter(t *testing.T) (*Converter, *stubRuntime) {
	t.Helper()

	caps := uno.NewCapabilities(
		uno.RuntimeInfo{ProductName: "LibreOffice", Version: "26.8.3.1", BuildID: "build-1", Platform: "test"},
		[]uno.Filter{{Name: "writer_pdf_Export", Extensions: []string{"pdf"}}},
	)

	eng, err := engine.NewWithContext(context.Background(),
		engine.WithEndpoint("127.0.0.1:2002"),
		engine.WithPoolDial(func(context.Context, string, *slog.Logger) (worker.Session, error) {
			return &stubSession{caps: caps}, nil
		}),
		engine.WithLogger(slog.New(slog.DiscardHandler)),
	)
	if err != nil {
		t.Fatalf("engine.NewWithContext: %v", err)
	}

	rt := &stubRuntime{}

	return &Converter{
		engine:  eng,
		rt:      rt,
		version: parseVersion("26.8.3.1", "build-1"),
	}, rt
}

func newFakeEngineConverter(t *testing.T) *Converter {
	t.Helper()

	eng, err := engine.New(
		engine.WithEndpoint("127.0.0.1:2002"),
		engine.WithLogger(slog.New(slog.DiscardHandler)),
		engine.WithPoolDial(func(context.Context, string, *slog.Logger) (worker.Session, error) {
			return fakeSession{}, nil
		}),
	)
	if err != nil {
		t.Fatalf("engine.New: %v", err)
	}

	t.Cleanup(func() { _ = eng.Close() })

	return &Converter{engine: eng}
}
