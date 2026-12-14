// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package uno

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/chaunsin/go-libreoffice-convert/internal/unotype"
	"github.com/chaunsin/go-libreoffice-convert/internal/urp"
)

const initialObjectName = "StarOffice.ComponentContext"

type fakeCall struct {
	oid    string
	iface  *unotype.Type
	method *unotype.Method
	args   []any
}

// fakeTransport is a scripted URP peer. It records every call so tests can
// assert the exact bootstrap sequence, including the OID and interface each
// request was sent with.
type fakeTransport struct {
	handle func(fakeCall) (any, []any, error)

	mu         sync.Mutex
	calls      []fakeCall
	released   []fakeCall
	closed     int
	closeErr   error
	releaseErr error
}

func (f *fakeTransport) Call(_ context.Context, oid string, iface *unotype.Type, m *unotype.Method, args []any) (any, []any, error) {
	c := fakeCall{oid: oid, iface: iface, method: m, args: args}

	f.mu.Lock()
	f.calls = append(f.calls, c)
	f.mu.Unlock()

	return f.handle(c)
}

func (f *fakeTransport) Release(oid string, iface *unotype.Type) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.released = append(f.released, fakeCall{oid: oid, iface: iface})

	return f.releaseErr
}

func (f *fakeTransport) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.closed++

	return f.closeErr
}

func (f *fakeTransport) recorded() []fakeCall {
	f.mu.Lock()
	defer f.mu.Unlock()

	return append([]fakeCall(nil), f.calls...)
}

func TestSessionBootstrap(t *testing.T) {
	f := newFakeTransport()

	s := testSession(t, f)
	defer func() { _ = s.Close() }()

	if s.Context().OID() != "ctx-1" || s.Context().Interface() != XComponentContext {
		t.Fatalf("context = %s / %s", s.Context().OID(), s.Context().Interface().Name)
	}

	calls := f.recorded()
	if len(calls) != 2 {
		t.Fatalf("bootstrap made %d calls, want 2: %+v", len(calls), calls)
	}
	// Bridge::getInstance queries the instance name itself for XInterface.
	first := calls[0]
	if first.oid != initialObjectName || first.iface != XInterface || first.method != unotype.MethodQueryInterface {
		t.Fatalf("first call = %+v", first)
	}

	if len(first.args) != 1 || first.args[0] != XInterface {
		t.Fatalf("first args = %v, want [XInterface]", first.args)
	}

	second := calls[1]
	if second.oid != "ctx-1" || second.method != unotype.MethodQueryInterface || second.args[0] != XComponentContext {
		t.Fatalf("second call = %+v", second)
	}
}

func TestSessionDesktopChain(t *testing.T) {
	f := newFakeTransport()

	s := testSession(t, f)
	defer func() { _ = s.Close() }()

	desktop, err := s.Desktop(context.Background())
	if err != nil {
		t.Fatalf("Desktop: %v", err)
	}

	if desktop.OID() != "desktop-1" || desktop.Interface() != XComponentLoader {
		t.Fatalf("desktop = %s / %s", desktop.OID(), desktop.Interface().Name)
	}

	calls := f.recorded()
	if len(calls) != 5 {
		t.Fatalf("chain made %d calls, want 5", len(calls))
	}

	sm := calls[2]
	if sm.oid != "ctx-1" || sm.iface != XComponentContext || sm.method != GetServiceManager {
		t.Fatalf("getServiceManager call = %+v", sm)
	}

	create := calls[3]
	if create.oid != "sm-1" || create.iface != XMultiComponentFactory || create.method != CreateInstanceWithContext {
		t.Fatalf("createInstance call = %+v", create)
	}

	if len(create.args) != 2 || create.args[0] != DesktopService {
		t.Fatalf("create args = %v", create.args)
	}
	// The context must be passed as the interface it was queried for.
	ctxArg, ok := create.args[1].(unotype.Interface)
	if !ok || ctxArg.OID != "ctx-1" || ctxArg.Type != XComponentContext {
		t.Fatalf("context argument = %v", create.args[1])
	}

	query := calls[4]
	if query.oid != "desktop-1" || query.iface != XInterface || query.args[0] != XComponentLoader {
		t.Fatalf("queryInterface call = %+v", query)
	}
}

