// Copyright (c) 2026-2027 chaunsin
// SPDX-License-Identifier: Apache-2.0

package transport

import (
	"errors"
	"strings"
	"testing"
)

func TestValidPipeName(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want bool
	}{
		{"single char", "a", true},
		{"max length 64", strings.Repeat("a", 64), true},
		{"letters digits and allowed punctuation", "Office_Pipe-1.x", true},
		{"mixed case", "FooBar", true},
		{"empty", "", false},
		{"over length 65", strings.Repeat("a", 65), false},
		{"single dot", ".", false},
		{"double dot", "..", false},
		{"only dots", "...", false},
		{"slash", "a/b", false},
		{"backslash", `a\b`, false},
		{"space", "a b", false},
		{"newline", "pipe\n", false},
		{"nul byte", "a\x00b", false},
		{"non-ascii", "管道", false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ValidPipeName(tc.in); got != tc.want {
				t.Errorf("ValidPipeName(%q) = %v, want %v", tc.in, got, tc.want)
			}
		})
	}
}

func TestPipeTransportDialValidation(t *testing.T) {
	cases := []struct {
		name    string
		network string
		address string
	}{
		{"wrong network tcp", "tcp", "valid_pipe"},
		{"empty network", "", "valid_pipe"},
		{"empty pipe name", "pipe", ""},
		{"pipe name with slash", "pipe", "bad/name"},
		{"dot pipe name", "pipe", "."},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tr := &PipeTransport{}

			conn, err := tr.DialContext(t.Context(), tc.network, tc.address)
			if conn != nil {
				_ = conn.Close()

				t.Fatalf("DialContext(%q, %q) returned non-nil conn, want nil", tc.network, tc.address)
			}

			if !errors.Is(err, ErrConfig) {
				t.Fatalf("DialContext(%q, %q) err = %v, want ErrConfig", tc.network, tc.address, err)
			}
		})
	}
}
