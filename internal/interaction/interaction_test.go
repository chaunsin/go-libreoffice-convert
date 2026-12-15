// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package interaction

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"

	"github.com/chaunsin/go-libreoffice-convert/internal/uno"
	"github.com/chaunsin/go-libreoffice-convert/internal/unotype"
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

	tr = &evidenceTracker{}

	if e, _ := tr.get(); e != EvidenceNone {
		t.Fatalf("after fresh tracker = %v", e)
	}

	// REENTER alone also means wrong password.
	tr.observe(Event{Type: "com.sun.star.task.PasswordRequest", Mode: "PASSWORD_REENTER"}, Response{Choice: ChoiceAbort})

	if e, _ := tr.get(); e != EvidenceWrongPassword {
		t.Fatalf("after reenter = %v", e)
	}

	// Non-password events do not affect evidence.
	tr = &evidenceTracker{}
	tr.observe(Event{Type: "com.sun.star.task.ErrorCodeRequest"}, Response{Choice: ChoiceAbort})

	if e, _ := tr.get(); e != EvidenceNone {
		t.Fatalf("after non-password event = %v", e)
	}
}

// --- Event translation tests ---

func TestApplyRequestAny(t *testing.T) {
	h := NewInteraction(t.Context(), &scriptedCaller{}, nil, nil)
	defer h.Close()

	st := &unotype.Struct{
		Type:   uno.DocumentPasswordRequest2,
		Values: []any{"msg", unotype.Interface{}, int32(3), int32(1), "file:///doc.odt", false},
	}

	got := h.applyRequestAny(Event{}, unotype.Any{Type: uno.DocumentPasswordRequest2, Value: st})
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

func TestInteractionReleasesRequestInterfaces(t *testing.T) {
	contextRef := unotype.Interface{OID: "source", Type: uno.XInterface}
	certificate := unotype.Interface{OID: "cert", Type: uno.XCertificate}
	storage := unotype.Interface{OID: "storage", Type: uno.XStorage}
	image := unotype.Interface{OID: "image", Type: uno.XGraphic}
	abort := unotype.Interface{OID: "c1", Type: uno.XInteractionAbort}
	base := unotype.Interface{OID: "c1", Type: uno.XInteractionContinuation}
	request := unotype.Interface{OID: "req1", Type: uno.XInteractionRequest}

	signature := &unotype.Struct{
		Type:   uno.DocumentSignatureInformation,
		Values: []any{certificate, int32(0), int32(0), true, int32(0), false, "", image, image},
	}

	for _, test := range []struct {
		request *unotype.Type
		values  []any
		want    []unotype.Interface
	}{
		{
			request: uno.CertificateValidationRequest,
			values:  []any{"", contextRef, int32(3), int32(0), certificate, "documents.example"},
			want:    []unotype.Interface{contextRef, certificate, abort, base, request},
		},
		{
			request: uno.DocumentMacroConfirmationRequest,
			values:  []any{"", unotype.Interface{}, int32(3), "", storage, "", []any{signature}},
			want:    []unotype.Interface{storage, certificate, image, image, abort, base, request},
		},
	} {
		t.Run(test.request.Name, func(t *testing.T) {
			caller := &scriptedCaller{
				replies: make(chan replyCall, 1),
				request: &unotype.Struct{Type: test.request, Values: test.values},
			}

			h := NewInteraction(t.Context(), caller, nil, nil)
			defer h.Close()

			if _, err := h.Handle(testHandleCall("request")); err != nil {
				t.Fatal(err)
			}

			<-caller.replies

			if !slices.Equal(caller.released, test.want) {
				t.Fatalf("released = %v, want %v", caller.released, test.want)
			}
		})
	}
}

func TestContinuationNames(t *testing.T) {
	v := []any{
		unotype.Interface{OID: "a", Type: uno.XInteractionAbort},
		unotype.Interface{OID: "b", Type: uno.XInteractionPassword},
	}

	names := continuationNames(v)
	if len(names) != 2 || names[0] != uno.XInteractionAbort.Name || names[1] != uno.XInteractionPassword.Name {
		t.Fatalf("names = %v", names)
	}
}

// --- Interaction deferred-reply flow with a scripted caller ---

type scriptedCaller struct {
	replies      chan replyCall
	request      *unotype.Struct
	queryResult  any                   // nil means "supported" for backwards-compatible scripts
	queryResults map[*unotype.Type]any // when set, per-interface result; missing keys report unsupported
	mu           sync.Mutex
	calls        []*unotype.Method
	queryArgs    [][]any
	selected     unotype.Interface
	released     []unotype.Interface
}

type replyCall struct {
	tid       string
	method    *unotype.Method
	ret       any
	exception bool
}

func TestExplicitInteractionContinuations(t *testing.T) {
	for _, test := range []struct {
		name     string
		event    Event
		response Response
		selected *unotype.Type
	}{
		{
			"credentials",
			Event{Type: uno.AuthenticationRequest.Name, Host: "documents.example"},
			Response{Choice: ChoiceAuthenticate, Username: "account", Password: "fixture"},
			uno.SupplyAuthentication,
		},
		{
			"missing host",
			Event{Type: uno.URLAuthenticationRequest.Name},
			Response{Choice: ChoiceAuthenticate, Password: "fixture"},
			uno.XInteractionAbort,
		},
		{
			"authentication retry",
			Event{Type: uno.AuthenticationRequest.Name, Host: "documents.example"},
			Response{Choice: ChoiceRetry},
			uno.XInteractionRetry,
		},
		{
			"URL authentication retry ignores credentials",
			Event{Type: uno.URLAuthenticationRequest.Name},
			Response{Choice: ChoiceRetry, Username: "account", Password: "fixture"},
			uno.XInteractionRetry,
		},
		{
			"certificate approved",
			Event{Type: uno.CertificateValidationRequest.Name, Host: "documents.example"},
			Response{Choice: ChoiceApprove},
			uno.XInteractionApprove,
		},
		{
			"certificate default",
			Event{Type: uno.CertificateValidationRequest.Name, Host: "documents.example"},
			Response{},
			uno.XInteractionAbort,
		},
		{"replace", Event{Type: uno.NameClashResolveRequest.Name}, Response{Choice: ChoiceApprove}, uno.ReplaceExisting},
	} {
		t.Run(test.name, func(t *testing.T) {
			caller := &explicitCaller{offered: map[string]*unotype.Type{
				"abort":   uno.XInteractionAbort,
				"retry":   uno.XInteractionRetry,
				"supply":  uno.SupplyAuthentication,
				"approve": uno.XInteractionApprove,
				"replace": uno.ReplaceExisting,
			}}

			h := NewInteraction(t.Context(), caller, nil, nil)
			defer h.Close()

			refs := make([]any, 0, len(caller.offered))
			for _, oid := range []string{"abort", "retry", "supply", "approve", "replace"} {
				refs = append(refs, unotype.Interface{OID: oid, Type: uno.XInteractionContinuation})
			}

			if !h.selectExplicitContinuation(t.Context(), test.event, refs, test.response) || caller.selected.Type != test.selected {
				t.Fatalf("selected %v, want %v", caller.selected, test.selected)
			}

			if !slices.Equal(caller.released, []unotype.Interface{caller.selected}) || caller.offered[caller.selected.OID] != test.selected {
				t.Fatalf("released = %v, want only the selected query result", caller.released)
			}

			if test.selected == uno.SupplyAuthentication && (!caller.userSet || !caller.passwordSet) {
				t.Fatal("authentication continuation was selected without credentials")
			}

			if test.selected != uno.SupplyAuthentication && (caller.userSet || caller.passwordSet) {
				t.Fatal("credentials supplied outside an explicit authentication answer")
			}
		})
	}
}

func TestAuthenticationRetryUnavailable(t *testing.T) {
	caller := &explicitCaller{offered: map[string]*unotype.Type{"supply": uno.SupplyAuthentication, "abort": uno.XInteractionAbort}}

	h := NewInteraction(t.Context(), caller, nil, nil)
	defer h.Close()

	refs := []any{
		unotype.Interface{OID: "supply", Type: uno.XInteractionContinuation},
		unotype.Interface{OID: "abort", Type: uno.XInteractionContinuation},
	}
	event := Event{Type: uno.URLAuthenticationRequest.Name, Host: "documents.example"}
	h.selectExplicitContinuation(t.Context(), event, refs, Response{Choice: ChoiceRetry})

	want := unotype.Interface{OID: "abort", Type: uno.XInteractionAbort}
	if caller.selected != want || !slices.Equal(caller.released, []unotype.Interface{want}) {
		t.Fatalf("selected = %v, released = %v, want only Abort", caller.selected, caller.released)
	}
}

func TestInteractionReleasesFailedContinuationBeforeTryingNext(t *testing.T) {
	for _, test := range []struct {
		name   string
		want   *unotype.Type
		choice Choice
		fail   *unotype.Method
	}{
		{"credentials", uno.SupplyAuthentication, ChoiceAuthenticate, uno.SetAuthPassword},
		{"password", uno.XInteractionPassword, ChoicePassword, uno.SetPassword},
		{"select", uno.XInteractionRetry, ChoiceRetry, uno.Select},
	} {
		t.Run(test.name, func(t *testing.T) {
			caller := &explicitCaller{offered: map[string]*unotype.Type{"first": test.want, "second": test.want}, fail: test.fail}

			h := NewInteraction(t.Context(), caller, nil, nil)
			defer h.Close()

			refs := []any{
				unotype.Interface{OID: "first", Type: uno.XInteractionContinuation},
				unotype.Interface{OID: "second", Type: uno.XInteractionContinuation},
			}

			response := Response{Choice: test.choice, Password: "fixture"}
			if test.choice == ChoiceAuthenticate {
				event := Event{Type: uno.AuthenticationRequest.Name, Host: "documents.example"}
				h.selectExplicitContinuation(t.Context(), event, refs, response)
			} else {
				h.selectContinuation(t.Context(), refs, response)
			}

			want := []unotype.Interface{{OID: "first", Type: test.want}, {OID: "second", Type: test.want}}
			if !slices.Equal(caller.released, want) || caller.selected != want[1] {
				t.Fatalf("released = %v, selected = %v, want %v and selection of second", caller.released, caller.selected, want)
			}
		})
	}
}

func TestSelectContinuationSafeFallback(t *testing.T) {
	for _, test := range []struct {
		name     string
		order    []string
		offered  map[string]*unotype.Type
		response Response
		want     unotype.Interface
	}{
		{
			name:     "abort prefers disapprove over approve",
			order:    []string{"approve", "disapprove"},
			offered:  map[string]*unotype.Type{"approve": uno.XInteractionApprove, "disapprove": uno.XInteractionDisapprove},
			response: Response{Choice: ChoiceAbort},
			want:     unotype.Interface{OID: "disapprove", Type: uno.XInteractionDisapprove},
		},
		{
			name:     "default prefers disapprove over approve",
			order:    []string{"approve", "disapprove"},
			offered:  map[string]*unotype.Type{"approve": uno.XInteractionApprove, "disapprove": uno.XInteractionDisapprove},
			response: Response{Choice: ChoiceDefault},
			want:     unotype.Interface{OID: "disapprove", Type: uno.XInteractionDisapprove},
		},
		{
			name:     "authenticate prefers disapprove over approve",
			order:    []string{"approve", "disapprove"},
			offered:  map[string]*unotype.Type{"approve": uno.XInteractionApprove, "disapprove": uno.XInteractionDisapprove},
			response: Response{Choice: ChoiceAuthenticate},
			want:     unotype.Interface{OID: "disapprove", Type: uno.XInteractionDisapprove},
		},
		{
			name:     "abort beats earlier approve",
			order:    []string{"approve", "abort"},
			offered:  map[string]*unotype.Type{"approve": uno.XInteractionApprove, "abort": uno.XInteractionAbort},
			response: Response{Choice: ChoiceAbort},
			want:     unotype.Interface{OID: "abort", Type: uno.XInteractionAbort},
		},
		{
			name:     "approve",
			order:    []string{"approve", "disapprove"},
			offered:  map[string]*unotype.Type{"approve": uno.XInteractionApprove, "disapprove": uno.XInteractionDisapprove},
			response: Response{Choice: ChoiceApprove},
			want:     unotype.Interface{OID: "approve", Type: uno.XInteractionApprove},
		},
		{
			name:     "disapprove",
			order:    []string{"approve", "disapprove"},
			offered:  map[string]*unotype.Type{"approve": uno.XInteractionApprove, "disapprove": uno.XInteractionDisapprove},
			response: Response{Choice: ChoiceDisapprove},
			want:     unotype.Interface{OID: "disapprove", Type: uno.XInteractionDisapprove},
		},
		{
			name:     "missing password falls back to disapprove",
			order:    []string{"approve", "disapprove"},
			offered:  map[string]*unotype.Type{"approve": uno.XInteractionApprove, "disapprove": uno.XInteractionDisapprove},
			response: Response{Choice: ChoicePassword},
			want:     unotype.Interface{OID: "disapprove", Type: uno.XInteractionDisapprove},
		},
		{
			name:     "no matching continuation selects nothing",
			order:    []string{"approve", "retry"},
			offered:  map[string]*unotype.Type{"approve": uno.XInteractionApprove, "retry": uno.XInteractionRetry},
			response: Response{Choice: ChoiceAbort},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			caller := &explicitCaller{offered: test.offered}

			h := NewInteraction(t.Context(), caller, nil, nil)
			defer h.Close()

			refs := make([]any, 0, len(test.order))
			for _, oid := range test.order {
				refs = append(refs, unotype.Interface{OID: oid, Type: uno.XInteractionContinuation})
			}

			h.selectContinuation(t.Context(), refs, test.response)

			if caller.selected != test.want {
				t.Fatalf("selected = %v, want %v", caller.selected, test.want)
			}

			if test.want.OID == "" {
				if len(caller.selects) != 0 {
					t.Fatalf("selects = %v, want none", caller.selects)
				}

				if len(caller.released) != 0 {
					t.Fatalf("released = %v, want none", caller.released)
				}
				return
			}

			if !slices.Equal(caller.selects, []unotype.Interface{test.want}) ||
				!slices.Equal(caller.released, []unotype.Interface{test.want}) {
				t.Fatalf("selects = %v, released = %v, want only %v", caller.selects, caller.released, test.want)
			}
		})
	}
}

