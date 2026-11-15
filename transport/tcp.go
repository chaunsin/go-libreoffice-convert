// Copyright (c) 2024-2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package transport

import (
	"context"
	"fmt"
	"net"
)

// TCPTransport dials plain TCP connections with the standard library. It is
// the default for Standalone loopback and explicitly trusted networks; it is
// never the default for Remote (design.md §8.5).
type TCPTransport struct {
	Dialer *net.Dialer
}

// NewTCP returns a TCPTransport with a zero-value dialer.
func NewTCP() *TCPTransport {
	return &TCPTransport{Dialer: &net.Dialer{}}
}

// DialContext implements Transport. The returned connection is the raw
// net.Conn; the caller (UNO client) owns it and must Close it.
func (t *TCPTransport) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	conn, err := t.Dialer.DialContext(ctx, network, address)
	if err != nil {
		return nil, fmt.Errorf("transport: tcp dial %s: %w", address, err)
	}
	return conn, nil
}
