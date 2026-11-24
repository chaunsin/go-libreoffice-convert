// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package uno

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chaunsin/go-libreoffice-convert/internal/unotype"
	"github.com/chaunsin/go-libreoffice-convert/internal/urp"
)

// endpointEnv names the environment variable that enables the M0 integration
// test. It accepts a full UNO URL or a bare host:port.
const endpointEnv = "LO_TEST_ENDPOINT"

// TestM0RealLibreOffice is the automatable part of AC-001 (milestone M0): the
// full FR-01 session bootstrap against a real LibreOffice, one no-argument UNO
// call, and a clean close.
//
// It is skipped unless LO_TEST_ENDPOINT is set. The SDK never starts LibreOffice
// (AGENTS.md H3); a human or test script must launch it first, for example:
//
//	soffice --headless --norestore --nodefault --nofirststartwizard \
//	  '-env:UserInstallation=file:///tmp/lo-go-sdk-m0-profile' \
//	  '--accept=socket,host=127.0.0.1,port=2002;urp;StarOffice.ComponentContext'
//
// Passing this test is NOT sufficient to pass M0. AC-001 also requires the
// returned value to match the official SDK client on the same runtime, and the
// conclusion to be written into the M0 report. The call result is logged here so
// that comparison can be made and recorded.
func TestM0RealLibreOffice(t *testing.T) {
	raw := os.Getenv(endpointEnv)
	if raw == "" {
		t.Skipf("%s not set; M0 needs a real LibreOffice runtime", endpointEnv)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	s, err := Dial(ctx, unoURL(t, raw), discardLogger())
	if err != nil {
		t.Fatalf("Dial(%q): %v", raw, err)
	}

	t.Cleanup(func() { _ = s.Close() })

	t.Logf("session established: context OID %s", s.Context().OID())

	desktop, err := s.Desktop(ctx)
	if err != nil {
		t.Fatalf("bootstrap to XComponentLoader: %v", err)
	}

	t.Logf("desktop OID %s as %s", desktop.OID(), desktop.Interface().Name)

	sm, err := s.ServiceManager(ctx)
	if err != nil {
		t.Fatalf("getServiceManager: %v", err)
	}

	// A no-argument call with a directly comparable return value.
	ret, out, err := sm.Call(ctx, GetAvailableServiceNames)
	if err != nil {
		t.Fatalf("getAvailableServiceNames: %v", err)
	}

	if len(out) != 0 {
		t.Fatalf("getAvailableServiceNames returned %d out parameters, want 0", len(out))
	}

	names, ok := ret.([]any)
	if !ok {
		t.Fatalf("getAvailableServiceNames returned %T, want a sequence of string", ret)
	}

	if len(names) == 0 {
		t.Fatal("getAvailableServiceNames returned an empty sequence")
	}

	list := make([]string, 0, len(names))

	for _, n := range names {
		str, ok := n.(string)
		if !ok {
			t.Fatalf("service name is %T, want string", n)
		}

		list = append(list, str)
	}

	if !slices.Contains(list, DesktopService) {
		t.Fatalf("service list of %d entries does not contain %s", len(list), DesktopService)
	}

	// AC-001 requires this return value to match the official SDK client on the
	// same runtime. The digest makes the comparison exact and order-independent.
	sort.Strings(list)
	digest := sha256.Sum256([]byte(strings.Join(list, "\n")))

	t.Logf("getAvailableServiceNames: %d services, sha256(sorted, newline-joined)=%x", len(list), digest)

	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	if _, _, err := s.Context().Call(ctx, GetServiceManager); !errors.Is(err, urp.ErrClosed) {
		t.Fatalf("call after Close = %v, want urp.ErrClosed", err)
	}
}

// unoURL accepts either a full UNO URL or a bare host:port.
func unoURL(t *testing.T, endpoint string) string { //nolint:funcorder // M6 helpers are grouped by protocol stage / test subject
	t.Helper()

	if strings.HasPrefix(strings.ToLower(endpoint), "uno:") {
		return endpoint
	}

	host, port, err := net.SplitHostPort(endpoint)
	if err != nil {
		t.Fatalf("%s = %q: want a UNO URL or host:port: %v", endpointEnv, endpoint, err)
	}

	return "uno:socket,host=" + host + ",port=" + port + ";urp;" + initialObjectName
}

// spikeHandler is a minimal exported XInteractionHandler. It records handle()
// calls; Handle never calls Conn.Call (SPEC R1 forbids re-entrant calls on the
// dispatcher). The test issues getRequest/getContinuations directly.
type spikeHandler struct {
	mu       sync.Mutex
	requests []unotype.Interface
	called   chan struct{}
}

func newSpikeHandler() *spikeHandler { //nolint:funcorder // test helpers are grouped by test subject
	return &spikeHandler{called: make(chan struct{}, 8)}
}

func (h *spikeHandler) Handle(call *urp.IncomingCall) (*urp.Reply, error) {
	reply := &urp.Reply{TID: call.TID, Method: call.Method}
	if call.Method == Handle && len(call.Args) == 1 {
		req, _ := call.Args[0].(unotype.Interface)

		h.mu.Lock()
		h.requests = append(h.requests, req)
		h.mu.Unlock()

		select {
		case h.called <- struct{}{}:
		default:
		}
	}
	return reply, nil
}

func (h *spikeHandler) snapshot() []unotype.Interface {
	h.mu.Lock()
	defer h.mu.Unlock()

	return append([]unotype.Interface(nil), h.requests...)
}

func spikePort(t *testing.T, endpoint string) string { //nolint:funcorder // test helpers are grouped by test subject
	t.Helper()

	_, port, err := net.SplitHostPort(endpoint)
	if err != nil {
		t.Fatalf("bad LO_TEST_ENDPOINT %q: %v", endpoint, err)
	}

	if _, err := strconv.Atoi(port); err != nil {
		t.Fatalf("bad port %q: %v", port, err)
	}
	return port
}

// spikeEncryptedODT builds a password-protected ODF text document with a
// throwaway session, mirroring engine's fixture helper (26.8.3.1 verified).
func spikeEncryptedODT(t *testing.T, endpoint, path, password string) { //nolint:funcorder // test helpers are grouped by test subject
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	s, err := Dial(ctx, fmt.Sprintf("uno:socket,host=127.0.0.1,port=%s;urp;StarOffice.ComponentContext", spikePort(t, endpoint)), discardLogger())
	if err != nil {
		t.Fatalf("spike fixture Dial: %v", err)
	}
	defer func() { _ = s.Close() }()

	desktop, err := s.Desktop(ctx)
	if err != nil {
		t.Fatalf("spike fixture Desktop: %v", err)
	}
	defer func() { _ = desktop.Release() }()

	ret := call(t, ctx, desktop, LoadComponentFromURL, "private:factory/swriter", "_blank", int32(0),
		[]any{PropertyValueOf("Hidden", unotype.Any{Type: unotype.TypeBoolean, Value: true})})

	ref, ok := ret.(unotype.Interface)
	if !ok || ref.OID == "" {
		t.Fatalf("spike fixture create doc: %T", ret)
	}

	doc := &Object{session: s, oid: ref.OID, iface: XComponent}
	defer func() { _ = doc.Release() }()

	storable, err := doc.QueryInterface(ctx, XStorable)
	if err != nil {
		t.Fatalf("spike fixture XStorable: %v", err)
	}
	defer func() { _ = storable.Release() }()

	dstURL, err := FileURL(path)
	if err != nil {
		t.Fatalf("spike fixture FileURL: %v", err)
	}

	call(t, ctx, storable, StoreToURL, dstURL, []any{
		PropertyValueOf("FilterName", unotype.Any{Type: unotype.TypeString, Value: "writer8"}),
		PropertyValueOf("Overwrite", unotype.Any{Type: unotype.TypeBoolean, Value: true}),
		PropertyValueOf("Password", unotype.Any{Type: unotype.TypeString, Value: password}),
	})

	if _, err := os.Stat(path); err != nil {
		t.Fatalf("spike fixture missing: %v", err)
	}
}

// TestSpikeInteractionCallback loads an encrypted ODT with an exported
// InteractionHandler. It asserts LO raises a handle() callback (instead of the
// null-reference/IllegalArgumentException seen without a handler), and logs the
// request exception type and continuation list decoded from the real wire.
func TestSpikeInteractionCallback(t *testing.T) {
	endpoint := os.Getenv("LO_TEST_ENDPOINT")
	if endpoint == "" {
		t.Skip("LO_TEST_ENDPOINT not set; W0 spike needs a real LibreOffice")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	// Dial at the urp level so we can Export, then wrap the same connection in
	// a Session to drive the bootstrap and load.
	conn, err := urp.Dial(ctx, "127.0.0.1:"+spikePort(t, endpoint), NewRegistry())
	if err != nil {
		t.Fatalf("urp.Dial: %v", err)
	}
	defer func() { _ = conn.Close() }()

	sess, err := newSession(ctx, conn, ComponentContextName, discardLogger())
	if err != nil {
		t.Fatalf("newSession: %v", err)
	}
	defer func() { _ = sess.Close() }()

	fixture := filepath.Join(t.TempDir(), "spike-encrypted.odt")
	spikeEncryptedODT(t, endpoint, fixture, "spike-secret")

	handler := newSpikeHandler()

	oid, err := sess.Export(handler)
	if err != nil {
		t.Fatalf("Export handler: %v", err)
	}
	defer sess.Unexport(oid)

	handlerRef := unotype.Interface{OID: oid, Type: XInteractionHandler}
	props := []any{
		PropertyValueOf("Hidden", unotype.Any{Type: unotype.TypeBoolean, Value: true}),
		PropertyValueOf("InteractionHandler", unotype.Any{Type: XInteractionHandler, Value: handlerRef}),
	}

	srcURL, err := FileURL(fixture)
	if err != nil {
		t.Fatalf("FileURL: %v", err)
	}

	// Load in a goroutine: with a handler and no continuation selected, LO may
	// block. We only need to observe the callback.
	loadDone := make(chan error, 1)

	go func() {
		_, loadErr := sess.LoadComponent(ctx, srcURL, props)
		loadDone <- loadErr
	}()

	select {
	case <-handler.called:
		t.Log("W0 SPIKE: LibreOffice called back into the exported XInteractionHandler")
	case loadErr := <-loadDone:
		t.Fatalf("load returned before any callback: %v", loadErr)
	case <-ctx.Done():
		t.Fatal("timed out waiting for interaction callback")
	}

	reqs := handler.snapshot()
	if len(reqs) == 0 || reqs[0].OID == "" {
		t.Fatal("handle() carried no XInteractionRequest reference")
	}

	t.Logf("W0 SPIKE: XInteractionRequest OID=%s Type=%s", reqs[0].OID, reqs[0].Type.Name)

	ret, _, err := conn.Call(ctx, reqs[0].OID, reqs[0].Type, GetRequest, nil)
	if err != nil {
		t.Fatalf("getRequest: %v", err)
	}

	if anyVal, ok := ret.(unotype.Any); ok {
		name := "<nil>"
		if anyVal.Type != nil {
			name = anyVal.Type.Name
		}

		t.Logf("W0 SPIKE: getRequest -> any type=%s value=%T %+v", name, anyVal.Value, anyVal.Value)
	} else {
		t.Logf("W0 SPIKE: getRequest -> %T %+v", ret, ret)
	}

	conts, _, err := conn.Call(ctx, reqs[0].OID, reqs[0].Type, GetContinuations, nil)
	if err != nil {
		t.Fatalf("getContinuations: %v", err)
	}

	if seq, ok := conts.([]any); ok {
		for i, c := range seq {
			if ref, ok := c.(unotype.Interface); ok {
				cname := "<nil>"
				if ref.Type != nil {
					cname = ref.Type.Name
				}

				t.Logf("W0 SPIKE: continuation[%d] type=%s oid=%s", i, cname, ref.OID)
			}
		}
	}
}
