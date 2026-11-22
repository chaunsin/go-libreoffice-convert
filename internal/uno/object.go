// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package uno

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"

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
	iface   *urp.Type

	released atomic.Bool
}

// OID returns the remote object identifier.
func (o *Object) OID() string { return o.oid }

// Interface returns the interface this reference was queried for.
func (o *Object) Interface() *urp.Type { return o.iface }

// Call invokes a method on the object.
func (o *Object) Call(ctx context.Context, m *urp.Method, args ...any) (any, []any, error) {
	ret, out, err := o.session.conn.Call(ctx, o.oid, o.iface, m, args)
	if err != nil {
		return nil, nil, urp.MarkProtocol(err)
	}
	return ret, out, nil
}

// QueryInterface asks the object for another interface. A void any means the
// object does not support it (XInterface.idl).
func (o *Object) QueryInterface(ctx context.Context, iface *urp.Type) (*Object, error) {
	ret, _, err := o.Call(ctx, urp.MethodQueryInterface, iface)
	if err != nil {
		return nil, err
	}

	ref, err := interfaceResult(ret, iface)
	if err != nil {
		return nil, urp.MarkProtocol(err)
	}
	return o.session.track(&Object{session: o.session, oid: ref.OID, iface: iface}), nil
}

// Release drops this reference exactly once and untracks it from the session.
// It is idempotent and safe to call concurrently with Session.Close: the first
// caller sends the oneway URP release, later callers are no-ops, so the remote
// refcount is never decremented twice.
func (o *Object) Release() error {
	if !o.released.CompareAndSwap(false, true) {
		return nil
	}

	o.session.untrack(o)
	return o.session.conn.Release(o.oid, o.iface)
}

func (o *Object) asValue() urp.Interface {
	return urp.Interface{OID: o.oid, Type: o.iface}
}

// interfaceResult unwraps the any returned by queryInterface. A void any is a
// null reference; any other type than the requested one is a protocol violation.
func interfaceResult(ret any, want *urp.Type) (urp.Interface, error) {
	a, ok := ret.(urp.Any)
	if !ok {
		return urp.Interface{}, fmt.Errorf("uno: queryInterface returned %T, want any", ret)
	}

	if a.Type == nil || a.Type.Class == urp.ClassVoid {
		return urp.Interface{}, ErrUnsupportedInterface
	}

	if a.Type.Name != want.Name {
		return urp.Interface{}, fmt.Errorf("uno: queryInterface returned %s, want %s", a.Type.Name, want.Name)
	}

	ref, ok := a.Value.(urp.Interface)
	if !ok || ref.OID == "" {
		return urp.Interface{}, ErrUnsupportedInterface
	}
	return ref, nil
}
