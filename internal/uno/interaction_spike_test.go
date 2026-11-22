// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package uno

// W0 spike (SPEC M6a §10.1 / R1): prove a real LibreOffice can call back into
// a Go-exported XInteractionHandler while loading an encrypted document, and
// that the reverse call decodes to an XInteractionRequest whose exception type
// and continuations match the official IDL. Gated by LO_TEST_ENDPOINT like the
// other integration tests. This is the protocol-feasibility gate for FR-21; if
// LO cannot drive the callback, M6a/M6b must fall back to PRD plan A.

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/chaunsin/go-libreoffice-convert/internal/urp"
)

// spikeHandler is a minimal exported XInteractionHandler. It records handle()
// calls; Handle never calls Conn.Call (SPEC R1 forbids re-entrant calls on the
// dispatcher). The test issues getRequest/getContinuations directly.
type spikeHandler struct {
	mu       sync.Mutex
	requests []urp.Interface
	called   chan struct{}
}

func newSpikeHandler() *spikeHandler { //nolint:funcorder // M6 helpers are grouped by protocol stage / test subject
	return &spikeHandler{called: make(chan struct{}, 8)}
}

func (h *spikeHandler) Handle(call *urp.IncomingCall) (*urp.Reply, error) {
	reply := &urp.Reply{TID: call.TID, Method: call.Method}
	if call.Method == Handle && len(call.Args) == 1 {
		req, _ := call.Args[0].(urp.Interface)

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

func (h *spikeHandler) snapshot() []urp.Interface {
	h.mu.Lock()
	defer h.mu.Unlock()

	return append([]urp.Interface(nil), h.requests...)
}

func spikePort(t *testing.T, endpoint string) string { //nolint:funcorder // M6 helpers are grouped by protocol stage / test subject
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
func spikeEncryptedODT(t *testing.T, endpoint, path, password string) { //nolint:funcorder // M6 helpers are grouped by protocol stage / test subject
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
		[]any{PropertyValueOf("Hidden", urp.Any{Type: urp.TypeBoolean, Value: true})})

	ref, ok := ret.(urp.Interface)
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
		PropertyValueOf("FilterName", urp.Any{Type: urp.TypeString, Value: "writer8"}),
		PropertyValueOf("Overwrite", urp.Any{Type: urp.TypeBoolean, Value: true}),
		PropertyValueOf("Password", urp.Any{Type: urp.TypeString, Value: password}),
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

	handlerRef := urp.Interface{OID: oid, Type: XInteractionHandler}
	props := []any{
		PropertyValueOf("Hidden", urp.Any{Type: urp.TypeBoolean, Value: true}),
		PropertyValueOf("InteractionHandler", urp.Any{Type: XInteractionHandler, Value: handlerRef}),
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

	if anyVal, ok := ret.(urp.Any); ok {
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
			if ref, ok := c.(urp.Interface); ok {
				cname := "<nil>"
				if ref.Type != nil {
					cname = ref.Type.Name
				}

				t.Logf("W0 SPIKE: continuation[%d] type=%s oid=%s", i, cname, ref.OID)
			}
		}
	}
}
