// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package standalone

import (
	"fmt"
	"net"
)

// allocPort reserves a free loopback port by briefly listening on 127.0.0.1:0
// and reading the kernel-assigned port. The listener must be closed before
// soffice can bind, leaving a TOCTOU window between that close and soffice's
// bind in which a local process able to bind loopback can seize the port and
// answer in LibreOffice's place.
//
// This is an accepted residual risk on shared hosts. LibreOffice opens its own
// acceptor, so the live listener cannot be handed over (no fd passing, and
// SO_REUSEPORT load-balances rather than transfers ownership), and TCP loopback
// exposes no peer credentials that would prove which PID is listening.
// Detection comes later from the engine's UNO handshake: waitReady only proves
// something is listening, whereas URP negotiation and resolution of the
// StarOffice.ComponentContext fail against a squatter that does not speak URP.
// A local attacker that implements URP can still impersonate LibreOffice
// (design.md §6.6).
func allocPort() (int, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, fmt.Errorf("standalone: allocate port: %w", err)
	}
	defer func() { _ = l.Close() }()

	addr, ok := l.Addr().(*net.TCPAddr)
	if !ok {
		return 0, fmt.Errorf("standalone: allocate port: unexpected address type %T", l.Addr())
	}

	return addr.Port, nil
}

func endpoint(port int) string {
	return fmt.Sprintf("127.0.0.1:%d", port)
}
