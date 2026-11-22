// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package loconvert

import (
	"context"
	"testing"

	"github.com/chaunsin/go-libreoffice-convert/internal/interaction"
)

func TestInteractionHandlerOption(t *testing.T) {
	h := InteractionHandlerFunc(func(_ context.Context, ev InteractionEvent) InteractionResponse {
		return InteractionResponse{Choice: InteractionPassword, Password: "secret"}
	})

	req := &Request{
		InputPath:    "in.docx",
		OutputPath:   "out.pdf",
		OutputFormat: "pdf",
		Options:      map[string]any{"interactionHandler": h},
	}

	er, err := toConverterRequest(req)
	if err != nil {
		t.Fatalf("toConverterRequest: %v", err)
	}

	if er.InteractionHandler == nil {
		t.Fatal("request-level interactionHandler not applied")
	}

	// Wrong type is rejected.
	req.Options["interactionHandler"] = "not a handler"
	if _, err := toConverterRequest(req); err == nil {
		t.Fatal("non-InteractionHandler option value accepted")
	}
}

func TestInteractionHandlerAdapter(t *testing.T) {
	h := InteractionHandlerFunc(func(_ context.Context, ev InteractionEvent) InteractionResponse {
		if ev.Type != "com.sun.star.task.DocumentPasswordRequest2" || ev.Mode != "PASSWORD_REENTER" {
			t.Errorf("event = %+v", ev)
		}
		return InteractionResponse{Choice: InteractionPassword, Password: "s3cret"}
	})
	p := toInternalPolicy(h)

	resp := p.Handle(context.Background(), interaction.Event{
		Type: "com.sun.star.task.DocumentPasswordRequest2",
		Mode: "PASSWORD_REENTER",
	})
	if resp.Choice != interaction.ChoicePassword || resp.Password != "s3cret" {
		t.Fatalf("response = %+v", resp)
	}
}

func TestWithInteractionHandlerPreservedAcrossWithConfig(t *testing.T) {
	h := InteractionHandlerFunc(func(context.Context, InteractionEvent) InteractionResponse {
		return InteractionResponse{}
	})

	var cfg Config
	WithInteractionHandler(h)(&cfg)
	WithConfig(Config{Mode: ModeRemote})(&cfg)

	if cfg.interactionHandler == nil {
		t.Fatal("interaction handler dropped by WithConfig")
	}
}

func TestBuiltinInteractionHandlers(t *testing.T) {
	passwordEvent := InteractionEvent{
		Type:          "com.sun.star.task.DocumentPasswordRequest2",
		Document:      "file:///doc.odt",
		Mode:          "PASSWORD_ENTER",
		Continuations: []string{"com.sun.star.task.XInteractionAbort", "com.sun.star.task.XInteractionPassword"},
	}
	reenter := InteractionEvent{Type: passwordEvent.Type, Mode: "PASSWORD_REENTER"}
	other := InteractionEvent{Type: "com.sun.star.task.ErrorCodeRequest"}

	if got := (AbortAllInteractionHandler{}).Handle(context.Background(), passwordEvent); got.Choice != InteractionAbort {
		t.Fatalf("AbortAll: %+v", got)
	}

	observer := &ObserveInteractionHandler{}
	for _, ev := range []InteractionEvent{passwordEvent, reenter} {
		if got := observer.Handle(context.Background(), ev); got.Choice != InteractionAbort {
			t.Fatalf("Observe: %+v", got)
		}
	}

	events := observer.Events()
	if len(events) != 2 || events[0].Type != passwordEvent.Type || events[1].Mode != "PASSWORD_REENTER" {
		t.Fatalf("observed = %+v", events)
	}
	// Events returns a copy: mutating it must not affect the handler.
	events[0].Type = "mutated"
	if observer.Events()[0].Type == "mutated" {
		t.Fatal("Events did not return a copy")
	}

	aware := NewPasswordAwareInteractionHandler("s3cret")
	if got := aware.Handle(context.Background(), passwordEvent); got.Choice != InteractionPassword || got.Password != "s3cret" {
		t.Fatalf("PasswordAware enter: %+v", got)
	}

	if got := aware.Handle(context.Background(), reenter); got.Choice != InteractionAbort {
		t.Fatalf("PasswordAware reenter: %+v", got)
	}

	if got := aware.Handle(context.Background(), other); got.Choice != InteractionAbort {
		t.Fatalf("PasswordAware other: %+v", got)
	}
}

func TestInteractionEventConversion(t *testing.T) {
	in := InteractionEvent{
		Type: "T", Document: "D", Mode: "PASSWORD_ENTER",
		Continuations: []string{"a", "b"},
	}

	round := toPublicEvent(toInternalEvent(in))
	if round.Type != in.Type || round.Document != in.Document || round.Mode != in.Mode ||
		len(round.Continuations) != 2 || round.Continuations[0] != "a" {
		t.Fatalf("round trip = %+v", round)
	}

	// Event conversion must not alias the caller's slice.
	internalEv := toInternalEvent(in)

	internalEv.Continuations[0] = "changed"
	if in.Continuations[0] != "a" {
		t.Fatal("toInternalEvent aliased the caller's Continuations")
	}

	if toInternalPolicy(nil) != nil {
		t.Fatal("nil handler must map to a nil policy")
	}

	if got := fromInternalResponse(interaction.Response{Choice: interaction.ChoiceRetry}); got.Choice != InteractionRetry {
		t.Fatalf("response = %+v", got)
	}

	if got := InteractionHandlerFunc(func(_ context.Context, _ InteractionEvent) InteractionResponse {
		return InteractionResponse{Choice: InteractionApprove}
	}).Handle(context.Background(), in); got.Choice != InteractionApprove {
		t.Fatalf("func adapter = %+v", got)
	}
}