type explicitCaller struct {
	offered              map[string]*unotype.Type
	fail                 *unotype.Method
	released             []unotype.Interface
	selected             unotype.Interface
	selects              []unotype.Interface
	userSet, passwordSet bool
}

func (c *explicitCaller) Call(_ context.Context, oid string, iface *unotype.Type, method *unotype.Method, args []any) (any, []any, error) {
	if oid == "first" && method == c.fail {
		return nil, nil, errors.New("continuation failed")
	}

	switch method {
	case unotype.MethodQueryInterface:
		want := c.offered[oid]
		if args[0] != want {
			return unotype.Any{Type: unotype.TypeVoid}, nil, nil
		}
		return unotype.Any{Type: want, Value: unotype.Interface{OID: oid, Type: want}}, nil, nil
	case uno.CanSetUser, uno.CanSetAuthPassword:
		return true, nil, nil
	case uno.SetAuthUser:
		c.userSet = args[0] == "account"
	case uno.SetAuthPassword:
		c.passwordSet = args[0] == "fixture"
	case uno.Select:
		c.selected = unotype.Interface{OID: oid, Type: iface}
		c.selects = append(c.selects, c.selected)
	}
	return nil, nil, nil
}

func (c *explicitCaller) Release(oid string, iface *unotype.Type) error {
	c.released = append(c.released, unotype.Interface{OID: oid, Type: iface})
	return nil
}

