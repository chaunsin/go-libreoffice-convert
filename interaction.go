// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package loconvert

import (
	"context"
	"slices"

	"github.com/chaunsin/go-libreoffice-convert/internal/interaction"
)

// InteractionEvent is a de-identified interaction request delivered to an
// InteractionHandler. It never carries a password or credential (SPEC §3.2).
type InteractionEvent struct {
	// Type is the canonical UNO exception type, e.g.
	// "com.sun.star.task.DocumentPasswordRequest2".
	Type string
	// Document is the document identifier LO supplied (often a file:// URL),
	// empty when absent.
	Document string
	// Mode is the PasswordRequestMode name for password requests
	// ("PASSWORD_CREATE"/"PASSWORD_ENTER"/"PASSWORD_REENTER"), else empty.
	Mode string
	// Continuations lists the continuation interface names LO offered.
	Continuations []string
	// Host identifies the presented authentication or certificate request.
	Host string
	// CertificateValidity is the UNO security certificate validation mask.
	CertificateValidity int32
	// ClashingName is the entry a NameClashResolveRequest would replace.
	ClashingName string
}

// InteractionResponse is a policy's answer. The zero value means "unhandled":
// the engine applies its default (abort) strategy (SPEC §3.2).
type InteractionResponse struct {
	// Choice is the continuation to select.
	Choice InteractionChoice
	// Password supplies the document password for InteractionPassword or
	// the network password for InteractionAuthenticate.
	Password string
	// Username supplies the account name for InteractionAuthenticate.
	Username string
}

// InteractionChoice selects a UNO interaction continuation.
type InteractionChoice uint8

const (
	InteractionDefault InteractionChoice = iota // unhandled → engine default (abort)
	InteractionApprove
	InteractionDisapprove
	InteractionAbort
	InteractionRetry
	InteractionPassword
	InteractionAuthenticate
)

// InteractionHandler is the public strategy interface. Implementations receive
// one event per reverse callback and return a programmatic answer. Callbacks
// are counted against the task deadline; do not block indefinitely.
type InteractionHandler interface {
	Handle(ctx context.Context, ev InteractionEvent) InteractionResponse
}

// InteractionHandlerFunc adapts a function to InteractionHandler.
type InteractionHandlerFunc func(ctx context.Context, ev InteractionEvent) InteractionResponse

func (f InteractionHandlerFunc) Handle(ctx context.Context, ev InteractionEvent) InteractionResponse {
	return f(ctx, ev)
}

// Built-in policies exported for SDK and CLI use. Each wraps an internal policy
// and implements the public InteractionHandler interface.

// AbortAllInteractionHandler aborts every request (v1.0 default semantics).
type AbortAllInteractionHandler struct{ inner interaction.AbortAllHandler }

func (h AbortAllInteractionHandler) Handle(ctx context.Context, ev InteractionEvent) InteractionResponse {
	r := h.inner.Handle(ctx, toInternalEvent(ev))
	return fromInternalResponse(r)
}

// ObserveInteractionHandler records events (Events returns them) and aborts.
type ObserveInteractionHandler struct{ inner interaction.ObserveHandler }

// NewObserveInteractionHandler builds an interaction policy that records every
// event and aborts.
func NewObserveInteractionHandler() *ObserveInteractionHandler {
	return &ObserveInteractionHandler{}
}

func (h *ObserveInteractionHandler) Handle(ctx context.Context, ev InteractionEvent) InteractionResponse {
	r := h.inner.Handle(ctx, toInternalEvent(ev))
	return fromInternalResponse(r)
}

// Events returns a copy of the observed events (safe for concurrent reads).
func (h *ObserveInteractionHandler) Events() []InteractionEvent {
	internal := h.inner.Events()

	out := make([]InteractionEvent, 0, len(internal))
	for _, ev := range internal {
		out = append(out, toPublicEvent(ev))
	}
	return out
}

// PasswordAwareInteractionHandler answers password requests and detects
// PASSWORD_REENTER as a wrong password.
type PasswordAwareInteractionHandler struct {
	inner interaction.PasswordAwareHandler
}