func TestSessionCloseReleasesInReverseOrder(t *testing.T) {
	f := newFakeTransport()

	s := testSession(t, f)
	if _, err := s.Desktop(context.Background()); err != nil {
		t.Fatalf("Desktop: %v", err)
	}

	// Service releases its single-use references eagerly: the intermediate
	// XInterface instance first (LIFO defer), then the service manager. Only
	// the requested XComponentLoader stays tracked for Close.
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	want := []fakeCall{
		{oid: "desktop-1", iface: XInterface},
		{oid: "sm-1", iface: XMultiComponentFactory},
		{oid: "desktop-1", iface: XComponentLoader},
		{oid: "ctx-1", iface: XComponentContext},
		{oid: "ctx-1", iface: XInterface},
	}
	if len(f.released) != len(want) {
		t.Fatalf("released %d references, want %d: %+v", len(f.released), len(want), f.released)
	}

	for i, w := range want {
		if f.released[i].oid != w.oid || f.released[i].iface != w.iface {
			t.Errorf("release %d = %s/%s, want %s/%s",
				i, f.released[i].oid, f.released[i].iface.Name, w.oid, w.iface.Name)
		}
	}

	if f.closed != 1 {
		t.Fatalf("connection closed %d times, want 1", f.closed)
	}
	// A second Close must not release anything again.
	if err := s.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}

	if len(f.released) != len(want) {
		t.Fatalf("second Close released more references: %+v", f.released)
	}
}

func TestSessionCloseLogsReleaseFailure(t *testing.T) {
	var buf bytes.Buffer

	f := newFakeTransport()
	f.closeErr = errors.New("socket gone")

	s, err := NewSessionWithTransport(context.Background(), f, initialObjectName, slog.New(slog.NewTextHandler(&buf, nil)))
	if err != nil {
		t.Fatalf("NewSessionWithTransport: %v", err)
	}

	f.releaseErr = errors.New("release failed")

	if err := s.Close(); !errors.Is(err, f.closeErr) {
		t.Fatalf("Close error = %v, want the connection error", err)
	}

	if !strings.Contains(buf.String(), "release failed") {
		t.Fatalf("release failure was not logged: %s", buf.String())
	}
}

func TestSessionBootstrapRejectsNullInitialObject(t *testing.T) {
	f := newFakeTransport()
	f.handle = func(fakeCall) (any, []any, error) {
		return unotype.Any{Type: unotype.TypeVoid}, nil, nil
	}

	_, err := NewSessionWithTransport(context.Background(), f, initialObjectName, discardLogger())
	if !errors.Is(err, ErrUnsupportedInterface) {
		t.Fatalf("error = %v, want ErrUnsupportedInterface", err)
	}

	if f.closed != 1 {
		t.Fatalf("connection closed %d times, want 1", f.closed)
	}
}

func TestSessionBootstrapRejectsWrongInitialType(t *testing.T) {
	f := newFakeTransport()
	f.handle = func(fakeCall) (any, []any, error) {
		return anyOf(XComponentContext, "ctx-1"), nil, nil
	}

	_, err := NewSessionWithTransport(context.Background(), f, initialObjectName, discardLogger())
	if err == nil || !strings.Contains(err.Error(), XInterface.Name) {
		t.Fatalf("error = %v, want a type mismatch mentioning XInterface", err)
	}

	if f.closed != 1 {
		t.Fatalf("connection closed %d times, want 1", f.closed)
	}
}

func TestSessionBootstrapPropagatesCallError(t *testing.T) {
	boom := errors.New("connection reset")
	f := newFakeTransport()
	f.handle = func(fakeCall) (any, []any, error) { return nil, nil, boom }

	_, err := NewSessionWithTransport(context.Background(), f, initialObjectName, discardLogger())
	if !errors.Is(err, boom) {
		t.Fatalf("error = %v, want %v", err, boom)
	}

	if f.closed != 1 {
		t.Fatalf("connection closed %d times, want 1", f.closed)
	}
}

