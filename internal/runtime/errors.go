// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package runtime

import (
	"errors"

	"github.com/chaunsin/go-libreoffice-convert/internal/platform"
)

// IsNotFound reports whether err means no LibreOffice executable could be
// located. It keeps the platform sentinel behind the runtime boundary so the
// public SDK does not import an OS-specific internal package.
func IsNotFound(err error) bool {
	return errors.Is(err, platform.ErrNotFound)
}