func (*explicitCaller) SendReplyAsync(string, *unotype.Method, any, bool) error { return nil }

func (c *scriptedCaller) Call(_ context.Context, oid string, iface *unotype.Type, m *unotype.Method, args []any) (any, []any, error) {
	c.mu.Lock()

	c.calls = append(c.calls, m)
	switch m {
	case unotype.MethodQueryInterface:
		c.queryArgs = append(c.queryArgs, args)
	case uno.Select:
		c.selected = unotype.Interface{OID: oid, Type: iface}
	}
	c.mu.Unlock()

	switch m {
	case uno.GetRequest:
		if c.request != nil {
			return unotype.Any{Type: c.request.Type, Value: c.request}, nil, nil
		}

		st := &unotype.Struct{
			Type:   uno.DocumentPasswordRequest2,
			Values: []any{"msg", unotype.Interface{}, int32(3), int32(1), "file:///x", false},
		}
		return unotype.Any{Type: uno.DocumentPasswordRequest2, Value: st}, nil, nil
	case uno.GetContinuations:
		return []any{unotype.Interface{OID: "c1", Type: uno.XInteractionContinuation}}, nil, nil
	case unotype.MethodQueryInterface:
		if c.queryResults != nil {
			want, _ := args[0].(*unotype.Type)
			if result, ok := c.queryResults[want]; ok {
				return result, nil, nil
			}
			return unotype.Any{Type: unotype.TypeVoid}, nil, nil
		}

		if c.queryResult != nil {
			return c.queryResult, nil, nil
		}

		want, _ := args[0].(*unotype.Type)
		return unotype.Any{Type: want, Value: unotype.Interface{OID: "c1", Type: want}}, nil, nil
	default:
		return nil, nil, nil
	}
}

