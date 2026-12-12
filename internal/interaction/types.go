// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

// Package interaction implements the client side of LibreOffice's reverse
// interaction channel: it exports an XInteractionHandler, translates the UNO
// request into a structured event, applies a policy and drives the chosen
// continuation. It also produces the three-state password evidence consumed by
// the engine to classify load failures (SPEC M6b / FR-22~FR-26).
//
// Dependency direction: engine → interaction → urp/uno. This package never
// imports engine and never redefines UNO type/method descriptions.
package interaction

import "context"

// Evidence is the three-state result of observing one load's interaction
// channel. A bool cannot distinguish "encrypted, no password" from "password
// rejected", so the states are explicit (SPEC §3.2 / Q4).
type Evidence uint8

const (
	// EvidenceNone means no password request was observed for this load.
	EvidenceNone Evidence = iota
	// EvidenceEncrypted means a password request was observed (PASSWORD_ENTER
	// mode) but not answered successfully, or the request was aborted.
	EvidenceEncrypted
	// EvidenceWrongPassword means the password was rejected: a PASSWORD_REENTER
	// request, or a password was supplied yet LO still asked for one.
	EvidenceWrongPassword
)

func (e Evidence) String() string {
	switch e {
	case EvidenceEncrypted:
		return "encrypted"
	case EvidenceWrongPassword:
		return "wrong-password"
	default:
		return "none"
	}
}

// Event is the de-identified, value-type view of an interaction request handed
// to a Policy. It never carries a password or credential (SPEC §7.3).
type Event struct {
	// Type is the canonical UNO exception type, e.g.
	// "com.sun.star.task.DocumentPasswordRequest2".
	Type string
	// Document is the document identifier LO supplied, if any (often a file://
	// URL); empty when absent. Never a credential.
	Document string
	// Mode is the UNO PasswordRequestMode name for password-family requests
	// ("PASSWORD_CREATE"/"PASSWORD_ENTER"/"PASSWORD_REENTER"), else empty.
	Mode string
	// Continuations lists the canonical continuation interface names LO offered.
	Continuations       []string
	Host                string
	CertificateValidity int32
	ClashingName        string
}

// Choice is the continuation a policy selects.
type Choice uint8

const (
	// ChoiceDefault defers to the built-in default (Abort), i.e. the policy did
	// not handle the request. This is the "unhandled" value in SPEC §3.2.
	ChoiceDefault Choice = iota
	ChoiceApprove
	ChoiceDisapprove
	ChoiceAbort
	ChoiceRetry
	ChoicePassword
	ChoiceAuthenticate
)

// Response is a policy's answer to an Event. For ChoicePassword, Password is
// supplied to the XInteractionPassword continuation; otherwise it is ignored.
type Response struct {
	Choice   Choice
	Password string
	Username string
}

// Policy is the strategy abstraction implemented by built-in policies and by
// the adapter over the public loconvert.InteractionHandler. It must not block
// indefinitely: the engine applies the task deadline to callback handling.
type Policy interface {
	Handle(ctx context.Context, ev Event) Response
}

// PolicyFunc adapts a function to Policy.
type PolicyFunc func(ctx context.Context, ev Event) Response

func (f PolicyFunc) Handle(ctx context.Context, ev Event) Response { return f(ctx, ev) }
