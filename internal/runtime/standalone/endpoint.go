// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package standalone

import (
	"fmt"
	"net"
)

// allocPort reserves a free loopback port. The listener must be closed before
// soffice can bind the port, leaving a TOCTOU window in which a local process
// could seize the port and impersonate LibreOffice. Handing the live listener
// to soffice is impossible (it binds its own socket), so this is an accepted
// risk on shared hosts; the UNO handshake only filters non-URP impostors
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
