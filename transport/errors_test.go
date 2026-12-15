// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package transport

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

type customError struct {
	detail string
}

func (e *customError) Error() string {
	return e.detail
}

func TestErrorsSentinels(t *testing.T) {
	sentinels := []struct {
		name string
		err  error
		want string
	}{
		{"ErrSSHAuth", ErrSSHAuth, "transport: ssh authentication failed"},
		{"ErrSSHHostKey", ErrSSHHostKey, "transport: ssh host key verification failed"},
		{"ErrSSHForward", ErrSSHForward, "transport: ssh forwarding failed"},
		{"ErrConfig", ErrConfig, "transport: invalid configuration"},
	}

	for _, tc := range sentinels {
		t.Run(tc.name, func(t *testing.T) {
			if tc.err == nil {
				t.Fatalf("%s is nil", tc.name)
			}

			if tc.err.Error() != tc.want {
				t.Fatalf("expected error string %q, got %q", tc.want, tc.err.Error())
			}
		})
	}
}

func TestChainFormatting(t *testing.T) {
	sentinel := ErrSSHForward
	cause := errors.New("remote port 2002 connection refused")
	c := chain{sentinel: sentinel, cause: cause}

	got := c.Error()

	want := sentinel.Error() + ": " + cause.Error()
	if got != want {
		t.Fatalf("expected formatted string %q, got %q", want, got)
	}

	if !strings.HasPrefix(got, "transport: ssh forwarding failed: ") {
		t.Fatalf("expected prefix 'transport: ssh forwarding failed: ', got %q", got)
	}
}

func TestChainUnwrapAndErrorsIs(t *testing.T) {
	sentinel := ErrSSHAuth
	cause := errors.New("bad publickey")
	unrelated := errors.New("unrelated error")

	c := chain{sentinel: sentinel, cause: cause}

	// Unwrap returns both branches.
	unwrapped := c.Unwrap()
	if len(unwrapped) != 2 {
		t.Fatalf("expected 2 unwrapped errors, got %d", len(unwrapped))
	}

	if !errors.Is(unwrapped[0], sentinel) || !errors.Is(unwrapped[1], cause) {
		t.Fatalf("unexpected unwrapped errors: %#v", unwrapped)
	}

	// errors.Is matches sentinel
	if !errors.Is(c, sentinel) {
		t.Fatalf("expected errors.Is to match sentinel %v", sentinel)
	}

	// errors.Is matches cause
	if !errors.Is(c, cause) {
		t.Fatalf("expected errors.Is to match cause %v", cause)
	}

	// errors.Is does not match unrelated
	if errors.Is(c, unrelated) {
		t.Fatalf("errors.Is should not match unrelated error")
	}
}

func TestChainErrorsAs(t *testing.T) {
	sentinel := ErrSSHHostKey
	cause := &customError{detail: "fingerprint mismatch: SHA256:abc"}
	c := chain{sentinel: sentinel, cause: cause}

	var target *customError
	if !errors.As(c, &target) {
		t.Fatalf("expected errors.As to find *customError in chain")
	}

	if target == nil || target.detail != "fingerprint mismatch: SHA256:abc" {
		t.Fatalf("unexpected target value: %#v", target)
	}

	// Wrap in an outer fmt.Errorf to ensure deeper traversal works.
	wrapped := fmt.Errorf("outer wrapper: %w", c)

	if _, ok := errors.AsType[*customError](wrapped); !ok {
		t.Fatalf("expected errors.As to find *customError in nested wrapped error")
	}

	if !errors.Is(wrapped, ErrSSHHostKey) {
		t.Fatalf("expected nested wrapped error to match ErrSSHHostKey")
	}
}