func (c *scriptedCaller) SendReplyAsync(tid string, m *unotype.Method, ret any, exception bool) error {
	c.replies <- replyCall{tid: tid, method: m, ret: ret, exception: exception}
	return nil
}

func (c *scriptedCaller) Release(oid string, iface *unotype.Type) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.released = append(c.released, unotype.Interface{OID: oid, Type: iface})
	return nil
}

func (c *scriptedCaller) called(m *unotype.Method) bool {
	c.mu.Lock()
	defer c.mu.Unlock()

	return slices.Contains(c.calls, m)
}

func (c *scriptedCaller) queried(iface *unotype.Type) bool {
	c.mu.Lock()
	defer c.mu.Unlock()

	for _, args := range c.queryArgs {
		if len(args) == 1 && args[0] == iface {
			return true
		}
	}
	return false
}

func (c *scriptedCaller) state() (unotype.Interface, []unotype.Interface) {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.selected, slices.Clone(c.released)
}

var errDeferredReply = errors.New("deferred reply write failed")

// failingReplyCaller records every deferred reply attempt but always fails it,
// exercising the warning in reply with a sentinel error.
type failingReplyCaller struct {
	mu       sync.Mutex
	attempts []replyCall
}

func (*failingReplyCaller) Release(string, *unotype.Type) error { return nil }

