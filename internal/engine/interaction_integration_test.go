// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package engine

// End-to-end M6b/M6c integration: an injected interaction policy drives LO's
// reverse callback during load. Gated by LO_TEST_ENDPOINT.

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/chaunsin/go-libreoffice-convert/internal/interaction"
)

// recordingPolicy answers password requests and records the events it saw.
type recordingPolicy struct {
	password string
	events   []interaction.Event
}

func (p *recordingPolicy) Handle(_ context.Context, ev interaction.Event) interaction.Response {
	p.events = append(p.events, ev)
	if interaction.IsPasswordEvent(ev.Type) {
		if ev.Mode == "PASSWORD_REENTER" {
			return interaction.Response{Choice: interaction.ChoiceAbort}
		}
		return interaction.Response{Choice: interaction.ChoicePassword, Password: p.password}
	}
	return interaction.Response{Choice: interaction.ChoiceAbort}
}

// TestIntegrationInteractionPasswordPath loads an encrypted ODT with a
// PasswordAware policy injected on the request. The handler is exported, LO
// calls back, and the policy supplies the password — proving the full reverse
// channel works end to end through the converter (AC-031 / AC-036).
func TestIntegrationInteractionPasswordPath(t *testing.T) {
	endpoint := testEndpoint(t)
	dir := t.TempDir()
	odf := filepath.Join(dir, "interaction.odt")
	newEncryptedFixtureWith(t, endpoint, odf, pwdODF, "writer8")

	policy := &recordingPolicy{password: pwdODF}
	c := newConverterForTestWithPolicy(t, policy)

	ctx, cancel := convertCtx()
	defer cancel()

	out := filepath.Join(dir, "out.pdf")
	req := encryptedRequest(odf, out, "") // no load property password; policy answers
	req.InteractionHandler = policy

	res, err := c.Convert(ctx, req)
	if err != nil || res.Err != nil {
		t.Fatalf("convert via interaction policy: err=%v res.Err=%v", err, res.Err)
	}

	assertPDF(t, out)

	if len(policy.events) == 0 {
		t.Fatal("policy saw no interaction events")
	}

	found := false

	for _, ev := range policy.events {
		if interaction.IsPasswordEvent(ev.Type) {
			found = true
		}
	}

	if !found {
		t.Fatalf("no password request among events: %+v", policy.events)
	}

	t.Logf("interaction events: %+v", policy.events)
}

// TestIntegrationInteractionWrongPassword injects a wrong password via policy
// and asserts the failure classifies as ErrWrongPassword (the new public code,
// AC-038). The handler observes PASSWORD_REENTER / repeated request.
func TestIntegrationInteractionWrongPassword(t *testing.T) {
	endpoint := testEndpoint(t)
	dir := t.TempDir()
	odf := filepath.Join(dir, "interaction-wrong.odt")
	newEncryptedFixtureWith(t, endpoint, odf, pwdODF, "writer8")

	policy := &recordingPolicy{password: "definitely-wrong"}
	c := newConverterForTestWithPolicy(t, policy)

	ctx, cancel := convertCtx()
	defer cancel()

	out := filepath.Join(dir, "out.pdf")
	req := encryptedRequest(odf, out, "")
	req.InteractionHandler = policy

	_, err := c.Convert(ctx, req)
	if err == nil {
		t.Fatal("expected failure with wrong password")
	}

	if !errors.Is(err, ErrWrongPassword) {
		t.Fatalf("err = %v, want ErrWrongPassword", err)
	}

	t.Logf("wrong-password events: %+v", policy.events)
}

// newConverterForTestWithPolicy builds a converter with a config-level policy;
// the per-request field overrides it in the tests above.
func newConverterForTestWithPolicy(t *testing.T, p interaction.Policy) *Converter {
	t.Helper()
	endpoint := testEndpoint(t)

	c, err := New(
		WithEndpoint(endpoint),
		WithLogger(testLogger()),
		WithInteractionHandler(p),
	)
	if err != nil {
		t.Fatalf("New converter with policy: %v", err)
	}

	t.Cleanup(func() { _ = c.Close() })
	return c
}
