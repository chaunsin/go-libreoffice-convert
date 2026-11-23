// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package interaction

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"

	"github.com/chaunsin/go-libreoffice-convert/internal/container"
	"github.com/chaunsin/go-libreoffice-convert/internal/uno"
	"github.com/chaunsin/go-libreoffice-convert/internal/urp"
)

// --- Policy / evidence tests ---

func TestBuiltinPolicies(t *testing.T) {
	ev := Event{Type: "com.sun.star.task.DocumentPasswordRequest2", Mode: "PASSWORD_ENTER"}

	if got := (AbortAllHandler{}).Handle(context.Background(), ev); got.Choice != ChoiceAbort {
		t.Fatalf("AbortAll: %v", got)
	}

	if got := (PasswordAwareHandler{Password: "p"}).Handle(context.Background(), ev); got.Choice != ChoicePassword || got.Password != "p" {
		t.Fatalf("PasswordAware enter: %v", got)
	}

	reenter := Event{Type: ev.Type, Mode: "PASSWORD_REENTER"}
	if got := (PasswordAwareHandler{Password: "p"}).Handle(context.Background(), reenter); got.Choice != ChoiceAbort {
		t.Fatalf("PasswordAware reenter: %v", got)
	}

	other := Event{Type: "com.sun.star.task.ErrorCodeRequest"}
	if got := (PasswordAwareHandler{Password: "p"}).Handle(context.Background(), other); got.Choice != ChoiceAbort {
		t.Fatalf("PasswordAware other: %v", got)
	}
}

func TestObserveHandler(t *testing.T) {
	h := &ObserveHandler{}
	h.Handle(context.Background(), Event{Type: "a"})
	h.Handle(context.Background(), Event{Type: "b"})

	if evs := h.Events(); len(evs) != 2 || evs[0].Type != "a" || evs[1].Type != "b" {
		t.Fatalf("observed = %+v", evs)
	}
}

func TestEvidenceTracker(t *testing.T) {
	tr := &evidenceTracker{}
	if e, _ := tr.get(); e != EvidenceNone {
		t.Fatalf("initial = %v", e)
	}

	tr.observe(Event{Type: "com.sun.star.task.DocumentPasswordRequest2", Mode: "PASSWORD_ENTER"},
		Response{Choice: ChoicePassword, Password: "secret"})

	if e, _ := tr.get(); e != EvidenceEncrypted {
		t.Fatalf("after first enter = %v", e)
	}

	// A password was given; a second ENTER means it was rejected.
	tr.observe(Event{Type: "com.sun.star.task.DocumentPasswordRequest2", Mode: "PASSWORD_ENTER"}, Response{Choice: ChoiceAbort})

	if e, _ := tr.get(); e != EvidenceWrongPassword {
		t.Fatalf("after rejected enter = %v", e)
	}

	tr.reset()

	if e, _ := tr.get(); e != EvidenceNone {
		t.Fatalf("after reset = %v", e)
	}

	// REENTER alone also means wrong password.
	tr.observe(Event{Type: "com.sun.star.task.PasswordRequest", Mode: "PASSWORD_REENTER"}, Response{Choice: ChoiceAbort})

	if e, _ := tr.get(); e != EvidenceWrongPassword {
		t.Fatalf("after reenter = %v", e)
	}

	// Non-password events do not affect evidence.
	tr.reset()
	tr.observe(Event{Type: "com.sun.star.task.ErrorCodeRequest"}, Response{Choice: ChoiceAbort})

	if e, _ := tr.get(); e != EvidenceNone {
		t.Fatalf("after non-password event = %v", e)
	}
}

// --- Event translation tests ---

