// Copyright (c) 2024-2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"github.com/chaunsin/go-libreoffice-convert/internal/urp"
)

func urpBool(v bool) urp.Any {
	return urp.Any{Type: urp.TypeBoolean, Value: v}
}

func urpShort(v int16) urp.Any {
	return urp.Any{Type: urp.TypeShort, Value: v}
}

func urpString(v string) urp.Any { return urp.Any{Type: urp.TypeString, Value: v} }
