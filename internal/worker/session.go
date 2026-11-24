// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

// Package worker schedules conversion work across one Worker per LibreOffice
// endpoint: acquisition, periodic health arbitration, failure isolation and
// configurable reconnection (FR-08 / FR-09). It contains no protocol codecs
// and no conversion business logic.
package worker

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"sync"

	"github.com/chaunsin/go-libreoffice-convert/internal/uno"
)

// Session is the pool's view of one connected Runtime. The production
// implementation is *UnoSession; tests and embedders may substitute fakes
// through Config.Dial.
type Session interface {
	// Probe reports whether the Runtime is alive and holds no resident
	// documents (the "accepts new loads" cleanliness check, FR-08/FR-09).
	Probe(ctx context.Context) error
	// Capabilities returns the cached immutable capability snapshot.
	Capabilities() *uno.Capabilities
	// RefreshCapabilities rebuilds the snapshot from the live Runtime and
	// atomically replaces the cached one (FR-04 refresh trigger points).
	RefreshCapabilities(ctx context.Context) (*uno.Capabilities, error)
	// Close releases the connection.
	Close() error
}

// UnoSession is the production Session over a *uno.Session. It caches the
// capability snapshot so per-task Filter resolution never re-enumerates the
// FilterFactory.
type UnoSession struct {
	Sess *uno.Session

	mu   sync.RWMutex
	caps *uno.Capabilities
}

// NewUnoSession builds the production Session and discovers the initial
// capability snapshot. A discovery failure leaves no usable session.
func NewUnoSession(ctx context.Context, endpoint string, log *slog.Logger) (*UnoSession, error) {
	s, err := uno.Dial(ctx, unoURL(endpoint), log)
	if err != nil {
		return nil, err
	}

	caps, err := s.DiscoverCapabilities(ctx)
	if err != nil {
		_ = s.Close()
		return nil, fmt.Errorf("pool: discover capabilities of %s: %w", endpoint, err)
	}

	return &UnoSession{Sess: s, caps: caps}, nil
}

// NewUnoSessionConn builds the production Session over an already-established
// connection (Transport-backed, design.md §5.1). It discovers the initial
// capability snapshot just like NewUnoSession. On failure the connection is
// already closed by the URP layer.
func NewUnoSessionConn(ctx context.Context, conn net.Conn, log *slog.Logger) (*UnoSession, error) {
	s, err := uno.DialConn(ctx, conn, uno.ComponentContextName, log)
	if err != nil {
		return nil, err
	}

	caps, err := s.DiscoverCapabilities(ctx)
	if err != nil {
		_ = s.Close()
		return nil, fmt.Errorf("pool: discover capabilities: %w", err)
	}

	return &UnoSession{Sess: s, caps: caps}, nil
}

// NewUnoSessionWithCapabilities wraps an already-connected session and its
// capability snapshot. Production code uses NewUnoSession or
// NewUnoSessionConn; this constructor is the seam higher-layer tests use to
// script a conversion without LibreOffice.
func NewUnoSessionWithCapabilities(sess *uno.Session, caps *uno.Capabilities) *UnoSession {
	return &UnoSession{Sess: sess, caps: caps}
}

// Probe implements the health/cleanliness probe on the live session.
func (u *UnoSession) Probe(ctx context.Context) error {
	desktop, err := u.Sess.DesktopAccess(ctx)
	if err != nil {
		return err
	}

	defer func() { _ = desktop.Release() }()

	count, err := u.Sess.ComponentCount(ctx, desktop)
	if err != nil {
		return err
	}

	if count != 0 {
		return fmt.Errorf("pool: runtime holds %d resident component(s)", count)
	}
	return nil
}

// Capabilities returns the cached snapshot.
func (u *UnoSession) Capabilities() *uno.Capabilities {
	u.mu.RLock()
	defer u.mu.RUnlock()

	return u.caps
}

// RefreshCapabilities rebuilds the snapshot and swaps it atomically.
func (u *UnoSession) RefreshCapabilities(ctx context.Context) (*uno.Capabilities, error) {
	caps, err := u.Sess.DiscoverCapabilities(ctx)
	if err != nil {
		return nil, err
	}

	u.mu.Lock()
	u.caps = caps
	u.mu.Unlock()

	return caps, nil
}

// Close implements Session.
func (u *UnoSession) Close() error { return u.Sess.Close() }

func unoURL(endpoint string) string {
	host, port, err := net.SplitHostPort(endpoint)
	if err != nil {
		// ValidateEndpoints rejects this shape before dial; keep a sane fallback.
		return "uno:socket,host=" + endpoint + ",port=0;urp;StarOffice.ComponentContext"
	}
	return "uno:socket,host=" + host + ",port=" + port + ";urp;StarOffice.ComponentContext"
}