func TestApplyRequestAny(t *testing.T) {
	st := &urp.Struct{
		Type:   uno.DocumentPasswordRequest2,
		Values: []any{"msg", urp.Interface{}, int32(3), int32(1), "file:///doc.odt", false},
	}

	got := applyRequestAny(Event{}, urp.Any{Type: uno.DocumentPasswordRequest2, Value: st})
	if got.Type != "com.sun.star.task.DocumentPasswordRequest2" {
		t.Fatalf("type = %q", got.Type)
	}

	if got.Mode != "PASSWORD_ENTER" {
		t.Fatalf("mode = %q", got.Mode)
	}

	if got.Document != "file:///doc.odt" {
		t.Fatalf("document = %q", got.Document)
	}
}

func TestContinuationNames(t *testing.T) {
	v := []any{
		urp.Interface{OID: "a", Type: uno.XInteractionAbort},
		urp.Interface{OID: "b", Type: uno.XInteractionPassword},
	}

	names := continuationNames(v)
	if len(names) != 2 || names[0] != uno.XInteractionAbort.Name || names[1] != uno.XInteractionPassword.Name {
		t.Fatalf("names = %v", names)
	}
}

// --- Probe tests ---

func makeCFB(t *testing.T, dirName string) string { //nolint:funcorder // M6 helpers are grouped by protocol stage / test subject
	t.Helper()

	path := filepath.Join(t.TempDir(), "encrypted.doc")
	if err := os.WriteFile(path, cfbFixture(dirName), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// cfbFixture builds a minimal CFB: 512-byte header + one FAT sector + one
// directory sector. It is shared by the unit tests and the W8 benchmarks.
func cfbFixture(dirName string) []byte { //nolint:funcorder // M6 helpers are grouped by protocol stage / test subject
	var b bytes.Buffer

	hdr := make([]byte, 512)
	hdr[0], hdr[1], hdr[2], hdr[3] = 0xD0, 0xCF, 0x11, 0xE0
	hdr[4], hdr[5], hdr[6], hdr[7] = 0xA1, 0xB1, 0x1A, 0xE1
	binary.LittleEndian.PutUint16(hdr[30:], 9) // sector shift = 512
	binary.LittleEndian.PutUint32(hdr[44:], 1) // one FAT sector
	binary.LittleEndian.PutUint32(hdr[48:], 1) // dir starts at sector 1
	binary.LittleEndian.PutUint32(hdr[76:], 0) // first FAT sector = 0
	b.Write(hdr)

	fat := make([]byte, 512)
	binary.LittleEndian.PutUint32(fat[1*4:], container.CFBEndOfChain) // sector 1 -> EOC
	b.Write(fat)

	dir := make([]byte, 512)
	name := utf16LE(dirName)
	copy(dir, name)
	binary.LittleEndian.PutUint16(dir[64:], uint16(len(name)))
	b.Write(dir)
	return b.Bytes()
}

func utf16LE(s string) []byte { //nolint:funcorder // M6 helpers are grouped by protocol stage / test subject
	var out bytes.Buffer

	for _, r := range s {
		var b [2]byte
		binary.LittleEndian.PutUint16(b[:], uint16(r))
		out.Write(b[:])
	}

	out.Write([]byte{0, 0})
	return out.Bytes()
}

func TestProbeEncryptedCFB(t *testing.T) {
	if !ProbeEncrypted(makeCFB(t, "EncryptionInfo")) {
		t.Fatal("EncryptionInfo CFB not detected")
	}

	if !ProbeEncrypted(makeCFB(t, "EncryptedPackage")) {
		t.Fatal("EncryptedPackage CFB not detected")
	}

	if ProbeEncrypted(makeCFB(t, "WordDocument")) {
		t.Fatal("plain legacy .doc CFB falsely detected as encrypted")
	}
}

func TestProbeEncryptedODF(t *testing.T) {
	var buf bytes.Buffer

	zw := zip.NewWriter(&buf)
	w, _ := zw.Create("META-INF/manifest.xml")
	_, _ = w.Write([]byte(`<manifest:file-entry encryption-data="x"/>`))

	_ = zw.Close()

	path := filepath.Join(t.TempDir(), "enc.odt")
	if err := os.WriteFile(path, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}

	if !ProbeEncrypted(path) {
		t.Fatal("encrypted ODF not detected")
	}
}

func TestProbeEncryptedPlainZip(t *testing.T) {
	var buf bytes.Buffer

	zw := zip.NewWriter(&buf)
	w, _ := zw.Create("readme.txt")
	_, _ = w.Write([]byte("hello"))

	_ = zw.Close()

	path := filepath.Join(t.TempDir(), "plain.docx")
	if err := os.WriteFile(path, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}

	if ProbeEncrypted(path) {
		t.Fatal("plain zip falsely detected as encrypted")
	}
}

// --- Interaction deferred-reply flow with a scripted caller ---

type scriptedCaller struct {
	replies     chan replyCall
	queryResult any // nil means "supported" for backwards-compatible scripts
	mu          sync.Mutex
	calls       []*urp.Method
	queryArgs   [][]any
}

type replyCall struct {
	tid    string
	method *urp.Method
}

func (c *scriptedCaller) Call(_ context.Context, _ string, iface *urp.Type, m *urp.Method, args []any) (any, []any, error) {
	c.mu.Lock()

	c.calls = append(c.calls, m)
	if m == urp.MethodQueryInterface {
		c.queryArgs = append(c.queryArgs, args)
	}
	c.mu.Unlock()

	switch m {
	case uno.GetRequest:
		st := &urp.Struct{
			Type:   uno.DocumentPasswordRequest2,
			Values: []any{"msg", urp.Interface{}, int32(3), int32(1), "file:///x", false},
		}
		return urp.Any{Type: uno.DocumentPasswordRequest2, Value: st}, nil, nil
	case uno.GetContinuations:
		return []any{urp.Interface{OID: "c1", Type: uno.XInteractionAbort}}, nil, nil
	case uno.Select:
		return nil, nil, nil
	case urp.MethodQueryInterface:
		if c.queryResult != nil {
			return c.queryResult, nil, nil
		}
		return urp.Any{Type: uno.XInteractionPassword, Value: urp.Interface{OID: "c1"}}, nil, nil
	default:
		return nil, nil, nil
	}
}

func (c *scriptedCaller) called(m *urp.Method) bool { //nolint:funcorder // M6 helpers are grouped by protocol stage / test subject
	c.mu.Lock()
	defer c.mu.Unlock()

	return slices.Contains(c.calls, m)
}

func (c *scriptedCaller) queried(iface *urp.Type) bool { //nolint:funcorder // test helper grouped with called()
	c.mu.Lock()
	defer c.mu.Unlock()

	for _, args := range c.queryArgs {
		if len(args) == 1 && args[0] == iface {
			return true
		}
	}
	return false
}

func (c *scriptedCaller) SendReplyAsync(tid string, m *urp.Method, _ any, _ bool) error {
	c.replies <- replyCall{tid: tid, method: m}
	return nil
}

var errDeferredReply = errors.New("deferred reply write failed")

// failingReplyCaller records every deferred reply attempt but always fails it,
// exercising the logWarn branch in replyVoid with a sentinel error.
type failingReplyCaller struct {
	mu       sync.Mutex
	attempts []replyCall
}

func (*failingReplyCaller) Call(context.Context, string, *urp.Type, *urp.Method, []any) (any, []any, error) {
	return nil, nil, nil
}

func (c *failingReplyCaller) SendReplyAsync(tid string, m *urp.Method, _ any, _ bool) error {
	c.mu.Lock()
	c.attempts = append(c.attempts, replyCall{tid: tid, method: m})
	c.mu.Unlock()
	return errDeferredReply
}

func (c *failingReplyCaller) record() []replyCall {
	c.mu.Lock()
	defer c.mu.Unlock()

	return append([]replyCall(nil), c.attempts...)
}

// TestInteractionDeferredReplyFailureLogsWarn verifies that a failed deferred
// reply is never silent: every path that writes a void reply emits one WARN
// with the cause and still attempts the reply (nothing is stranded).
func TestInteractionDeferredReplyFailureLogsWarn(t *testing.T) {
	cases := []struct {
		name  string
		call  *urp.IncomingCall
		setup func(*Interaction)
	}{
		{
			name: "unknown method",
			call: &urp.IncomingCall{TID: "unknown-method", Method: uno.Select},
		},
		{
			name: "closed interaction",
			call: testHandleCall("closed"),
			setup: func(i *Interaction) {
				i.Close()
			},
		},
		{
			name: "deferred reply after policy",
			call: testHandleCall("deferred"),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				caller := &failingReplyCaller{}
				buf := new(bytes.Buffer)
				logger := slog.New(slog.NewTextHandler(buf, nil))

				i := NewInteraction(context.Background(), caller, AbortAllHandler{}, logger)
				defer i.Close()

				if tc.setup != nil {
					tc.setup(i)
				}

				if _, err := i.Handle(tc.call); err != nil {
					t.Fatalf("Handle: %v", err)
				}

				synctest.Wait()

				attempts := caller.record()
				if len(attempts) != 1 || attempts[0].tid != tc.call.TID || attempts[0].method != tc.call.Method {
					t.Fatalf("reply attempts = %+v, want exactly one for %q/%v", attempts, tc.call.TID, tc.call.Method)
				}

				out := buf.String()
				for _, want := range []string{"level=WARN", "interaction: deferred reply failed", errDeferredReply.Error()} {
					if !strings.Contains(out, want) {
						t.Fatalf("log %q missing %q", out, want)
					}
				}
			})
		})
	}
}