func (*failingReplyCaller) Call(context.Context, string, *unotype.Type, *unotype.Method, []any) (any, []any, error) {
	return nil, nil, nil
}

func (c *failingReplyCaller) SendReplyAsync(tid string, m *unotype.Method, ret any, exception bool) error {
	c.mu.Lock()
	c.attempts = append(c.attempts, replyCall{tid: tid, method: m, ret: ret, exception: exception})
	c.mu.Unlock()
	return errDeferredReply
}

func (c *failingReplyCaller) record() []replyCall {
	c.mu.Lock()
	defer c.mu.Unlock()

	return slices.Clone(c.attempts)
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
			Args:       []any{unotype.Interface{OID: "req1", Type: uno.XInteractionRequest}},
		}

		inline, err := h.Handle(call)
		if err != nil || inline != nil {
			t.Fatalf("Handle returned inline reply=%v err=%v", inline, err)
		}

		synctest.Wait()

		select {
		case r := <-sc.replies:
			if r.tid != "t1" || r.ret != nil || r.exception {
				t.Fatalf("reply = %+v, want void handle reply for t1", r)
			}
		default:
			t.Fatal("deferred reply never written")
		}

		if e, _ := h.Evidence(); e != EvidenceEncrypted {
			t.Fatalf("evidence = %v, want encrypted", e)
		}

		want := []unotype.Interface{
			{OID: "c1", Type: uno.XInteractionPassword},
			{OID: "c1", Type: uno.XInteractionContinuation},
			{OID: "req1", Type: uno.XInteractionRequest},
		}
		if !slices.Equal(sc.released, want) {
			t.Fatalf("released = %v, want %v", sc.released, want)
		}
	})
}

