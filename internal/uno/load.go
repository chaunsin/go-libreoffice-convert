// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package uno

import (
	"context"
	"errors"
	"fmt"

	"github.com/chaunsin/go-libreoffice-convert/internal/urp"
)

// ErrLoadAborted reports that loadComponentFromURL answered with a null
// reference: the office aborted the load without raising an exception. On a
// headless runtime without an InteractionHandler this is how the password
// prompt of an encrypted document surfaces (verified against 26.8.3.1).
var ErrLoadAborted = errors.New("uno: loadComponentFromURL returned no document (load aborted)")

// LoadComponent loads the document at a file:// URL through the desktop's
// XComponentLoader and returns it as an XComponent reference. props carries
// com.sun.star.beans.PropertyValue structs as built by PropertyValueOf. The
// desktop reference is single-use and released before returning; the returned
// document is tracked by the session and must be closed through XCloseable and
// released by the caller (Session.Close releases it only as a fallback).
func (s *Session) LoadComponent(ctx context.Context, url string, props []any) (*Object, error) {
	desktop, err := s.Desktop(ctx)
	if err != nil {
		return nil, err
	}

	defer func() { _ = desktop.Release() }()

	ret, _, err := desktop.Call(ctx, LoadComponentFromURL, url, "_blank", int32(0), props)
	if err != nil {
		return nil, fmt.Errorf("uno: loadComponentFromURL %s: %w", url, err)
	}

	ref, ok := ret.(urp.Interface)
	if !ok {
		return nil, urp.MarkProtocol(fmt.Errorf("uno: loadComponentFromURL returned %T, want an interface", ret))
	}

	if ref.OID == "" {
		return nil, ErrLoadAborted
	}

	return s.track(&Object{session: s, oid: ref.OID, iface: XComponent}), nil
}
