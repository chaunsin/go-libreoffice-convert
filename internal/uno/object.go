// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package uno

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"

	"github.com/chaunsin/go-libreoffice-convert/internal/unotype"
	"github.com/chaunsin/go-libreoffice-convert/internal/urp"
)

// ErrUnsupportedInterface reports that the remote object does not implement the
// requested interface (queryInterface answered with a void any).
var ErrUnsupportedInterface = errors.New("uno: interface not supported by remote object")

// Object is a reference to a remote UNO object. Each reference owns one remote
// acquire and must be released exactly once: callers Release task-local
// references when done, and Session.Close releases whatever is still tracked.
type Object struct {
	session *Session
	oid     string
	iface   *unotype.Type

	released atomic.Bool
}

// OID returns the remote object identifier.
func (o *Object) OID() string {
	if o == nil {
		return ""
	}
	return o.oid
}

// Interface returns the interface this reference was queried for.
func (o *Object) Interface() *unotype.Type {
	if o == nil {
		return nil
	}
	return o.iface
}

// Call invokes a method on the object.
func (o *Object) Call(ctx context.Context, m *unotype.Method, args ...any) (any, []any, error) {
	if o == nil || o.session == nil || o.session.conn == nil {
		return nil, nil, errors.New("uno: nil object")
	}

	ret, out, err := o.session.conn.Call(ctx, o.oid, o.iface, m, args)
	if err != nil {
		var remoteErr *urp.RemoteError
		if errors.As(err, &remoteErr) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, nil, err
		}
		return nil, nil, urp.MarkProtocol(err)
	}
	return ret, out, nil
}

// QueryInterface asks the object for another interface. A void any means the
// object does not support it (XInterface.idl).
func (o *Object) QueryInterface(ctx context.Context, iface *unotype.Type) (*Object, error) {
	if o == nil {
		return nil, errors.New("uno: nil object")
	}

	if iface == nil {
		return nil, errors.New("uno: nil interface type")
	}

	ret, _, err := o.Call(ctx, unotype.MethodQueryInterface, iface)
	if err != nil {
		return nil, err
	}

	ref, err := interfaceResult(ret, iface)
	if err != nil {
		return nil, urp.MarkProtocol(err)
	}
	return o.session.track(&Object{session: o.session, oid: ref.OID, iface: iface}), nil
}

// SupportedServiceNames returns the object's XServiceInfo service names. Every
// call performs an authoritative queryInterface + getSupportedServiceNames
// roundtrip; caching is the caller's responsibility (see Session.ServiceNames
// for the connection-scoped cache). The returned slice is freshly allocated,
// so callers may mutate it without affecting later queries.
func (o *Object) SupportedServiceNames(ctx context.Context) ([]string, error) {
	if o == nil {
		return nil, errors.New("uno: nil object")
	}

	si, err := o.QueryInterface(ctx, XServiceInfo)
	if err != nil {
		return nil, fmt.Errorf("uno: query XServiceInfo: %w", err)
	}

	defer func() { _ = si.Release() }()

	ret, _, err := si.Call(ctx, GetSupportedServiceNames)
	if err != nil {
		return nil, fmt.Errorf("uno: getSupportedServiceNames: %w", err)
	}

	names, err := stringsFromSequence(ret)
	if err != nil {
		return nil, urp.MarkProtocol(fmt.Errorf("uno: getSupportedServiceNames: %w", err))
	}
	return names, nil
}

// Release drops this reference exactly once and untracks it from the session.
// It is idempotent and safe to call concurrently with Session.Close: the first
// caller sends the oneway URP release, later callers are no-ops, so the remote
// refcount is never decremented twice.
func (o *Object) Release() error {
	if o == nil {
		return nil
	}

	if !o.released.CompareAndSwap(false, true) {
		return nil
	}

	if o.session == nil {
		return nil
	}

	o.session.untrack(o)

	if o.session.conn == nil {
		return nil
	}
	return o.session.conn.Release(o.oid, o.iface)
}

func (o *Object) asValue() unotype.Interface {
	return unotype.Interface{OID: o.oid, Type: o.iface}
}

// interfaceResult unwraps the any returned by queryInterface. A void any is a
// null reference; any other type than the requested one is a protocol violation.
func interfaceResult(ret any, want *unotype.Type) (unotype.Interface, error) {
	a, ok := ret.(unotype.Any)
	if !ok {
		return unotype.Interface{}, fmt.Errorf("uno: queryInterface returned %T, want any", ret)
	}

	if a.Type == nil || a.Type.Class == unotype.ClassVoid {
		return unotype.Interface{}, ErrUnsupportedInterface
	}

	if a.Type.Name != want.Name {
		return unotype.Interface{}, fmt.Errorf("uno: queryInterface returned %s, want %s", a.Type.Name, want.Name)
	}

	ref, ok := a.Value.(unotype.Interface)
	if !ok || ref.OID == "" {
		return unotype.Interface{}, ErrUnsupportedInterface
	}
	return ref, nil
}
