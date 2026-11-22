// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package interaction

import (
	"context"
	"log/slog"
	"strings"
	"sync"
)

// passwordRequestTypes lists the password-family UNO exception types
// (offapi/com/sun/star/task/*.idl). These are the requests that carry a
// PasswordRequestMode member and drive the encryption evidence state machine.
var passwordRequestTypes = map[string]bool{
	"com.sun.star.task.PasswordRequest":            true,
	"com.sun.star.task.DocumentPasswordRequest":    true,
	"com.sun.star.task.DocumentPasswordRequest2":   true,
	"com.sun.star.task.DocumentMSPasswordRequest":  true,
	"com.sun.star.task.DocumentMSPasswordRequest2": true,
	"com.sun.star.task.MasterPasswordRequest":      true,
}

func isPasswordRequestType(t string) bool { return passwordRequestTypes[t] } //nolint:funcorder // M6 helpers are grouped by protocol stage / test subject

// IsPasswordEvent reports whether a UNO exception type is a password-family
// request. Exported so capability tests can assert event classification.
func IsPasswordEvent(t string) bool { return isPasswordRequestType(t) }

// AbortAllHandler is the built-in default: every request is aborted. With no
// policy injected the handler behaves exactly like v1.0 headless operation
// (AC-036: zero regression).
type AbortAllHandler struct{}

func (AbortAllHandler) Handle(context.Context, Event) Response {
	return Response{Choice: ChoiceAbort}
}

// ObserveHandler records every event and aborts. It is the maintainer's
// diagnostic policy behind the CLI --interaction-policy=observe mode.
type ObserveHandler struct {
	mu     sync.Mutex
	events []Event
}

func (h *ObserveHandler) Handle(_ context.Context, ev Event) Response {
	h.mu.Lock()
	h.events = append(h.events, ev)
	h.mu.Unlock()
	return Response{Choice: ChoiceAbort}
}

// Events returns a copy of the observed events (safe for concurrent reads).
func (h *ObserveHandler) Events() []Event {
	h.mu.Lock()
	defer h.mu.Unlock()

	return append([]Event(nil), h.events...)
}

// PasswordAwareHandler answers password requests with a configured password
// and aborts everything else. It recognizes PASSWORD_REENTER as a wrong
// password. This is the default CLI policy (--interaction-policy=password).
type PasswordAwareHandler struct {
	Password string
}

func (h PasswordAwareHandler) Handle(_ context.Context, ev Event) Response {
	if isPasswordRequestType(ev.Type) {
		if ev.Mode == "PASSWORD_REENTER" {
			// Re-entry means the supplied password was rejected; no point
			// answering again. Abort so the evidence becomes WrongPassword.
			return Response{Choice: ChoiceAbort}
		}
		return Response{Choice: ChoicePassword, Password: h.Password}
	}
	return Response{Choice: ChoiceAbort}
}

// evidenceTracker is the shared per-load state that turns the sequence of
// observed password events into the three-state Evidence. The handler updates
// it; the engine reads it after a failed load.
type evidenceTracker struct {
	mu            sync.Mutex
	state         Evidence
	source        string
	passwordGiven bool
}

func (t *evidenceTracker) observe(ev Event, resp Response) {
	t.mu.Lock()
	defer t.mu.Unlock()

	if !isPasswordRequestType(ev.Type) {
		return
	}

	if ev.Mode == "PASSWORD_REENTER" || (t.passwordGiven && ev.Mode == "PASSWORD_ENTER") {
		t.state = EvidenceWrongPassword
		t.source = ev.Type + "/reenter"
		return
	}

	// First password request. If a password was supplied in the response,
	// remember it so a subsequent ENTER request becomes WrongPassword.
	if t.state == EvidenceNone {
		t.state = EvidenceEncrypted
		t.source = ev.Type
	}

	if resp.Choice == ChoicePassword && resp.Password != "" {
		t.passwordGiven = true
	}
}

func (t *evidenceTracker) reset() {
	t.mu.Lock()
	t.state = EvidenceNone
	t.source = ""
	t.passwordGiven = false
	t.mu.Unlock()
}

func (t *evidenceTracker) get() (Evidence, string) {
	t.mu.Lock()
	defer t.mu.Unlock()

	return t.state, t.source
}

// logObserver optionally emits a redacted observation line for an event. It
// never logs a password or credential (SPEC §7.3).
func logObserver(log *slog.Logger, ev Event) {
	if log == nil {
		return
	}

	log.InfoContext(context.Background(), "interaction: request observed",
		"type", ev.Type,
		"mode", ev.Mode,
		"continuations", strings.Join(ev.Continuations, ","),
	)
}
