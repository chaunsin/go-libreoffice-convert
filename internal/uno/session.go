// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package uno

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"slices"
	"sync"

	"github.com/chaunsin/go-libreoffice-convert/internal/unotype"
	"github.com/chaunsin/go-libreoffice-convert/internal/urp"
)

// DesktopService is the service specifier for the LibreOffice desktop.
const DesktopService = "com.sun.star.frame.Desktop"

// ComponentContextName is the initial object every LibreOffice acceptor
// resolves (the object part of the UNO URL).
const ComponentContextName = "StarOffice.ComponentContext"

// ErrLoadAborted reports that loadComponentFromURL answered with a null
// reference: the office aborted the load without raising an exception. On a
// headless runtime without an InteractionHandler this is how the password
// prompt of an encrypted document surfaces (verified against 26.8.3.1).
var ErrLoadAborted = errors.New("uno: loadComponentFromURL returned no document (load aborted)")

// Transport is the URP connection surface a session needs. *urp.Conn satisfies
// it; tests substitute a scripted peer.
type Transport interface {
	Call(ctx context.Context, oid string, iface *unotype.Type, m *unotype.Method, args []any) (any, []any, error)
	Release(oid string, iface *unotype.Type) error
	Close() error
}

// exporter is the optional capability of a transport that can host exported
// objects (client objects the peer calls back into). *urp.Conn satisfies it;
// scripted test peers need not. Session.Export/Unexport no-op on peers without
// it, preserving the pre-M6 single-direction behavior.
type exporter interface {
	Export(obj urp.ExportedObject) (string, error)
	Unexport(oid string)
}

// Session is a URP session with a resolved component context. It owns the
// connection and every remote reference obtained through it.
type Session struct {
	conn Transport
	log  *slog.Logger

	mu   sync.Mutex
	refs []*Object

	// serviceCache is connection-scoped: service-name lists are class-static,
	// so the first authoritative answer for a content class is valid for every
	// later document of that class on this connection (C7). Its zero value is
	// usable, so hand-built Session literals need no initialization.
	serviceCache serviceCache

	context *Object
}

// Dial connects to a LibreOffice acceptor described by a UNO URL, negotiates
// URP protocol properties and resolves the initial component context.
func Dial(ctx context.Context, rawURL string, log *slog.Logger) (*Session, error) {
	u, err := ParseURL(rawURL)
	if err != nil {
		return nil, err
	}

	addr, err := u.SocketAddr()
	if err != nil {
		return nil, err
	}

	if log == nil {
		log = slog.Default()
	}

	conn, err := urp.Dial(ctx, addr, NewRegistry())
	if err != nil {
		return nil, err
	}
	return newSession(ctx, conn, u.Object, log)
}

// DialConn negotiates URP over an already-established connection and resolves
// the initial component context. It is the Transport-backed entry point: the
// connection may come from TCP, an SSH tunnel or any custom transport
// (design.md §5.1). Ownership of conn transfers to the Session; on failure
// conn is already closed by the URP layer.
func DialConn(ctx context.Context, conn net.Conn, objectName string, log *slog.Logger) (*Session, error) {
	if log == nil {
		log = slog.Default()
	}

	c, err := urp.DialConn(ctx, conn, NewRegistry())
	if err != nil {
		return nil, err
	}
	return newSession(ctx, c, objectName, log)
}

// NewSessionWithTransport builds a Session over an already-negotiated
// transport. Production code uses Dial or DialConn; this constructor is the
// seam higher-layer tests use to script a peer without a socket.
func NewSessionWithTransport(ctx context.Context, conn Transport, objectName string, log *slog.Logger) (*Session, error) {
	return newSession(ctx, conn, objectName, log)
}