func TestInteractionDeferredReplyAndEvidence(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		sc := &scriptedCaller{replies: make(chan replyCall, 4)}

		h := NewInteraction(context.Background(), sc, PasswordAwareHandler{Password: "secret"}, nil)
		defer h.Close()

		call := &urp.IncomingCall{
			TID:        "t1",
			OID:        "exported",
			Iface:      uno.XInteractionHandler,
			Method:     uno.Handle,
			FunctionID: 3,
			Args:       []any{urp.Interface{OID: "req1", Type: uno.XInteractionRequest}},
		}

		inline, err := h.Handle(call)
		if err != nil || inline != nil {
			t.Fatalf("Handle returned inline reply=%v err=%v", inline, err)
		}

		synctest.Wait()

		select {
		case r := <-sc.replies:
			if r.tid != "t1" {
				t.Fatalf("reply tid = %q", r.tid)
			}
		default:
			t.Fatal("deferred reply never written")
		}

		if e, _ := h.Evidence(); e != EvidenceEncrypted {
			t.Fatalf("evidence = %v, want encrypted", e)
		}
	})
}

// TestQueryInterfaceVoidAnySkipsSetPassword is a regression test for the
// 26.8.3.1 wire finding: queryInterface reports "unsupported" with a void any
// (nil value), not an exception. Sending setPassword to an Abort continuation
// makes binaryurp reject the unknown method and close the whole bridge.
func TestQueryInterfaceVoidAnySkipsSetPassword(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		sc := &scriptedCaller{
			replies:     make(chan replyCall, 4),
			queryResult: urp.Any{Type: urp.TypeVoid, Value: nil},
		}

		h := NewInteraction(context.Background(), sc, PasswordAwareHandler{Password: "secret"}, nil)
		defer h.Close()

		call := &urp.IncomingCall{
			TID:        "t-void-any",
			OID:        "exported",
			Iface:      uno.XInteractionHandler,
			Method:     uno.Handle,
			FunctionID: 3,
			Args:       []any{urp.Interface{OID: "req1", Type: uno.XInteractionRequest}},
		}
		_, _ = h.Handle(call)

		synctest.Wait()

		select {
		case <-sc.replies:
		default:
			t.Fatal("deferred reply never written")
		}

		if sc.called(setPasswordMethod) {
			t.Fatal("setPassword was sent to a continuation that does not support XInteractionPassword")
		}

		if !sc.called(uno.Select) {
			t.Fatal("policy must still select a continuation (abort) when no password one exists")
		}
	})
}

