// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"fmt"
	"os"
	"strings"

	loconvert "github.com/chaunsin/go-libreoffice-convert"
)

// parseInteractionPolicy validates and normalizes a --interaction-policy
// value. The empty string maps to "password" (the default).
func parseInteractionPolicy(name string) (string, error) {
	switch name {
	case "", "password":
		return "password", nil
	case "abort":
		return "abort", nil
	case "observe":
		return "observe", nil
	default:
		return "", fmt.Errorf("unknown interaction policy %q (want observe|abort|password)", name)
	}
}

// interactionPolicy maps a --interaction-policy value to a built-in policy.
// "password" (the default) supplies the requested password to LO and detects
// PASSWORD_REENTER; "observe" records events (written by writeInteractionLog)
// and aborts; "abort" always aborts. An unknown value is a usage error.
func interactionPolicy(name, password string) (loconvert.InteractionHandler, error) {
	policy, err := parseInteractionPolicy(name)
	if err != nil {
		return nil, err
	}

	switch policy {
	case "abort":
		return loconvert.AbortAllInteractionHandler{}, nil
	case "observe":
		return loconvert.NewObserveInteractionHandler(), nil
	default:
		return loconvert.NewPasswordAwareInteractionHandler(password), nil
	}
}

// warnUnusedInteractionLog reports an explicitly requested log that the chosen
// policy will never populate. It is a warning rather than a usage error so
// existing scripts keep working, but the operator learns why no file appeared.
func warnUnusedInteractionLog(path, policy string) {
	if path == "" || policy == "observe" {
		return
	}

	_, _ = fmt.Fprintf(os.Stderr,
		"lo-convert: --interaction-log is only written with --interaction-policy=observe; ignoring %q\n", path)
}

// writeInteractionLog writes the observed events (de-identified) to path. It is
// a no-op when the policy is not an observer or path is empty. The log never
// contains a password (SPEC §7.3).
func writeInteractionLog(path string, h loconvert.InteractionHandler) error {
	if path == "" {
		return nil
	}

	obs, ok := h.(*loconvert.ObserveInteractionHandler)
	if !ok {
		return nil
	}

	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600) //nolint:gosec // path is user-supplied CLI output
	if err != nil {
		return fmt.Errorf("interaction log: %w", err)
	}

	defer func() { _ = f.Close() }()

	// O_CREATE's mode applies only to new files. Tighten a pre-existing log too,
	// otherwise an old world-readable file would keep receiving document paths.
	if err := f.Chmod(0o600); err != nil {
		return fmt.Errorf("interaction log chmod: %w", err)
	}

	for _, ev := range obs.Events() {
		var b strings.Builder
		fmt.Fprintf(&b, "type=%s mode=%s document=%s continuations=%s\n",
			ev.Type, ev.Mode, ev.Document, strings.Join(ev.Continuations, ","))

		if _, err := f.WriteString(b.String()); err != nil {
			return fmt.Errorf("interaction log write: %w", err)
		}
	}
	return nil
}