func TestSessionContextNotAComponentContext(t *testing.T) {
	f := newFakeTransport()
	f.handle = func(c fakeCall) (any, []any, error) {
		if c.oid == initialObjectName {
			return anyOf(XInterface, "ctx-1"), nil, nil
		}

		return unotype.Any{Type: unotype.TypeVoid}, nil, nil
	}

	_, err := NewSessionWithTransport(context.Background(), f, initialObjectName, discardLogger())
	if !errors.Is(err, ErrUnsupportedInterface) {
		t.Fatalf("error = %v, want ErrUnsupportedInterface", err)
	}

	if !strings.Contains(err.Error(), "not a component context") {
		t.Fatalf("error = %v, want context wording", err)
	}
}

func TestQueryInterfaceUnsupportedDoesNotTrack(t *testing.T) {
	f := newFakeTransport()

	s := testSession(t, f)
	defer func() { _ = s.Close() }()

	f.handle = func(c fakeCall) (any, []any, error) {
		if c.method == unotype.MethodQueryInterface && c.oid == "ctx-1" {
			return unotype.Any{Type: unotype.TypeVoid}, nil, nil
		}

		return bootstrapHandle(c)
	}

	if _, err := s.Context().QueryInterface(context.Background(), XComponentLoader); !errors.Is(err, ErrUnsupportedInterface) {
		t.Fatalf("error = %v, want ErrUnsupportedInterface", err)
	}

	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	// Only the two bootstrap references were tracked.
	if len(f.released) != 2 {
		t.Fatalf("released %d references, want 2: %+v", len(f.released), f.released)
	}
}

func TestServiceManagerRejectsNullReference(t *testing.T) {
	f := newFakeTransport()

	s := testSession(t, f)
	defer func() { _ = s.Close() }()

	f.handle = func(c fakeCall) (any, []any, error) {
		if c.method == GetServiceManager {
			return unotype.Interface{Type: XMultiComponentFactory}, nil, nil
		}

		return bootstrapHandle(c)
	}

	if _, err := s.ServiceManager(context.Background()); err == nil {
		t.Fatal("ServiceManager accepted a null reference")
	}
}

func TestDesktopRejectsNullComponent(t *testing.T) {
	f := newFakeTransport()

	s := testSession(t, f)
	defer func() { _ = s.Close() }()

	f.handle = func(c fakeCall) (any, []any, error) {
		if c.method == CreateInstanceWithContext {
			return unotype.Interface{Type: XInterface}, nil, nil
		}

		return bootstrapHandle(c)
	}

	if _, err := s.Desktop(context.Background()); err == nil {
		t.Fatal("Desktop accepted a null component")
	}
}

func TestDesktopPropagatesRemoteException(t *testing.T) {
	f := newFakeTransport()

	s := testSession(t, f)
	defer func() { _ = s.Close() }()

	remote := &urp.RemoteError{Type: Exception, Message: "no such service"}
	f.handle = func(c fakeCall) (any, []any, error) {
		if c.method == CreateInstanceWithContext {
			return nil, nil, remote
		}

		return bootstrapHandle(c)
	}

	_, err := s.Desktop(context.Background())

	var got *urp.RemoteError
	if !errors.As(err, &got) || got.Message != "no such service" {
		t.Fatalf("error = %v, want the remote exception", err)
	}

	if !strings.Contains(err.Error(), DesktopService) {
		t.Fatalf("error = %v, want the service name", err)
	}
}