// NewPasswordAwareInteractionHandler builds a policy that answers password
// requests with password and aborts everything else.
func NewPasswordAwareInteractionHandler(password string) *PasswordAwareInteractionHandler {
	return &PasswordAwareInteractionHandler{inner: interaction.PasswordAwareHandler{Password: password}}
}

func (h PasswordAwareInteractionHandler) Handle(ctx context.Context, ev InteractionEvent) InteractionResponse {
	r := h.inner.Handle(ctx, toInternalEvent(ev))
	return fromInternalResponse(r)
}

// handlerAdapter bridges the public InteractionHandler to the internal interaction.Policy.
type handlerAdapter struct{ h InteractionHandler }

func (a handlerAdapter) Handle(ctx context.Context, ev interaction.Event) interaction.Response {
	out := a.h.Handle(ctx, toPublicEvent(ev))
	return interaction.Response{
		Choice:   toInternalChoice(out.Choice),
		Password: out.Password,
		Username: out.Username,
	}
}

// toInternalEvent converts a public event to the internal policy event.
func toInternalEvent(ev InteractionEvent) interaction.Event {
	return interaction.Event{
		Type:          ev.Type,
		Document:      ev.Document,
		Mode:          ev.Mode,
		Continuations: slices.Clone(ev.Continuations),
		Host:          ev.Host, CertificateValidity: ev.CertificateValidity, ClashingName: ev.ClashingName,
	}
}

// toPublicEvent converts an internal policy event to the public event.
func toPublicEvent(ev interaction.Event) InteractionEvent {
	return InteractionEvent{
		Type:          ev.Type,
		Document:      ev.Document,
		Mode:          ev.Mode,
		Continuations: slices.Clone(ev.Continuations),
		Host:          ev.Host, CertificateValidity: ev.CertificateValidity, ClashingName: ev.ClashingName,
	}
}

func fromInternalResponse(r interaction.Response) InteractionResponse {
	return InteractionResponse{Choice: fromInternalChoice(r.Choice), Password: r.Password, Username: r.Username}
}

// toInternalChoice maps a public InteractionChoice to the internal policy
// choice. Both enums are currently in lockstep numerically, but the explicit
// switch keeps an internal reorder from silently mis-mapping the public API.
// An unrecognized value degrades to the unhandled default (abort).
func toInternalChoice(c InteractionChoice) interaction.Choice {
	switch c {
	case InteractionDefault:
		return interaction.ChoiceDefault
	case InteractionApprove:
		return interaction.ChoiceApprove
	case InteractionDisapprove:
		return interaction.ChoiceDisapprove
	case InteractionAbort:
		return interaction.ChoiceAbort
	case InteractionRetry:
		return interaction.ChoiceRetry
	case InteractionPassword:
		return interaction.ChoicePassword
	case InteractionAuthenticate:
		return interaction.ChoiceAuthenticate
	default:
		return interaction.ChoiceDefault
	}
}

// fromInternalChoice maps an internal policy choice to the public
// InteractionChoice; see toInternalChoice for why the mapping is explicit.
func fromInternalChoice(c interaction.Choice) InteractionChoice {
	switch c {
	case interaction.ChoiceDefault:
		return InteractionDefault
	case interaction.ChoiceApprove:
		return InteractionApprove
	case interaction.ChoiceDisapprove:
		return InteractionDisapprove
	case interaction.ChoiceAbort:
		return InteractionAbort
	case interaction.ChoiceRetry:
		return InteractionRetry
	case interaction.ChoicePassword:
		return InteractionPassword
	case interaction.ChoiceAuthenticate:
		return InteractionAuthenticate
	default:
		return InteractionDefault
	}
}

// toInternalPolicy adapts a public InteractionHandler to the internal policy
// interface. A nil handler maps to a nil policy so the engine keeps its default.
func toInternalPolicy(h InteractionHandler) interaction.Policy {
	if h == nil {
		return nil
	}
	return handlerAdapter{h: h}
}