// TestInteractionPolicyPanicDegradesToAbort verifies a panicking policy is
// contained on the drain goroutine: the callback still gets its deferred reply,
// the safe fallback selects Abort (not Approve), references are released, and
// later queued callbacks keep being served (SPEC §5.4 / §9.3).
func TestInteractionPolicyPanicDegradesToAbort(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		sc := &scriptedCaller{replies: make(chan replyCall, 4)}
		buf := new(bytes.Buffer)
		logger := slog.New(slog.NewTextHandler(buf, nil))

		var calls int

		policy := PolicyFunc(func(context.Context, Event) Response {
			calls++
			if calls == 1 {
				panic("policy exploded")
			}
			return Response{Choice: ChoiceRetry}
		})

		h := NewInteraction(context.Background(), sc, policy, logger)
		defer h.Close()

		if _, err := h.Handle(testHandleCall("panic")); err != nil {
			t.Fatalf("Handle(panic): %v", err)
		}

		synctest.Wait()

		select {
		case r := <-sc.replies:
			if r.tid != "panic" || r.method != uno.Handle || r.ret != nil || r.exception {
				t.Fatalf("panic reply = %+v, want void handle reply", r)
			}
		default:
			t.Fatal("panic path did not write the deferred reply")
		}

		selected, released := sc.state()

		wantSelected := unotype.Interface{OID: "c1", Type: uno.XInteractionAbort}
		if selected != wantSelected {
			t.Fatalf("panic selected = %v, want Abort", selected)
		}

		wantReleased := []unotype.Interface{
			{OID: "c1", Type: uno.XInteractionAbort},
			{OID: "c1", Type: uno.XInteractionContinuation},
			{OID: "req1", Type: uno.XInteractionRequest},
		}
		if !slices.Equal(released, wantReleased) {
			t.Fatalf("panic released = %v, want %v", released, wantReleased)
		}

		out := buf.String()
		for _, want := range []string{
			"level=WARN", "interaction: policy panicked; aborting",
			uno.DocumentPasswordRequest2.Name, "policy exploded",
		} {
			if !strings.Contains(out, want) {
				t.Fatalf("panic log %q missing %q", out, want)
			}
		}

		if _, err := h.Handle(testHandleCall("after-panic")); err != nil {
			t.Fatalf("Handle(after-panic): %v", err)
		}

		synctest.Wait()

		select {
		case r := <-sc.replies:
			if r.tid != "after-panic" || r.method != uno.Handle || r.ret != nil {
				t.Fatalf("second reply = %+v, want void handle reply", r)
			}
		default:
			t.Fatal("worker stopped after policy panic; second callback was not replied")
		}

		selected, _ = sc.state()
		if selected != (unotype.Interface{OID: "c1", Type: uno.XInteractionRetry}) {
			t.Fatalf("second selected = %v, want Retry", selected)
		}
	})
}

// TestInteractionHandleInteractionRequestRepliesFalse guards the FID4 reply
// type: XInteractionHandler2.handleInteractionRequest returns boolean, so a
// deferred reply for it must encode false rather than a void nil.
func TestInteractionHandleInteractionRequestRepliesFalse(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		sc := &scriptedCaller{replies: make(chan replyCall, 2)}

		h := NewInteraction(context.Background(), sc, nil, nil)
		defer h.Close()

		call := testHandleCall("t-fid4")
		call.Iface = uno.XInteractionHandler2
		call.Method = uno.HandleInteractionRequest
		call.FunctionID = 4

		inline, err := h.Handle(call)
		if err != nil || inline != nil {
			t.Fatalf("Handle returned inline reply=%v err=%v", inline, err)
		}

		synctest.Wait()

		select {
		case r := <-sc.replies:
			if r.tid != call.TID || r.method != call.Method || r.exception {
				t.Fatalf("reply = %+v, want tid %q method %s", r, call.TID, call.Method.Name)
			}

			ret, ok := r.ret.(bool)
			if !ok || ret {
				t.Fatalf("FID4 reply ret = %#v, want bool false", r.ret)
			}
		default:
			t.Fatal("FID4 deferred reply never written")
		}

		selected, released := sc.state()
		if selected != (unotype.Interface{}) {
			t.Fatalf("FID4 reply selected %v, want none", selected)
		}

		wantReleased := []unotype.Interface{{OID: "req1", Type: uno.XInteractionRequest}}
		if !slices.Equal(released, wantReleased) {
			t.Fatalf("FID4 released = %v, want %v", released, wantReleased)
		}
	})
}

