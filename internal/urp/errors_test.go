// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package urp

import (
	"errors"
	"testing"
)

func TestMarkProtocol(t *testing.T) {
	if got := MarkProtocol(nil); got != nil {
		t.Fatalf("MarkProtocol(nil) = %v", got)
	}

	cause := errors.New("malformed reply")
	marked := MarkProtocol(cause)

	if got := marked.Error(); got != cause.Error() {
		t.Fatalf("Error() = %q, want %q", got, cause.Error())
	}

	if !errors.Is(marked, ErrProtocol) {
		t.Fatal("marked error does not carry ErrProtocol")
	}

	if !errors.Is(marked, cause) {
		t.Fatal("marked error lost its cause")
	}

	if again := MarkProtocol(marked); !errors.Is(again, marked) {
		t.Fatalf("MarkProtocol double-wrapped: %v", again)
	}
}