func TestIsPasswordEventAndEvidenceString(t *testing.T) {
	for _, name := range []string{
		"com.sun.star.task.PasswordRequest",
		"com.sun.star.task.DocumentPasswordRequest",
		"com.sun.star.task.DocumentPasswordRequest2",
		"com.sun.star.task.DocumentMSPasswordRequest2",
		"com.sun.star.task.MasterPasswordRequest",
	} {
		if !IsPasswordEvent(name) {
			t.Fatalf("%s not recognized as a password request", name)
		}
	}

	if IsPasswordEvent("com.sun.star.task.ErrorCodeRequest") || IsPasswordEvent("") {
		t.Fatal("non-password type recognized")
	}

	cases := map[Evidence]string{
		EvidenceNone: "none", EvidenceEncrypted: "encrypted", EvidenceWrongPassword: "wrong-password",
		Evidence(99): "none",
	}
	for e, want := range cases {
		if got := e.String(); got != want {
			t.Fatalf("Evidence(%d).String() = %q, want %q", e, got, want)
		}
	}

	called := false

	p := PolicyFunc(func(_ context.Context, ev Event) Response {
		called = ev.Type == "x"
		return Response{Choice: ChoiceRetry}
	})
	if got := p.Handle(context.Background(), Event{Type: "x"}); !called || got.Choice != ChoiceRetry {
		t.Fatalf("PolicyFunc: called=%v resp=%+v", called, got)
	}
}

