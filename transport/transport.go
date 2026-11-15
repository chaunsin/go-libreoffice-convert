// Copyright (c) 2024-2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

// Package transport establishes the net.Conn that the UNO bridge consumes
// (docs/design.md §3). It knows nothing about UNO/URP: an implementation only
// dials a target and returns a standard connection. The bridge never learns
// whether the connection came from TCP, an SSH tunnel or a custom transport.
package transport

import (
	"context"
	"net"
)

// Transport establishes a communication channel to a target and returns it as
// a standard net.Conn. The interface deliberately exposes only connection
// establishment: no SSH, TLS, authentication or certificate methods leak into
// the UNO bridge (design.md §3.2).
type Transport interface {
	DialContext(ctx context.Context, network, address string) (net.Conn, error)
}

var (
	_ Transport = (*TCPTransport)(nil)
	_ Transport = (*SSHTransport)(nil)
)
