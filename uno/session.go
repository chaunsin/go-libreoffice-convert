package uno

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"sync"

	"github.com/chaunsin/go-libreoffice-convert/urp"
)

// DesktopService is the service specifier for the LibreOffice desktop.
const DesktopService = "com.sun.star.frame.Desktop"

// transport is the URP connection surface a session needs. *urp.Conn satisfies
// it; tests substitute a scripted peer.
type transport interface {
	Call(ctx context.Context, oid string, iface *urp.Type, m *urp.Method, args []any) (any, []any, error)
	Release(oid string, iface *urp.Type) error
	Close() error
}

// Session is a URP session with a resolved component context. It owns the
// connection and every remote reference obtained through it.
type Session struct {
	conn transport
	log  *slog.Logger

	mu   sync.Mutex
	refs []*Object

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

func newSession(ctx context.Context, conn transport, objectName string, log *slog.Logger) (*Session, error) {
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

// ServiceManager returns the remote XMultiComponentFactory.
func (s *Session) ServiceManager(ctx context.Context) (*Object, error) {
	ret, _, err := s.context.Call(ctx, GetServiceManager)
	if err != nil {
		return nil, fmt.Errorf("uno: getServiceManager: %w", err)
	}

	ref, ok := ret.(urp.Interface)
	if !ok || ref.OID == "" {
		return nil, fmt.Errorf("uno: getServiceManager returned %T, want an interface", ret)
	}
	return s.track(&Object{session: s, oid: ref.OID, iface: XMultiComponentFactory}), nil
}

// Service creates a remote service by name and queries it for iface.
func (s *Session) Service(ctx context.Context, name string, iface *urp.Type) (*Object, error) {
	sm, err := s.ServiceManager(ctx)
	if err != nil {
		return nil, err
	}

	ret, _, err := sm.Call(ctx, CreateInstanceWithContext, name, s.context.asValue())
	if err != nil {
		return nil, fmt.Errorf("uno: create %s: %w", name, err)
	}

	ref, ok := ret.(urp.Interface)
	if !ok || ref.OID == "" {
		return nil, fmt.Errorf("uno: create %s returned %T, want an interface", name, ret)
	}

	obj := s.track(&Object{session: s, oid: ref.OID, iface: XInterface})
	return obj.QueryInterface(ctx, iface)
}

// Desktop creates the desktop and returns it as an XComponentLoader, the last
// step of the FR-01 bootstrap chain.
func (s *Session) Desktop(ctx context.Context) (*Object, error) {
	return s.Service(ctx, DesktopService, XComponentLoader)
}

// Close releases every remote reference and closes the connection.
func (s *Session) Close() error {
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

func (s *Session) track(o *Object) *Object {
	s.mu.Lock()
	s.refs = append(s.refs, o)
	s.mu.Unlock()
	return o
}

// resolveInitial reproduces Bridge::getInstance (binaryurp/source/bridge.cxx:846):
// queryInterface on the instance name itself, asking for XInterface. The answer
// must be an XInterface any, not the requested type.
func (s *Session) resolveInitial(ctx context.Context, name string) (*Object, error) {
	ret, _, err := s.conn.Call(ctx, name, XInterface, urp.MethodQueryInterface, []any{XInterface})
	if err != nil {
		return nil, fmt.Errorf("uno: resolve initial object %q: %w", name, err)
	}

	ref, err := interfaceResult(ret, XInterface)
	if err != nil {
		return nil, fmt.Errorf("uno: resolve initial object %q: %w", name, err)
	}
	return s.track(&Object{session: s, oid: ref.OID, iface: XInterface}), nil
}