func newSession(ctx context.Context, conn Transport, objectName string, log *slog.Logger) (*Session, error) {
	if log == nil {
		log = slog.Default()
	}

	s := &Session{conn: conn, log: log}

	initial, err := s.resolveInitial(ctx, objectName)
	if err != nil {
		_ = s.Close()
		return nil, err
	}

	s.context, err = initial.QueryInterface(ctx, XComponentContext)
	if err != nil {
		_ = s.Close()
		return nil, fmt.Errorf("uno: initial object %q is not a component context: %w", objectName, err)
	}
	return s, nil
}

// Context returns the remote XComponentContext.
func (s *Session) Context() *Object { return s.context }

// Export registers obj for peer callbacks on this session's connection and
// returns its OID, or an error if the transport cannot export objects. It is
// the capability-layer entry point behind SPEC M6a's reverse channel.
func (s *Session) Export(obj urp.ExportedObject) (string, error) {
	if exp, ok := s.conn.(exporter); ok {
		return exp.Export(obj)
	}
	return "", errors.New("uno: transport does not support exported objects")
}

// Unexport removes a previously exported object. It is a no-op on transports
// without export support, so cleanup is unconditional.
func (s *Session) Unexport(oid string) {
	if exp, ok := s.conn.(exporter); ok {
		exp.Unexport(oid)
	}
}

// RawConn returns the underlying *urp.Conn when the session is backed by a real
// URP connection, else nil. The interaction handler uses it to issue the
// reverse getRequest/getContinuations/select calls and deferred replies.
func (s *Session) RawConn() *urp.Conn {
	c, _ := s.conn.(*urp.Conn)
	return c
}

// ServiceManager returns the remote XMultiComponentFactory.
func (s *Session) ServiceManager(ctx context.Context) (*Object, error) {
	ret, _, err := s.context.Call(ctx, GetServiceManager)
	if err != nil {
		return nil, fmt.Errorf("uno: getServiceManager: %w", err)
	}

	ref, ok := ret.(unotype.Interface)
	if !ok || ref.OID == "" {
		return nil, urp.MarkProtocol(fmt.Errorf("uno: getServiceManager returned %T, want an interface", ret))
	}
	return s.track(&Object{session: s, oid: ref.OID, iface: XMultiComponentFactory}), nil
}

// Service creates a remote service by name and queries it for iface. The
// service-manager and intermediate XInterface references are single-use: both
// are released before returning, so only the requested interface stays tracked.
func (s *Session) Service(ctx context.Context, name string, iface *unotype.Type) (*Object, error) {
	sm, err := s.ServiceManager(ctx)
	if err != nil {
		return nil, err
	}

	defer func() { _ = sm.Release() }()

	ret, _, err := sm.Call(ctx, CreateInstanceWithContext, name, s.context.asValue())
	if err != nil {
		return nil, fmt.Errorf("uno: create %s: %w", name, err)
	}

	ref, ok := ret.(unotype.Interface)
	if !ok || ref.OID == "" {
		return nil, urp.MarkProtocol(fmt.Errorf("uno: create %s returned %T, want an interface", name, ret))
	}

	obj := s.track(&Object{session: s, oid: ref.OID, iface: XInterface})

	defer func() { _ = obj.Release() }()

	return obj.QueryInterface(ctx, iface)
}

