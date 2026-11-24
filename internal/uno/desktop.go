// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package uno

import (
	"context"
	"fmt"

	"github.com/chaunsin/go-libreoffice-convert/internal/unotype"
)

// DesktopAccess creates the desktop service and queries the XDesktop interface
// used by the component-count cleanliness probe.
func (s *Session) DesktopAccess(ctx context.Context) (*Object, error) {
	return s.Service(ctx, DesktopService, XDesktop)
}

// ComponentCount returns how many components the desktop currently holds. A
// healthy idle Runtime reports zero; a non-zero count means a document object
// is still resident (leaked close, vetoed close or a residual conversion), so
// the instance must not accept new loads yet.
//
// getComponents returns an XEnumerationAccess; the enumeration itself must be
// obtained through createEnumeration. Calling XEnumeration members on the
// access object is a protocol violation LibreOffice punishes by terminating
// the bridge (verified against 26.8.3.1). The access and enumeration references
// are released before returning; the caller owns the desktop reference.
func ComponentCount(ctx context.Context, desktop *Object) (int, error) {
	ret, _, err := desktop.Call(ctx, GetComponents)
	if err != nil {
		return 0, fmt.Errorf("uno: desktop getComponents: %w", err)
	}

	ref, ok := ret.(unotype.Interface)
	if !ok || ref.OID == "" {
		return 0, fmt.Errorf("uno: getComponents returned %T, want an interface", ret)
	}

	access := desktop.session.track(&Object{session: desktop.session, oid: ref.OID, iface: XEnumerationAccess})

	defer func() { _ = access.Release() }()

	eret, _, err := access.Call(ctx, CreateEnumeration)
	if err != nil {
		return 0, fmt.Errorf("uno: components createEnumeration: %w", err)
	}

	eref, ok := eret.(unotype.Interface)
	if !ok || eref.OID == "" {
		return 0, fmt.Errorf("uno: createEnumeration returned %T, want an interface", eret)
	}

	enum := desktop.session.track(&Object{session: desktop.session, oid: eref.OID, iface: XEnumeration})

	defer func() { _ = enum.Release() }()

	count := 0

	for {
		more, _, err := enum.Call(ctx, HasMoreElements)
		if err != nil {
			return count, fmt.Errorf("uno: enumeration hasMoreElements: %w", err)
		}

		has, ok := more.(bool)
		if !ok {
			return count, fmt.Errorf("uno: hasMoreElements returned %T, want bool", more)
		}

		if !has {
			return count, nil
		}

		if _, _, err := enum.Call(ctx, NextElement); err != nil {
			return count, fmt.Errorf("uno: enumeration nextElement: %w", err)
		}

		count++
	}
}
