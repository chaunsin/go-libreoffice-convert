// Copyright (c) 2024-2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package standalone

import (
	"fmt"
	"net"
)

// allocPort reserves a free loopback port. A port race is recovered by the
// engine's UNO-handshake verification, not by port probing alone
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