func TestObjectCallForwardsArguments(t *testing.T) {
	f := newFakeTransport()

	s := testSession(t, f)
	defer func() { _ = s.Close() }()

	f.handle = func(c fakeCall) (any, []any, error) {
		if c.method == GetValueByName {
			if len(c.args) != 1 || c.args[0] != "/singletons" {
				return nil, nil, fmt.Errorf("args = %v", c.args)
			}

			return unotype.Any{Type: unotype.TypeString, Value: "ok"}, []any{int32(7)}, nil
		}

		return bootstrapHandle(c)
	}

	ret, out, err := s.Context().Call(context.Background(), GetValueByName, "/singletons")
	if err != nil {
		t.Fatalf("Call: %v", err)
	}

	if a, ok := ret.(unotype.Any); !ok || a.Value != "ok" {
		t.Fatalf("return = %v", ret)
	}

	if len(out) != 1 || out[0] != int32(7) {
		t.Fatalf("out = %v", out)
	}

	last := f.recorded()[len(f.recorded())-1]
	if last.oid != "ctx-1" || last.iface != XComponentContext {
		t.Fatalf("call routed to %s/%s", last.oid, last.iface.Name)
	}
}

func TestDialRejectsUnsupportedURL(t *testing.T) {
	for _, raw := range []string{
		"not a uno url",
		"uno:pipe,name=lo;urp;StarOffice.ComponentContext",
		"uno:socket,host=127.0.0.1,port=2002;iiop;StarOffice.ComponentContext",
	} {
		if _, err := Dial(context.Background(), raw, discardLogger()); err == nil {
			t.Errorf("Dial(%q) accepted, want error", raw)
		}
	}
}

func TestDialHonoursContextCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := Dial(ctx, "uno:socket,host=127.0.0.1,port=2002;urp;StarOffice.ComponentContext", nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want context.Canceled", err)
	}
}

type noopExportedObject struct{}

func (noopExportedObject) Handle(call *urp.IncomingCall) (*urp.Reply, error) {
	return &urp.Reply{TID: call.TID, Method: call.Method}, nil
}

func TestSessionExportUnsupportedTransport(t *testing.T) {
	ft := &fakeTransport{handle: func(fakeCall) (any, []any, error) { return nil, nil, nil }}
	s := &Session{conn: ft}

	if s.RawConn() != nil {
		t.Fatal("a scripted transport must not expose a raw *urp.Conn")
	}

	if _, err := s.Export(noopExportedObject{}); err == nil {
		t.Fatal("Export on a non-exporting transport must fail")
	}

	s.Unexport("ignored") // cleanup must be a no-op, never panic
}

func TestSessionExportOverRealConn(t *testing.T) {
	client, server := net.Pipe()
	defer func() { _ = server.Close() }()

	c := urp.NewConn(client, urp.NewRegistry())
	defer func() { _ = c.Close() }()

	s := &Session{conn: c}
	if s.RawConn() != c {
		t.Fatal("RawConn did not return the underlying connection")
	}

	oid, err := s.Export(noopExportedObject{})
	if err != nil {
		t.Fatalf("Export: %v", err)
	}

	if oid == "" {
		t.Fatal("empty exported OID")
	}

	s.Unexport(oid)
}

// TestReleaseUntracksAndIsIdempotent verifies M1: Release removes the reference
// from the session and a second Release sends nothing, so the remote refcount is
// never decremented twice.
func TestReleaseUntracksAndIsIdempotent(t *testing.T) {
	f := newFakeTransport()

	s := testSession(t, f)
	defer func() { _ = s.Close() }()

	obj, err := s.Context().QueryInterface(context.Background(), XComponentLoader)
	if err != nil {
		t.Fatalf("QueryInterface: %v", err)
	}

	before := trackedCount(s)

	if err := obj.Release(); err != nil {
		t.Fatalf("Release: %v", err)
	}

	if got := trackedCount(s); got != before-1 {
		t.Fatalf("refs = %d after Release, want %d", got, before-1)
	}

	releasesAfterFirst := len(f.released)

	if err := obj.Release(); err != nil {
		t.Fatalf("second Release: %v", err)
	}

	if len(f.released) != releasesAfterFirst {
		t.Fatalf("second Release sent more URP releases: %+v", f.released)
	}
}

