// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package uno

import (
	"context"
	"errors"
	"testing"

	"github.com/chaunsin/go-libreoffice-convert/internal/unotype"
)

func TestDesktopAccessAndComponentCount(t *testing.T) {
	tr := newFakeTransport()
	tr.handle = desktopHandle(2)
	s := testSession(t, tr)

	defer func() { _ = s.Close() }()

	desktop, err := s.DesktopAccess(context.Background())
	if err != nil {
		t.Fatalf("DesktopAccess: %v", err)
	}
	defer func() { _ = desktop.Release() }()

	if desktop.Interface() != XDesktop {
		t.Fatalf("interface = %s, want XDesktop", desktop.Interface().Name)
	}

	count, err := ComponentCount(context.Background(), desktop)
	if err != nil || count != 2 {
		t.Fatalf("ComponentCount = %d, %v; want 2, nil", count, err)
	}
}

func TestDesktopAccessFailure(t *testing.T) {
	tr := newFakeTransport()
	tr.handle = func(c fakeCall) (any, []any, error) {
		if c.method == CreateInstanceWithContext {
			return nil, nil, errors.New("uno: scripted desktop failure")
		}
		return bootstrapHandle(c)
	}
	s := testSession(t, tr)

	defer func() { _ = s.Close() }()

	if _, err := s.DesktopAccess(context.Background()); err == nil {
		t.Fatal("DesktopAccess accepted a failed service creation")
	}
}

func TestComponentCountRejectsMalformedReplies(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(func(fakeCall) (any, []any, error)) func(fakeCall) (any, []any, error)
	}{
		{
			name: "getComponents is not an interface",
			mutate: func(next func(fakeCall) (any, []any, error)) func(fakeCall) (any, []any, error) {
				return func(c fakeCall) (any, []any, error) {
					if c.method == GetComponents {
						return "not-an-interface", nil, nil
					}
					return next(c)
				}
			},
		},
		{
			name: "createEnumeration is not an interface",
			mutate: func(next func(fakeCall) (any, []any, error)) func(fakeCall) (any, []any, error) {
				return func(c fakeCall) (any, []any, error) {
					if c.method == CreateEnumeration {
						return int32(1), nil, nil
					}
					return next(c)
				}
			},
		},
		{
			name: "hasMoreElements is not a bool",
			mutate: func(next func(fakeCall) (any, []any, error)) func(fakeCall) (any, []any, error) {
				return func(c fakeCall) (any, []any, error) {
					if c.method == HasMoreElements {
						return int32(1), nil, nil
					}
					return next(c)
				}
			},
		},
		{
			name: "nextElement fails",
			mutate: func(next func(fakeCall) (any, []any, error)) func(fakeCall) (any, []any, error) {
				return func(c fakeCall) (any, []any, error) {
					if c.method == HasMoreElements {
						return true, nil, nil
					}

					if c.method == NextElement {
						return nil, nil, errors.New("uno: scripted enumeration failure")
					}
					return next(c)
				}
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tr := newFakeTransport()
			tr.handle = tt.mutate(desktopHandle(1))
			s := testSession(t, tr)

			defer func() { _ = s.Close() }()

			desktop, err := s.DesktopAccess(context.Background())
			if err != nil {
				t.Fatalf("DesktopAccess: %v", err)
			}
			defer func() { _ = desktop.Release() }()

			if _, err := ComponentCount(context.Background(), desktop); err == nil {
				t.Fatal("ComponentCount accepted a malformed reply")
			}
		})
	}
}

func TestNewSessionWithTransport(t *testing.T) {
	tr := newFakeTransport()

	s, err := NewSessionWithTransport(context.Background(), tr, initialObjectName, discardLogger())
	if err != nil {
		t.Fatalf("NewSessionWithTransport: %v", err)
	}
	defer func() { _ = s.Close() }()

	if s.Context() == nil || s.Context().OID() != "ctx-1" {
		t.Fatalf("context = %+v", s.Context())
	}
}

func TestNewCapabilitiesCopiesFilters(t *testing.T) {
	filters := []Filter{{Name: "pdf", Extensions: []string{"pdf"}}}
	caps := NewCapabilities(RuntimeInfo{ProductName: "LO", Version: "1"}, filters)

	filters[0].Name = "mutated"
	filters[0].Extensions[0] = "mutated"

	got := caps.Filters()
	if len(got) != 1 || got[0].Name != "pdf" || got[0].Extensions[0] != "pdf" {
		t.Fatalf("snapshot was mutated through its input: %+v", got)
	}
}

// desktopHandle extends bootstrapHandle with the component-enumeration chain.
func desktopHandle(count int) func(fakeCall) (any, []any, error) {
	remaining := count

	return func(c fakeCall) (any, []any, error) {
		switch c.method {
		case GetComponents:
			return unotype.Interface{OID: "access-1", Type: XEnumerationAccess}, nil, nil
		case CreateEnumeration:
			return unotype.Interface{OID: "enum-1", Type: XEnumeration}, nil, nil
		case HasMoreElements:
			more := remaining > 0
			if more {
				remaining--
			}
			return more, nil, nil
		case NextElement:
			return unotype.Interface{OID: "component-1", Type: XComponent}, nil, nil
		default:
			return bootstrapHandle(c)
		}
	}
}
