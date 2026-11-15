package uno

import (
	"context"
	"errors"
	"fmt"

	"github.com/chaunsin/go-libreoffice-convert/urp"
)

// ErrLoadAborted reports that loadComponentFromURL answered with a null
// reference: the office aborted the load without raising an exception. On a
// headless runtime without an InteractionHandler this is how the password
// prompt of an encrypted document surfaces (verified against 26.8.3.1).
var ErrLoadAborted = errors.New("uno: loadComponentFromURL returned no document (load aborted)")

// LoadComponent loads the document at a file:// URL through the desktop's
// XComponentLoader and returns it as an XComponent reference. props carries
// com.sun.star.beans.PropertyValue structs as built by PropertyValueOf. The
// returned object is tracked by the session and released on Session.Close;
// documents must additionally be closed through XCloseable before that.
func (s *Session) LoadComponent(ctx context.Context, url string, props []any) (*Object, error) {
	desktop, err := s.Desktop(ctx)
	if err != nil {
		return nil, err
	}

	ret, _, err := desktop.Call(ctx, LoadComponentFromURL, url, "_blank", int32(0), props)
	if err != nil {
		return nil, fmt.Errorf("uno: loadComponentFromURL %s: %w", url, err)
	}

	ref, ok := ret.(urp.Interface)
	if !ok {
		return nil, fmt.Errorf("uno: loadComponentFromURL returned %T, want an interface", ret)
	}

	if ref.OID == "" {
		return nil, ErrLoadAborted
	}

	return s.track(&Object{session: s, oid: ref.OID, iface: XComponent}), nil
}