// TestLoadComponentRefsBounded verifies M1 across repeated conversions: the
// bootstrap chain and the document reference are released per task, so a
// long-lived session keeps only its session-lifetime context references.
func TestLoadComponentRefsBounded(t *testing.T) {
	f := newFakeTransport()
	f.handle = func(c fakeCall) (any, []any, error) {
		if c.method == LoadComponentFromURL {
			return unotype.Interface{OID: "doc-1", Type: XComponent}, nil, nil
		}

		return bootstrapHandle(c)
	}

	s := testSession(t, f)
	defer func() { _ = s.Close() }()

	base := trackedCount(s)

	const cycles = 5

	for range cycles {
		doc, err := s.LoadComponent(context.Background(), "file:///x.docx", nil)
		if err != nil {
			t.Fatalf("LoadComponent: %v", err)
		}

		if err := doc.Release(); err != nil {
			t.Fatalf("doc Release: %v", err)
		}

		if err := doc.Release(); err != nil {
			t.Fatalf("idempotent doc Release: %v", err)
		}

		if got := trackedCount(s); got != base {
			t.Fatalf("refs = %d after cycle, want %d (leak)", got, base)
		}
	}

	// Each cycle releases four references: intermediate XInterface, service
	// manager, desktop XComponentLoader and the document. The idempotent second
	// doc Release adds nothing.
	if want := cycles * 4; len(f.released) != want {
		t.Fatalf("released %d references after %d cycles, want %d: %+v", len(f.released), cycles, want, f.released)
	}

	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// Close releases only the session-lifetime context references that remain.
	if want := cycles*4 + base; len(f.released) != want {
		t.Fatalf("released %d references after Close, want %d: %+v", len(f.released), want, f.released)
	}
}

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

	count, err := s.ComponentCount(context.Background(), desktop)
	if err != nil || count != 2 {
		t.Fatalf("s.ComponentCount = %d, %v; want 2, nil", count, err)
	}

	if _, err := s.ComponentCount(context.Background(), nil); err == nil {
		t.Fatal("ComponentCount accepted nil desktop")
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

			if _, err := s.ComponentCount(context.Background(), desktop); err == nil {
				t.Fatal("s.ComponentCount accepted a malformed reply")
			}
		})
	}
}

func TestNewSessionWithTransport(t *testing.T) {
	tr := newFakeTransport()

	// Pass nil logger to verify defensive fallback to slog.Default()
	s, err := NewSessionWithTransport(context.Background(), tr, initialObjectName, nil)
	if err != nil {
		t.Fatalf("NewSessionWithTransport: %v", err)
	}
	defer func() { _ = s.Close() }()

	if s.Context() == nil || s.Context().OID() != "ctx-1" {
		t.Fatalf("context = %+v", s.Context())
	}

	if s.log == nil {
		t.Fatal("session log is nil, want non-nil slog.Logger")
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

func TestComponentCountProtocolErrorsAndElementRelease(t *testing.T) {
	t.Run("protocol errors on malformed replies", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			method *unotype.Method
			reply  any
		}{
			{"getComponents non-interface", GetComponents, "not-an-iface"},
			{"createEnumeration non-interface", CreateEnumeration, "not-an-iface"},
			{"hasMoreElements non-bool", HasMoreElements, "not-a-bool"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				tr := newFakeTransport()
				base := desktopHandle(1)
				tr.handle = func(c fakeCall) (any, []any, error) {
					if c.method == tc.method {
						return tc.reply, nil, nil
					}
					return base(c)
				}

				s := testSession(t, tr)
				defer func() { _ = s.Close() }()

				desktop, err := s.DesktopAccess(context.Background())
				if err != nil {
					t.Fatalf("DesktopAccess: %v", err)
				}
				defer func() { _ = desktop.Release() }()

				_, err = s.ComponentCount(context.Background(), desktop)
				if !errors.Is(err, urp.ErrProtocol) {
					t.Fatalf("err = %v, want urp.ErrProtocol", err)
				}
			})
		}
	})

	t.Run("releases enumerated component references", func(t *testing.T) {
		tr := newFakeTransport()
		step := 0
		base := desktopHandle(2)
		tr.handle = func(c fakeCall) (any, []any, error) {
			if c.method == NextElement {
				step++
				if step == 1 {
					return unotype.Any{
						Type:  XComponent,
						Value: unotype.Interface{OID: "comp-any", Type: XComponent},
					}, nil, nil
				}
				return unotype.Interface{OID: "comp-nil-type", Type: nil}, nil, nil
			}
			return base(c)
		}

		s := testSession(t, tr)
		defer func() { _ = s.Close() }()

		desktop, err := s.DesktopAccess(context.Background())
		if err != nil {
			t.Fatalf("DesktopAccess: %v", err)
		}
		defer func() { _ = desktop.Release() }()

		count, err := s.ComponentCount(context.Background(), desktop)
		if err != nil || count != 2 {
			t.Fatalf("ComponentCount = (%d, %v), want (2, nil)", count, err)
		}

		if !slices.ContainsFunc(tr.released, func(c fakeCall) bool { return c.oid == "comp-any" && c.iface == XComponent }) {
			t.Fatalf("comp-any was not released: %+v", tr.released)
		}

		if !slices.ContainsFunc(tr.released, func(c fakeCall) bool { return c.oid == "comp-nil-type" && c.iface == XInterface }) {
			t.Fatalf("comp-nil-type was not released with XInterface fallback: %+v", tr.released)
		}
	})
}

