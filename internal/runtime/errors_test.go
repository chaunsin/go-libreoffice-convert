// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package runtime

import (
	"errors"
	"fmt"
	"testing"

	"github.com/chaunsin/go-libreoffice-convert/internal/platform"
)

func TestIsNotFound(t *testing.T) {
	if !IsNotFound(fmt.Errorf("start: %w", platform.ErrNotFound)) {
		t.Fatal("wrapped executable-not-found was not detected")
	}

	if IsNotFound(errors.New("some other failure")) {
		t.Fatal("unrelated error reported as not-found")
	}
}