// TestQueryInterfaceVoidAnySkipsSetPassword is a regression test for the
// 26.8.3.1 wire finding: queryInterface reports "unsupported" with a void any
// (nil value), not an exception. Sending setPassword to an Abort continuation
// makes binaryurp reject the unknown method and close the whole bridge.
func TestQueryInterfaceVoidAnySkipsSetPassword(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		abort := unotype.Interface{OID: "c1", Type: uno.XInteractionAbort}
		sc := &scriptedCaller{
			replies: make(chan replyCall, 4),
			// The continuation supports XInteractionAbort but reports a void
			// any for XInteractionPassword, as observed on 26.8.3.1.
			queryResults: map[*unotype.Type]any{
				uno.XInteractionAbort: unotype.Any{Type: uno.XInteractionAbort, Value: abort},
			},
		}

		h := NewInteraction(context.Background(), sc, PasswordAwareHandler{Password: "secret"}, nil)
		defer h.Close()

		call := &urp.IncomingCall{
			TID:        "t-void-any",
			OID:        "exported",
			Iface:      uno.XInteractionHandler,
			Method:     uno.Handle,
			FunctionID: 3,
			Args:       []any{unotype.Interface{OID: "req1", Type: uno.XInteractionRequest}},
		}
		_, _ = h.Handle(call)

		synctest.Wait()

		select {
		case <-sc.replies:
		default:
			t.Fatal("deferred reply never written")
		}

		if sc.called(uno.SetPassword) {
			t.Fatal("setPassword was sent to a continuation that does not support XInteractionPassword")
		}

		if !sc.queried(uno.XInteractionPassword) || !sc.queried(uno.XInteractionAbort) {
			t.Fatal("expected queryInterface for XInteractionPassword then XInteractionAbort fallback")
		}

		selected, released := sc.state()
		if selected != abort {
			t.Fatalf("selected = %v, want Abort continuation", selected)
		}

		if !sc.called(uno.Select) {
			t.Fatal("policy must still select the Abort continuation when no password one exists")
		}

		want := []unotype.Interface{
			{OID: "c1", Type: uno.XInteractionAbort},
			{OID: "c1", Type: uno.XInteractionContinuation},
			{OID: "req1", Type: uno.XInteractionRequest},
		}
		if !slices.Equal(released, want) {
			t.Fatalf("void query: released = %v, want %v", released, want)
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

		if !slices.Equal(sc.released, []unotype.Interface{{OID: "req1", Type: uno.XInteractionRequest}}) {
			t.Fatalf("closed handler released = %v, want just the request", sc.released)
		}
	})
}

// TestInteractionHonorsRetryChoice verifies a public InteractionRetry answer is
// translated into a queryInterface for XInteractionRetry and a select on it,
// rather than falling back to Abort/Disapprove.
func TestInteractionHonorsRetryChoice(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		retry := unotype.Interface{OID: "queried", Type: uno.XInteractionRetry}
		sc := &scriptedCaller{
			replies:     make(chan replyCall, 4),
			queryResult: unotype.Any{Type: uno.XInteractionRetry, Value: retry},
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

		if sc.selected != retry || !slices.Contains(sc.released, retry) {
			t.Fatalf("selected = %v, released = %v, want queried retry reference", sc.selected, sc.released)
		}
	})
}