func testHandleCall(tid string) *urp.IncomingCall { //nolint:funcorder // shared fixture for the handler tests below
	return &urp.IncomingCall{
		TID:        tid,
		OID:        "exported",
		Iface:      uno.XInteractionHandler,
		Method:     uno.Handle,
		FunctionID: 3,
		Args:       []any{urp.Interface{OID: "req1", Type: uno.XInteractionRequest}},
	}
}

// TestInteractionClosedRepliesVoid guards the Unexport-then-Close lifecycle: a
// callback that reaches a closed handler still gets a reply (SPEC §5.4).
func TestInteractionClosedRepliesVoid(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		sc := &scriptedCaller{replies: make(chan replyCall, 4)}
		h := NewInteraction(context.Background(), sc, AbortAllHandler{}, nil)
		h.Close()

		if _, err := h.Handle(testHandleCall("after-close")); err != nil {
			t.Fatalf("Handle on closed handler: %v", err)
		}

		synctest.Wait()

		select {
		case r := <-sc.replies:
			if r.tid != "after-close" {
				t.Fatalf("reply tid = %q", r.tid)
			}
		default:
			t.Fatal("closed handler did not reply void")
		}
	})
}

// TestInteractionHonorsRetryChoice verifies a public InteractionRetry answer is
// translated into a queryInterface for XInteractionRetry and a select on it,
// rather than silently aborting via the first continuation.
func TestInteractionHonorsRetryChoice(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		sc := &scriptedCaller{
			replies:     make(chan replyCall, 4),
			queryResult: urp.Any{Type: uno.XInteractionRetry, Value: urp.Interface{OID: "c1"}},
		}

		h := NewInteraction(context.Background(), sc, PolicyFunc(func(context.Context, Event) Response {
			return Response{Choice: ChoiceRetry}
		}), nil)
		defer h.Close()

		if _, err := h.Handle(testHandleCall("retry")); err != nil {
			t.Fatalf("Handle: %v", err)
		}

		synctest.Wait()

		select {
		case <-sc.replies:
		default:
			t.Fatal("deferred reply never written")
		}

		if !sc.queried(uno.XInteractionRetry) {
			t.Fatal("ChoiceRetry did not query XInteractionRetry")
		}

		if !sc.called(uno.Select) {
			t.Fatal("ChoiceRetry did not select a continuation")
		}
	})
}

