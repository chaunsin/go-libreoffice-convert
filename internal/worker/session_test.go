// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package worker

import (
	"context"
	"errors"
	"fmt"
	"net"
	"testing"

	"github.com/chaunsin/go-libreoffice-convert/internal/uno"
	"github.com/chaunsin/go-libreoffice-convert/internal/unotype"
)

// fakeUnoTransport answers the bootstrap and desktop chains used by
// UnoSession.Probe. It deliberately implements the uno.Transport seam rather
// than opening a socket.
type fakeUnoTransport struct {
	failService string
	closed      bool
}

func (f *fakeUnoTransport) Call(_ context.Context, oid string, _ *unotype.Type, m *unotype.Method, args []any) (any, []any, error) {
	switch m {
	case unotype.MethodQueryInterface:
		want, ok := args[0].(*unotype.Type)
		if !ok {
			return nil, nil, fmt.Errorf("queryInterface argument is %T", args[0])
		}

		if oid == uno.ComponentContextName && want == uno.XInterface {
			return fakeAny(uno.XInterface, "ctx-1"), nil, nil
		}

		if oid == "ctx-1" && want == uno.XComponentContext {
			return fakeAny(uno.XComponentContext, "ctx-1"), nil, nil
		}
		return fakeAny(want, oid), nil, nil
	case uno.GetServiceManager:
		return unotype.Interface{OID: "sm-1", Type: uno.XMultiComponentFactory}, nil, nil
	case uno.CreateInstanceWithContext:
		name, _ := args[0].(string)
		if name == f.failService {
			return nil, nil, errors.New("scripted service failure")
		}
		return unotype.Interface{OID: "desktop-1", Type: uno.XInterface}, nil, nil
	case uno.GetComponents:
		return unotype.Interface{OID: "access-1", Type: uno.XEnumerationAccess}, nil, nil
	case uno.CreateEnumeration:
		return unotype.Interface{OID: "enum-1", Type: uno.XEnumeration}, nil, nil
	case uno.HasMoreElements:
		return false, nil, nil
	default:
		return nil, nil, fmt.Errorf("unexpected call %s", m.Name)
	}
}

func (f *fakeUnoTransport) Release(string, *unotype.Type) error { return nil }

func (f *fakeUnoTransport) Close() error {
	f.closed = true
	return nil
}

func TestUnoURL(t *testing.T) {
	if got := unoURL("127.0.0.1:2002"); got != "uno:socket,host=127.0.0.1,port=2002;urp;StarOffice.ComponentContext" {
		t.Fatalf("unoURL = %q", got)
	}

	if got := unoURL("malformed"); got != "uno:socket,host=malformed,port=0;urp;StarOffice.ComponentContext" {
		t.Fatalf("fallback unoURL = %q", got)
	}
}

func TestNewUnoSessionDialFailure(t *testing.T) {
	if _, err := NewUnoSession(context.Background(), "127.0.0.1:1", discardLogger()); err == nil {
		t.Fatal("NewUnoSession accepted an unreachable endpoint")
	}
}

func TestNewUnoSessionConnHandshakeFailure(t *testing.T) {
	client, server := net.Pipe()
	_ = server.Close()

	if _, err := NewUnoSessionConn(context.Background(), client, discardLogger()); err == nil {
		t.Fatal("NewUnoSessionConn accepted a closed connection")
	}
}

func TestUnoSessionProbeCapabilitiesClose(t *testing.T) {
	tr := &fakeUnoTransport{}
	caps := uno.NewCapabilities(uno.RuntimeInfo{ProductName: "LibreOffice", Version: "26.8"}, nil)
	us := NewUnoSessionWithCapabilities(newTestUnoSession(t, tr), caps)

	if us.Capabilities() != caps {
		t.Fatal("Capabilities did not return the injected snapshot")
	}

	if err := us.Probe(context.Background()); err != nil {
		t.Fatalf("Probe: %v", err)
	}

	if err := us.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	if !tr.closed {
		t.Fatal("Close did not close the transport")
	}
}

func TestUnoSessionRefreshCapabilitiesFailure(t *testing.T) {
	tr := &fakeUnoTransport{failService: "com.sun.star.document.FilterFactory"}
	us := NewUnoSessionWithCapabilities(newTestUnoSession(t, tr), nil)

	if _, err := us.RefreshCapabilities(context.Background()); err == nil {
		t.Fatal("RefreshCapabilities accepted a failed discovery")
	}
}

func TestPoolCapabilitiesWithoutSnapshot(t *testing.T) {
	p, err := New(context.Background(), []string{"127.0.0.1:1"}, WithDial(dialer(&fakeSession{})))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = p.Close() }()

	w, caps := p.Capabilities()
	if w == nil || caps == nil {
		t.Fatalf("Capabilities = %v, %v; want the fake session snapshot", w, caps)
	}
}

func TestNewUnoSessionWithCapabilitiesNilSession(t *testing.T) {
	us := NewUnoSessionWithCapabilities(nil, nil)
	if us.Capabilities() != nil {
		t.Fatal("Capabilities on an empty session returned a snapshot")
	}
}

func TestUnoURLServicePort(t *testing.T) {
	cases := []struct {
		name string
		ep   string
		want string
	}{
		{"numeric", "127.0.0.1:2002", "uno:socket,host=127.0.0.1,port=2002;urp;StarOffice.ComponentContext"},
		{"http service", "127.0.0.1:http", "uno:socket,host=127.0.0.1,port=80;urp;StarOffice.ComponentContext"},
		{"ipv6 https service", "[::1]:https", "uno:socket,host=::1,port=443;urp;StarOffice.ComponentContext"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := unoURL(tc.ep); got != tc.want {
				t.Fatalf("unoURL(%q) = %q, want %q", tc.ep, got, tc.want)
			}
		})
	}
}

func fakeAny(t *unotype.Type, oid string) unotype.Any {
	return unotype.Any{Type: t, Value: unotype.Interface{OID: oid, Type: t}}
}

func newTestUnoSession(t *testing.T, tr *fakeUnoTransport) *uno.Session {
	t.Helper()

	sess, err := uno.NewSessionWithTransport(context.Background(), tr, uno.ComponentContextName, discardLogger())
	if err != nil {
		t.Fatalf("NewSessionWithTransport: %v", err)
	}
	return sess
}