// Desktop creates the desktop and returns it as an XComponentLoader, the last
// step of the FR-01 bootstrap chain.
func (s *Session) Desktop(ctx context.Context) (*Object, error) {
	return s.Service(ctx, DesktopService, XComponentLoader)
}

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
func (s *Session) ComponentCount(ctx context.Context, desktop *Object) (int, error) {
	if desktop == nil {
		return 0, errors.New("uno: nil desktop")
	}

	ret, _, err := desktop.Call(ctx, GetComponents)
	if err != nil {
		return 0, fmt.Errorf("uno: desktop getComponents: %w", err)
	}

	ref, ok := ret.(unotype.Interface)
	if !ok || ref.OID == "" {
		return 0, urp.MarkProtocol(fmt.Errorf("uno: getComponents returned %T, want an interface", ret))
	}

	sess := s
	if sess == nil {
		sess = desktop.session
	}

	access := sess.track(&Object{session: sess, oid: ref.OID, iface: XEnumerationAccess})

	defer func() { _ = access.Release() }()

	eret, _, err := access.Call(ctx, CreateEnumeration)
	if err != nil {
		return 0, fmt.Errorf("uno: components createEnumeration: %w", err)
	}

	eref, ok := eret.(unotype.Interface)
	if !ok || eref.OID == "" {
		return 0, urp.MarkProtocol(fmt.Errorf("uno: createEnumeration returned %T, want an interface", eret))
	}

	enum := sess.track(&Object{session: sess, oid: eref.OID, iface: XEnumeration})

	defer func() { _ = enum.Release() }()

	count := 0

	for {
		more, _, err := enum.Call(ctx, HasMoreElements)
		if err != nil {
			return count, fmt.Errorf("uno: enumeration hasMoreElements: %w", err)
		}

		has, ok := more.(bool)
		if !ok {
			return count, urp.MarkProtocol(fmt.Errorf("uno: hasMoreElements returned %T, want bool", more))
		}

		if !has {
			return count, nil
		}

		elem, _, err := enum.Call(ctx, NextElement)
		if err != nil {
			return count, fmt.Errorf("uno: enumeration nextElement: %w", err)
		}

		if a, ok := elem.(unotype.Any); ok {
			elem = a.Value
		}

		if comp, ok := elem.(unotype.Interface); ok && comp.OID != "" {
			iface := comp.Type
			if iface == nil {
				iface = XInterface
			}

			_ = sess.conn.Release(comp.OID, iface)
		}

		count++
	}
}

// Close releases every remote reference and closes the connection.
func (s *Session) Close() error {
	s.resetServiceCache()

	s.mu.Lock()
	refs := s.refs
	s.refs = nil
	s.mu.Unlock()

	for _, ref := range slices.Backward(refs) {
		if err := ref.Release(); err != nil {
			// Cleanup cannot propagate individual release failures; the
			// connection close below is the authoritative result.
			s.log.WarnContext(context.Background(), "uno: release failed", "oid", ref.oid, "interface", ref.iface.Name, "error", err)
		}
	}
	return s.conn.Close()
}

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

	ref, ok := ret.(unotype.Interface)
	if !ok {
		return nil, urp.MarkProtocol(fmt.Errorf("uno: loadComponentFromURL returned %T, want an interface", ret))
	}

	if ref.OID == "" {
		return nil, ErrLoadAborted
	}

	return s.track(&Object{session: s, oid: ref.OID, iface: XComponent}), nil
}

func (s *Session) track(o *Object) *Object {
	s.mu.Lock()
	s.refs = append(s.refs, o)
	s.mu.Unlock()
	return o
}

// untrack removes a released reference so long-lived sessions do not accumulate
// task-local objects. Close snapshots and clears refs under the same lock, so a
// concurrent untrack after Close is a harmless no-op.
func (s *Session) untrack(o *Object) {
	s.mu.Lock()
	defer s.mu.Unlock()

	for i, ref := range s.refs {
		if ref == o {
			s.refs = slices.Delete(s.refs, i, i+1)
			return
		}
	}
}

// resolveInitial reproduces Bridge::getInstance (binaryurp/source/bridge.cxx:846):
// queryInterface on the instance name itself, asking for XInterface. The answer
// must be an XInterface any, not the requested type.
func (s *Session) resolveInitial(ctx context.Context, name string) (*Object, error) {
	ret, _, err := s.conn.Call(ctx, name, XInterface, unotype.MethodQueryInterface, []any{XInterface})
	if err != nil {
		return nil, fmt.Errorf("uno: resolve initial object %q: %w", name, err)
	}

	ref, err := interfaceResult(ret, XInterface)
	if err != nil {
		return nil, urp.MarkProtocol(fmt.Errorf("uno: resolve initial object %q: %w", name, err))
	}
	return s.track(&Object{session: s, oid: ref.OID, iface: XInterface}), nil
}
