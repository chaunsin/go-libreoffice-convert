// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	loconvert "github.com/chaunsin/go-libreoffice-convert"
)

func TestInteractionPolicyValues(t *testing.T) {
	cases := []struct {
		name string
		want loconvert.InteractionChoice
	}{
		{"", loconvert.InteractionPassword},
		{"password", loconvert.InteractionPassword},
		{"abort", loconvert.InteractionAbort},
		{"observe", loconvert.InteractionAbort},
	}
	ev := loconvert.InteractionEvent{
		Type: "com.sun.star.task.DocumentPasswordRequest2",
		Mode: "PASSWORD_ENTER",
	}

	for _, tc := range cases {
		h, err := interactionPolicy(tc.name, "secret")
		if err != nil {
			t.Fatalf("%q: %v", tc.name, err)
		}

		if got := h.Handle(t.Context(), ev); got.Choice != tc.want {
			t.Fatalf("%q: choice = %v, want %v", tc.name, got.Choice, tc.want)
		}
	}

	if _, err := interactionPolicy("unknown", "secret"); err == nil {
		t.Fatal("unknown policy accepted")
	}
}

func TestParseInteractionPolicy(t *testing.T) {
	for _, tc := range []struct{ name, want string }{
		{"", "password"},
		{"password", "password"},
		{"abort", "abort"},
		{"observe", "observe"},
	} {
		got, err := parseInteractionPolicy(tc.name)
		if err != nil || got != tc.want {
			t.Fatalf("parseInteractionPolicy(%q) = %q, %v; want %q", tc.name, got, err, tc.want)
		}
	}

	if _, err := parseInteractionPolicy("unknown"); err == nil || !strings.Contains(err.Error(), "unknown interaction policy") {
		t.Fatalf("parseInteractionPolicy(unknown) error = %v", err)
	}
}

func TestWriteInteractionLogRedactsPasswords(t *testing.T) {
	path := filepath.Join(t.TempDir(), "interaction.log")

	observer := &loconvert.ObserveInteractionHandler{}
	observer.Handle(t.Context(), loconvert.InteractionEvent{
		Type:          "com.sun.star.task.DocumentPasswordRequest2",
		Document:      "file:///secret.odt",
		Mode:          "PASSWORD_ENTER",
		Continuations: []string{"com.sun.star.task.XInteractionAbort"},
	})

	// A password must never be written: the observer's event has no such field,
	// and the log only serializes the de-identified fields.
	aware := loconvert.NewPasswordAwareInteractionHandler("top-secret")
	if err := writeInteractionLog("", aware); err != nil {
		t.Fatalf("empty path: %v", err)
	}

	if err := writeInteractionLog(path, aware); err != nil {
		t.Fatalf("non-observer: %v", err)
	}

	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("non-observer policy must not create a log file")
	}

	if err := writeInteractionLog(path, observer); err != nil {
		t.Fatalf("writeInteractionLog: %v", err)
	}

	data, err := os.ReadFile(path) //nolint:gosec // path is a t.TempDir output
	if err != nil {
		t.Fatal(err)
	}

	text := string(data)
	for _, want := range []string{
		"type=com.sun.star.task.DocumentPasswordRequest2", "mode=PASSWORD_ENTER",
		"document=file:///secret.odt", "continuations=com.sun.star.task.XInteractionAbort",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("log missing %q: %s", want, text)
		}
	}

	if strings.Contains(text, "password=") || strings.Contains(text, "top-secret") {
		t.Fatalf("log leaked a credential: %s", text)
	}
}

func TestWriteInteractionLogPermissionsAndErrors(t *testing.T) {
	path := filepath.Join(t.TempDir(), "interaction.log")

	observer := &loconvert.ObserveInteractionHandler{}
	observer.Handle(t.Context(), loconvert.InteractionEvent{
		Type: "com.sun.star.task.DocumentPasswordRequest2",
		Mode: "PASSWORD_ENTER",
	})

	if err := writeInteractionLog(path, observer); err != nil {
		t.Fatalf("writeInteractionLog: %v", err)
	}

	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}

	if got := info.Mode().Perm(); got != 0o600 {
		t.Fatalf("log permissions = %04o, want 0600", got)
	}

	// A directory cannot be truncated as a log file; the error must surface
	// to the caller so the CLI can report a failed --interaction-log.
	if err := writeInteractionLog(filepath.Dir(path), observer); err == nil {
		t.Fatal("writeInteractionLog accepted a directory as its output")
	}
}

func TestWarnUnusedInteractionLog(t *testing.T) {
	stderr := captureStderr(t, func() {
		warnUnusedInteractionLog("events.log", "password")
	})
	if !strings.Contains(stderr, "--interaction-log is only written with --interaction-policy=observe") {
		t.Fatalf("stderr = %q, want the unused-log warning", stderr)
	}

	for _, tc := range []struct{ path, policy string }{
		{"", "password"},
		{"events.log", "observe"},
	} {
		got := captureStderr(t, func() { warnUnusedInteractionLog(tc.path, tc.policy) })
		if got != "" {
			t.Fatalf("warnUnusedInteractionLog(%q, %q) = %q, want no output", tc.path, tc.policy, got)
		}
	}
}

func TestWriteInteractionLogTightensExistingPermissions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "interaction.log")
	if err := os.WriteFile(path, []byte("old contents"), 0o644); err != nil { //nolint:gosec // deliberately seed a world-readable log to test tightening
		t.Fatalf("seed log: %v", err)
	}

	observer := &loconvert.ObserveInteractionHandler{}
	observer.Handle(t.Context(), loconvert.InteractionEvent{
		Type: "com.sun.star.task.DocumentPasswordRequest2",
		Mode: "PASSWORD_ENTER",
	})

	if err := writeInteractionLog(path, observer); err != nil {
		t.Fatalf("writeInteractionLog: %v", err)
	}

	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}

	if got := info.Mode().Perm(); got != 0o600 {
		t.Fatalf("existing log permissions = %04o, want 0600", got)
	}
}