func TestResolveInitialProtocolErrorPreservesCause(t *testing.T) {
	tr := newFakeTransport()
	tr.handle = func(c fakeCall) (any, []any, error) {
		// Void any causes interfaceResult to return ErrUnsupportedInterface.
		return unotype.Any{Type: unotype.TypeVoid}, nil, nil
	}

	_, err := NewSessionWithTransport(context.Background(), tr, initialObjectName, discardLogger())
	if !errors.Is(err, urp.ErrProtocol) {
		t.Fatalf("err = %v, want urp.ErrProtocol", err)
	}

	if !errors.Is(err, ErrUnsupportedInterface) {
		t.Fatalf("err = %v, want preserved ErrUnsupportedInterface cause", err)
	}
}

func trackedCount(s *Session) int {
	s.mu.Lock()
	defer s.mu.Unlock()

	return len(s.refs)
}

func newFakeTransport() *fakeTransport {
	return &fakeTransport{handle: bootstrapHandle}
}

func discardLogger() *slog.Logger {
	return slog.New(slog.DiscardHandler)
}

func testSession(t *testing.T, f *fakeTransport) *Session {
	t.Helper()

	s, err := NewSessionWithTransport(context.Background(), f, initialObjectName, discardLogger())
	if err != nil {
		t.Fatalf("NewSessionWithTransport: %v", err)
	}

	return s
}

func anyOf(t *unotype.Type, oid string) unotype.Any {
	return unotype.Any{Type: t, Value: unotype.Interface{OID: oid, Type: t}}
}

// bootstrapHandle answers the FR-01 chain: resolve the instance name, query
// XComponentContext, getServiceManager, createInstanceWithContext(Desktop),
// query XComponentLoader.
func bootstrapHandle(c fakeCall) (any, []any, error) {
	switch {
	case c.method == unotype.MethodQueryInterface && c.oid == initialObjectName:
		return anyOf(XInterface, "ctx-1"), nil, nil
	case c.method == unotype.MethodQueryInterface:
		ty, ok := c.args[0].(*unotype.Type)
		if !ok {
			return nil, nil, fmt.Errorf("queryInterface argument is %T, want *unotype.Type", c.args[0])
		}

		return anyOf(ty, c.oid), nil, nil
	case c.method == GetServiceManager:
		return unotype.Interface{OID: "sm-1", Type: XMultiComponentFactory}, nil, nil
	case c.method == CreateInstanceWithContext:
		return unotype.Interface{OID: "desktop-1", Type: XInterface}, nil, nil
	}

	return nil, nil, fmt.Errorf("unexpected call on %q: %s", c.oid, c.method.Name)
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
