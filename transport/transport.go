// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

// Package transport establishes the net.Conn that the UNO bridge consumes
// (docs/design.md §3). It knows nothing about UNO/URP: an implementation only
// dials a target and returns a standard connection. The bridge never learns
// whether the connection came from TCP, an SSH tunnel or a custom transport.
package transport

import (
	"context"
	"fmt"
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
	_ Transport = (*PipeTransport)(nil)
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
	dialer := t.Dialer
	if dialer == nil {
		dialer = &net.Dialer{}
	}

	conn, err := dialer.DialContext(ctx, network, address)
	if err != nil {
		return nil, fmt.Errorf("transport: tcp dial %s: %w", address, err)
	}
	return conn, nil
}
