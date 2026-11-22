// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"testing"
	"time"

	"github.com/chaunsin/go-libreoffice-convert/internal/interaction"
	"github.com/chaunsin/go-libreoffice-convert/internal/uno"
	"github.com/chaunsin/go-libreoffice-convert/internal/worker"
)

// scriptedSession is a worker.Session for pool-level tests that do not need a
// UNO conversion.
type scriptedSession struct {
	caps       *uno.Capabilities
	probeErr   error
	refreshErr error
	closeErr   error
}

func (s *scriptedSession) Probe(context.Context) error { return s.probeErr }

func (s *scriptedSession) Capabilities() *uno.Capabilities { return s.caps }

func (s *scriptedSession) RefreshCapabilities(context.Context) (*uno.Capabilities, error) {
	if s.refreshErr != nil {
		return nil, s.refreshErr
	}
	return s.caps, nil
}

func (s *scriptedSession) Close() error { return s.closeErr }

func TestNewAndCloseOwnedTempDir(t *testing.T) {
	c, err := New(
		WithEndpoint("127.0.0.1:2002"),
		WithPoolDial(func(context.Context, string, *slog.Logger) (worker.Session, error) {
			return &scriptedSession{caps: scriptedCaps()}, nil
		}),
		WithLogger(testLogger()),
	)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	staging := c.temp.dir
	if !c.ownsTemp {
		t.Fatal("New without TempDir did not own its staging directory")
	}

	if c.Closed() {
		t.Fatal("New returned a closed converter")
	}

	if err := c.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	if !c.Closed() {
		t.Fatal("Close did not mark the converter closed")
	}

	if _, err := os.Stat(staging); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("owned staging dir survived Close: %v", err)
	}

	if err := c.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
}

func TestCloseJoinsSessionError(t *testing.T) {
	sess := &scriptedSession{caps: scriptedCaps(), closeErr: errors.New("scripted close failure")}

	c, err := New(
		WithEndpoint("127.0.0.1:2002"),
		WithPoolDial(func(context.Context, string, *slog.Logger) (worker.Session, error) {
			return sess, nil
		}),
		WithLogger(testLogger()),
	)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	if err := c.Close(); err == nil {
		t.Fatal("Close swallowed the session error")
	}
}

func TestCapabilitiesWithoutSnapshot(t *testing.T) {
	c := newPoolConverter(t, &scriptedSession{})

	if _, err := c.Capabilities(context.Background()); !errors.Is(err, ErrWorkerUnavailable) {
		t.Fatalf("Capabilities err = %v, want ErrWorkerUnavailable", err)
	}
}

func TestRefreshCapabilities(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		c := newPoolConverter(t, &scriptedSession{caps: scriptedCaps()})

		if err := c.RefreshCapabilities(context.Background()); err != nil {
			t.Fatalf("RefreshCapabilities: %v", err)
		}
	})

	t.Run("failure", func(t *testing.T) {
		c := newPoolConverter(t, &scriptedSession{caps: scriptedCaps(), refreshErr: errors.New("scripted refresh failure")})

		if err := c.RefreshCapabilities(context.Background()); err == nil {
			t.Fatal("RefreshCapabilities swallowed the refresh error")
		}
	})
}

func TestCapabilitiesView(t *testing.T) {
	if got := capabilitiesView("worker", time.Time{}, nil); got != nil {
		t.Fatalf("capabilitiesView(nil) = %+v", got)
	}

	caps := uno.NewCapabilities(uno.RuntimeInfo{
		ProductName: "LibreOffice",
		Version:     "26.8",
		BuildID:     "build",
		Platform:    "linux",
	}, []uno.Filter{
		{
			Name:            "writer_pdf_Export",
			UIName:          "PDF",
			DocumentService: "com.sun.star.text.TextDocument",
			Type:            "writer_pdf_Export",
			Flags:           uno.FilterImport | uno.FilterExport | uno.FilterDefault,
			Extensions:      []string{"pdf"},
		},
	})

	now := time.Now()

	view := capabilitiesView("127.0.0.1:2002", now, caps)
	if view == nil || view.ProductName != "LibreOffice" || view.Endpoint != "127.0.0.1:2002" || !view.ConnectedAt.Equal(now) {
		t.Fatalf("view = %+v", view)
	}

	if len(view.Filters) != 1 {
		t.Fatalf("filters = %+v", view.Filters)
	}

	f := view.Filters[0]
	if !f.Import || !f.Export || !f.Default || f.Extensions[0] != "pdf" {
		t.Fatalf("filter = %+v", f)
	}
}

func TestWithInteractionHandlerOption(t *testing.T) {
	policy := interaction.PolicyFunc(func(context.Context, interaction.Event) interaction.Response {
		return interaction.Response{Choice: interaction.ChoiceAbort}
	})

	o := defaultOptions()
	WithInteractionHandler(policy)(&o)

	if o.InteractionHandler == nil {
		t.Fatal("WithInteractionHandler did not set the policy")
	}
}

func scriptedCaps() *uno.Capabilities {
	return uno.NewCapabilities(uno.RuntimeInfo{
		ProductName: "LibreOffice",
		Version:     "26.8.0.0",
	}, []uno.Filter{
		{
			Name:            "writer_pdf_Export",
			DocumentService: "com.sun.star.text.TextDocument",
			Type:            "writer_pdf_Export",
			Flags:           uno.FilterExport | uno.FilterDefault,
			Extensions:      []string{"pdf"},
		},
	})
}

func newPoolConverter(t *testing.T, sess worker.Session) *Converter {
	t.Helper()

	p, err := worker.New(context.Background(), []string{"127.0.0.1:2002"},
		worker.WithDial(func(context.Context, string, *slog.Logger) (worker.Session, error) {
			return sess, nil
		}),
		worker.WithLogger(testLogger()),
	)
	if err != nil {
		t.Fatalf("worker.New: %v", err)
	}

	t.Cleanup(func() { _ = p.Close() })

	c := &Converter{
		opts:  defaultOptions(),
		p:     p,
		sem:   make(chan struct{}, 1),
		queue: make(chan struct{}, 1),
		log:   testLogger(),
	}
	c.exec = c.runAdmitted

	return c
}
