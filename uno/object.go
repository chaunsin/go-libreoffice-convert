package uno

import (
	"context"
	"errors"
	"fmt"

	"github.com/chaunsin/go-libreoffice-convert/urp"
)

// ErrUnsupportedInterface reports that the remote object does not implement the
// requested interface (queryInterface answered with a void any).
var ErrUnsupportedInterface = errors.New("uno: interface not supported by remote object")

// Object is a reference to a remote UNO object. Each reference owns one remote
// acquire and must be released, which Session.Close does for every reference it
// handed out.
type Object struct {
	session *Session
	oid     string
	iface   *urp.Type
}

// OID returns the remote object identifier.
func (o *Object) OID() string { return o.oid }

// Interface returns the interface this reference was queried for.
func (o *Object) Interface() *urp.Type { return o.iface }

// Call invokes a method on the object.
func (o *Object) Call(ctx context.Context, m *urp.Method, args ...any) (any, []any, error) {
	return o.session.conn.Call(ctx, o.oid, o.iface, m, args)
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
		return nil, err
	}
	return o.session.track(&Object{session: o.session, oid: ref.OID, iface: iface}), nil
}

// Release drops this reference. It is asynchronous: URP release is oneway.
func (o *Object) Release() error {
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
