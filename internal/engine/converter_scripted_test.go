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
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chaunsin/go-libreoffice-convert/internal/uno"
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
	closeVetoes int
	closeCalls  int
	services    any
	output      []byte
	closed      bool
}

func (s *scriptedTransport) Call(_ context.Context, oid string, _ *urp.Type, m *urp.Method, args []any) (any, []any, error) {
	s.mu.Lock()
	s.calls = append(s.calls, m.Name)
	s.mu.Unlock()

	switch m {
	case urp.MethodQueryInterface:
		want, ok := args[0].(*urp.Type)
		if !ok {
			return nil, nil, fmt.Errorf("scripted: queryInterface argument is %T, want *urp.Type", args[0])
		}

		if oid == uno.ComponentContextName && want == uno.XInterface {
			return anyOf(uno.XInterface, "ctx-1"), nil, nil
		}

		if oid == "ctx-1" && want == uno.XComponentContext {
			return anyOf(uno.XComponentContext, "ctx-1"), nil, nil
		}

		return anyOf(want, oid), nil, nil
	case uno.GetServiceManager:
		return urp.Interface{OID: "sm-1", Type: uno.XMultiComponentFactory}, nil, nil
	case uno.CreateInstanceWithContext:
		name, _ := args[0].(string)
		if name != uno.DesktopService {
			return nil, nil, fmt.Errorf("scripted: unexpected service %q", name)
		}
		return urp.Interface{OID: "desktop-1", Type: uno.XInterface}, nil, nil
	case uno.LoadComponentFromURL:
		if s.loadErr != nil {
			return nil, nil, s.loadErr
		}
		return urp.Interface{OID: "doc-1", Type: uno.XComponent}, nil, nil
	case uno.GetSupportedServiceNames:
		return s.services, nil, nil
	case uno.StoreToURL:
		if s.storeErr != nil {
			return nil, nil, s.storeErr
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
		return urp.Interface{OID: "access-1", Type: uno.XEnumerationAccess}, nil, nil
	case uno.CreateEnumeration:
		return urp.Interface{OID: "enum-1", Type: uno.XEnumeration}, nil, nil
	case uno.HasMoreElements:
		return false, nil, nil
	case uno.NextElement:
		return nil, nil, nil
	default:
		return nil, nil, fmt.Errorf("scripted: unexpected call %s on %q", m.Name, oid)
	}
}

func (s *scriptedTransport) Release(string, *urp.Type) error { return nil }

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

func TestConvertPipelineFilterFailure(t *testing.T) {
	var (
		tr  = newScriptedTransport()
		c   = newScriptedConverter(t, tr, scriptedCapabilities())
		req = scriptedRequest(t)
	)

	req.Format = "docx"

	res, err := c.Convert(context.Background(), req)
	if err == nil || res.Status != StatusFailed {
		t.Fatalf("result = %+v err=%v", res, err)
	}

	if !errors.Is(err, ErrUnsupportedFormat) {
		t.Fatalf("err = %v, want ErrUnsupportedFormat", err)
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

func newScriptedTransport() *scriptedTransport {
	return &scriptedTransport{
		services: []any{"com.sun.star.text.TextDocument"},
		output:   []byte("%PDF-1.7 scripted\n"),
	}
}

func anyOf(t *urp.Type, oid string) urp.Any {
	return urp.Any{Type: t, Value: urp.Interface{OID: oid, Type: t}}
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
