// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package uno

import (
	"context"
	"errors"
	"testing"

	"github.com/chaunsin/go-libreoffice-convert/internal/urp"
)

// TestDiscoverCapabilitiesRefsBounded verifies M1 across repeated capability
// refreshes: factory, detection, provider and configuration-node references
// are all released per discovery, so a long-lived session keeps only its
// session-lifetime context references.
func TestDiscoverCapabilitiesRefsBounded(t *testing.T) {
	f := newFakeTransport()
	f.handle = discoverHandle

	s := testSession(t, f)
	defer func() { _ = s.Close() }()

	base := trackedCount(s)

	const cycles = 5

	for range cycles {
		caps, err := s.DiscoverCapabilities(context.Background())
		if err != nil {
			t.Fatalf("DiscoverCapabilities: %v", err)
		}

		if caps.Runtime().ProductName != "LibreOffice" || len(caps.Filters()) != 1 {
			t.Fatalf("unexpected snapshot: %+v", caps)
		}

		if got := trackedCount(s); got != base {
			t.Fatalf("refs = %d after discovery, want %d (leak)", got, base)
		}
	}

	// Each cycle releases 11 references: three Service chains (service
	// manager + intermediate XInterface + requested interface each), the
	// configuration node's XInterface and its XNameAccess view.
	if want := cycles * 11; len(f.released) != want {
		t.Fatalf("released %d references after %d cycles, want %d", len(f.released), cycles, want)
	}

	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	if want := cycles*11 + base; len(f.released) != want {
		t.Fatalf("released %d references after Close, want %d", len(f.released), want)
	}
}

// TestDiscoverCapabilitiesErrorPathReleases verifies that a discovery failing
// after the services were created still releases every reference it obtained.
func TestDiscoverCapabilitiesErrorPathReleases(t *testing.T) {
	f := newFakeTransport()
	f.handle = func(c fakeCall) (any, []any, error) {
		// The version property fails after factory, detection, provider and
		// node references were all acquired.
		if c.method == GetByName && c.oid == "node-1" && c.args[0] == "ooSetupVersionAboutBox" {
			return nil, nil, errors.New("config read failed")
		}

		return discoverHandle(c)
	}

	s := testSession(t, f)
	defer func() { _ = s.Close() }()

	base := trackedCount(s)

	if _, err := s.DiscoverCapabilities(context.Background()); err == nil {
		t.Fatal("DiscoverCapabilities accepted a failing config read")
	}

	if got := trackedCount(s); got != base {
		t.Fatalf("refs = %d after failed discovery, want %d (leak)", got, base)
	}
}

// TestConfigNodeErrorPathsRelease verifies the provider and the intermediate
// node XInterface are released when opening or querying the node fails.
func TestConfigNodeErrorPathsRelease(t *testing.T) {
	tests := []struct {
		name   string
		handle func(fakeCall) (any, []any, error)
	}{
		{
			name: "createInstanceWithArguments fails",
			handle: func(c fakeCall) (any, []any, error) {
				if c.method == CreateInstanceWithArguments {
					return nil, nil, errors.New("no such node")
				}

				return discoverHandle(c)
			},
		},
		{
			name: "node does not support XNameAccess",
			handle: func(c fakeCall) (any, []any, error) {
				if c.method == urp.MethodQueryInterface && c.oid == "node-1" {
					return urp.Any{Type: urp.TypeVoid}, nil, nil
				}

				return discoverHandle(c)
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFakeTransport()
			f.handle = tt.handle

			s := testSession(t, f)
			defer func() { _ = s.Close() }()

			base := trackedCount(s)

			if _, err := ConfigNode(context.Background(), s, productNode); err == nil {
				t.Fatal("ConfigNode accepted a failing node")
			}

			if got := trackedCount(s); got != base {
				t.Fatalf("refs = %d after failed ConfigNode, want %d (leak)", got, base)
			}
		})
	}
}

// TestConfigNodeReleasesIntermediateInterface verifies the success path: the
// returned XNameAccess stays tracked for the caller, while the provider and
// the node's single-use XInterface are already released.
func TestConfigNodeReleasesIntermediateInterface(t *testing.T) {
	f := newFakeTransport()
	f.handle = discoverHandle

	s := testSession(t, f)
	defer func() { _ = s.Close() }()

	base := trackedCount(s)

	access, err := ConfigNode(context.Background(), s, productNode)
	if err != nil {
		t.Fatalf("ConfigNode: %v", err)
	}

	if got := trackedCount(s); got != base+1 {
		t.Fatalf("refs = %d after ConfigNode, want %d (only the access view)", got, base+1)
	}

	if err := access.Release(); err != nil {
		t.Fatalf("access Release: %v", err)
	}

	if got := trackedCount(s); got != base {
		t.Fatalf("refs = %d after access Release, want %d", got, base)
	}
}

// discoverHandle scripts the full DiscoverCapabilities chain: the bootstrap,
// the FilterFactory/TypeDetection/ConfigurationProvider services and the
// product configuration node. Every service instance gets a distinct OID so
// release accounting can be asserted per reference.
func discoverHandle(c fakeCall) (any, []any, error) {
	switch c.method {
	case CreateInstanceWithContext:
		switch c.args[0] {
		case filterFactoryService:
			return urp.Interface{OID: "factory-1", Type: XInterface}, nil, nil
		case typeDetectionService:
			return urp.Interface{OID: "detection-1", Type: XInterface}, nil, nil
		case configProviderService:
			return urp.Interface{OID: "provider-1", Type: XInterface}, nil, nil
		}
	case CreateInstanceWithArguments:
		return urp.Interface{OID: "node-1", Type: XInterface}, nil, nil
	case GetElementNames:
		switch c.oid {
		case "factory-1":
			return []any{writerPDFExport}, nil, nil
		case "detection-1":
			return []any{pdfType}, nil, nil
		}
	case GetByName:
		switch c.oid {
		case "factory-1":
			return propertySequenceValue(
				PropertyValueOf("Name", urp.Any{Type: urp.TypeString, Value: writerPDFExport}),
				PropertyValueOf("UIName", urp.Any{Type: urp.TypeString, Value: "PDF"}),
				PropertyValueOf("DocumentService", urp.Any{Type: urp.TypeString, Value: textDocumentService}),
				PropertyValueOf("Type", urp.Any{Type: urp.TypeString, Value: pdfType}),
				PropertyValueOf("Flags", urp.Any{Type: urp.TypeLong, Value: FilterExport}),
			), nil, nil
		case "detection-1":
			return propertySequenceValue(
				PropertyValueOf("Extensions", urp.Any{Type: urp.SequenceOf(urp.TypeString), Value: []any{"pdf"}}),
			), nil, nil
		case "node-1":
			switch c.args[0] {
			case "ooName":
				return urp.Any{Type: urp.TypeString, Value: "LibreOffice"}, nil, nil
			case "ooSetupVersionAboutBox":
				return urp.Any{Type: urp.TypeString, Value: "26.8.3.1"}, nil, nil
			}
		}
	}

	return bootstrapHandle(c)
}