func TestInteractionSupportsInterface(t *testing.T) {
	h := NewInteraction(context.Background(), &scriptedCaller{replies: make(chan replyCall, 1)}, nil, nil)
	defer h.Close()

	for _, iface := range []*unotype.Type{uno.XInterface, uno.XInteractionHandler, nil} {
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

func (*blockingCaller) Release(string, *unotype.Type) error { return nil }

func (c *blockingCaller) Call(context.Context, string, *unotype.Type, *unotype.Method, []any) (any, []any, error) {
	select {
	case c.entered <- struct{}{}:
	default:
	}

	<-c.release
	return unotype.Any{Type: uno.DocumentPasswordRequest2}, nil, nil
}

func (c *blockingCaller) SendReplyAsync(tid string, m *unotype.Method, ret any, exception bool) error {
	c.replies <- replyCall{tid: tid, method: m, ret: ret, exception: exception}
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

// BenchmarkInteractionPerTask measures the heap cost of one task's interaction
// lifecycle: construction, one callback, deferred reply, and shutdown. The
// SPEC §8.1 budget is <= 16 KiB per task.
func BenchmarkInteractionPerTask(b *testing.B) {
	call := &urp.IncomingCall{
		TID:        "bench-tid",
		OID:        "exported",
		Iface:      uno.XInteractionHandler,
		Method:     uno.Handle,
		FunctionID: 3,
		Args:       []any{unotype.Interface{OID: "req", Type: uno.XInteractionRequest}},
	}

	b.ReportAllocs()

	for b.Loop() {
		sc := &scriptedCaller{replies: make(chan replyCall, 4)}

		h := NewInteraction(context.Background(), sc, AbortAllHandler{}, nil)
		if _, err := h.Handle(call); err != nil {
			b.Fatal(err)
		}

		<-sc.replies
		h.Close()
	}
}

// BenchmarkInteractionConstruction isolates the per-task construction cost from
// the callback path, so the report can separate fixed and per-callback costs.
func BenchmarkInteractionConstruction(b *testing.B) {
	sc := &scriptedCaller{replies: make(chan replyCall, 4)}

	b.ReportAllocs()

	for b.Loop() {
		h := NewInteraction(context.Background(), sc, AbortAllHandler{}, nil)
		h.Close()
	}
}

func TestInteractionSingleGetContinuationsAndCloseCancelsContext(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		sc := &scriptedCaller{replies: make(chan replyCall, 4)}
		h := NewInteraction(context.Background(), sc, AbortAllHandler{}, nil)

		if _, err := h.Handle(testHandleCall("single-get-conts")); err != nil {
			t.Fatalf("Handle: %v", err)
		}

		synctest.Wait()
		<-sc.replies

		sc.mu.Lock()
		getContCalls := 0

		for _, m := range sc.calls {
			if m == uno.GetContinuations {
				getContCalls++
			}
		}
		sc.mu.Unlock()

		if getContCalls != 1 {
			t.Fatalf("GetContinuations calls = %d, want 1", getContCalls)
		}

		if h.ctx.Err() != nil {
			t.Fatalf("ctx canceled before Close: %v", h.ctx.Err())
		}

		h.Close()

		if !errors.Is(h.ctx.Err(), context.Canceled) {
			t.Fatalf("ctx.Err() after Close = %v, want context.Canceled", h.ctx.Err())
		}
	})
}

func TestInteractionHandleCloseRace(t *testing.T) {
	const (
		workers        = 8
		callsPerWorker = 20
	)

	sc := &scriptedCaller{replies: make(chan replyCall, workers*callsPerWorker)}
	h := NewInteraction(context.Background(), sc, AbortAllHandler{}, nil)

	var wg sync.WaitGroup
	for w := range workers {
		wg.Go(func() {
			for j := range callsPerWorker {
				_, _ = h.Handle(testHandleCall(fmt.Sprintf("w%d-%d", w, j)))
			}
		})
	}

	h.Close()
	wg.Wait()

	// Drain replies for every Handle call; none may be stranded without a reply.
	for range workers * callsPerWorker {
		<-sc.replies
	}
}

func testHandleCall(tid string) *urp.IncomingCall {
	return &urp.IncomingCall{
		TID:        tid,
		OID:        "exported",
		Iface:      uno.XInteractionHandler,
		Method:     uno.Handle,
		FunctionID: 3,
		Args:       []any{unotype.Interface{OID: "req1", Type: uno.XInteractionRequest}},
	}
}