func TestInteractionSupportsInterface(t *testing.T) {
	h := NewInteraction(context.Background(), &scriptedCaller{replies: make(chan replyCall, 1)}, nil, nil)
	defer h.Close()

	for _, iface := range []*urp.Type{uno.XInterface, uno.XInteractionHandler, nil} {
		if !h.SupportsInterface(iface) {
			t.Fatalf("handler should support %v", iface)
		}
	}

	if h.SupportsInterface(uno.XInteractionRequest) {
		t.Fatal("handler must not advertise XInteractionRequest")
	}
}

// blockingCaller stalls the first reverse Call so the handler's drain loop is
// occupied while the rest of its queue fills.
type blockingCaller struct {
	entered chan struct{}
	release chan struct{}
	replies chan replyCall
}

func (c *blockingCaller) Call(context.Context, string, *urp.Type, *urp.Method, []any) (any, []any, error) {
	select {
	case c.entered <- struct{}{}:
	default:
	}

	<-c.release
	return urp.Any{Type: uno.DocumentPasswordRequest2}, nil, nil
}

func (c *blockingCaller) SendReplyAsync(tid string, m *urp.Method, _ any, _ bool) error {
	c.replies <- replyCall{tid: tid, method: m}
	return nil
}

func TestInteractionQueueBounded(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		bc := &blockingCaller{
			entered: make(chan struct{}, 1),
			release: make(chan struct{}),
			replies: make(chan replyCall, maxHandlerQueueLen+8),
		}

		h := NewInteraction(context.Background(), bc, AbortAllHandler{}, nil)
		defer func() {
			close(bc.release)
			h.Close()
		}()

		if _, err := h.Handle(testHandleCall("blocking")); err != nil {
			t.Fatalf("Handle: %v", err)
		}

		synctest.Wait()

		select {
		case <-bc.entered:
		default:
			t.Fatal("drain did not start the first callback")
		}

		for i := range maxHandlerQueueLen {
			if _, err := h.Handle(testHandleCall(fmt.Sprintf("q-%d", i))); err != nil {
				t.Fatalf("Handle(q-%d): %v", i, err)
			}
		}

		if got := h.Dropped(); got != 0 {
			t.Fatalf("Dropped = %d before overflow, want 0", got)
		}

		if _, err := h.Handle(testHandleCall("overflow")); err != nil {
			t.Fatalf("Handle(overflow): %v", err)
		}

		if got := h.Dropped(); got != 1 {
			t.Fatalf("Dropped = %d, want 1", got)
		}
	})
}

// TestInteractionNoStrandedCallback guards the drain/Handle hand-off: a callback
// enqueued just as the previous drain is exiting must still be processed. In a
// broken implementation, running was cleared in a deferred call *after* the
// empty-queue Unlock, so a concurrent Handle could enqueue while running was
// still true, skip starting a new drain, and leave the call with no reply.
// Repeated iterations exercise the narrow scheduling window without a hook in
// production code.
func TestInteractionNoStrandedCallback(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const iterations = 1000

		for iter := range iterations {
			sc := &scriptedCaller{replies: make(chan replyCall, 4)}
			h := NewInteraction(context.Background(), sc, AbortAllHandler{}, nil)

			// The first callback starts the drain worker.
			if _, err := h.Handle(testHandleCall("first")); err != nil {
				t.Fatalf("iter %d Handle(first): %v", iter, err)
			}

			synctest.Wait()

			select {
			case <-sc.replies:
			default:
				t.Fatalf("iter %d: first reply never written", iter)
			}

			// Enqueue a second callback right as the first drain may be exiting.
			if _, err := h.Handle(testHandleCall("second")); err != nil {
				t.Fatalf("iter %d Handle(second): %v", iter, err)
			}

			synctest.Wait()

			select {
			case <-sc.replies:
			default:
				t.Fatalf("iter %d: second reply never written (stranded callback)", iter)
			}

			h.Close()
		}
	})
}
