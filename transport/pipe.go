// Copyright (c) 2026-2027 chaunsin
// SPDX-License-Identifier: Apache-2.0

package transport

import (
	"context"
	"fmt"
	"net"
	"strings"
)

// PipeTransport connects to a local LibreOffice UNO pipe acceptor.
type PipeTransport struct{}

// DialContext accepts the network "pipe" and a LibreOffice pipe name.
func (*PipeTransport) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	if network != "pipe" || !ValidPipeName(address) {
		return nil, fmt.Errorf("%w: expected a local LibreOffice pipe name", ErrConfig)
	}
	return dialPipe(ctx, address)
}

// ValidPipeName checks the portable, single-component subset of local UNO
// pipe names. The length cap leaves space for the runtime prefix and path.
func ValidPipeName(name string) bool {
	const allowed = "0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ_-."
	return name != "" && len(name) <= 64 && strings.Trim(name, ".") != "" &&
		!strings.ContainsFunc(name, func(c rune) bool { return !strings.ContainsRune(allowed, c) })
}
