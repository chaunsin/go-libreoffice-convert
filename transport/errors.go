// Copyright (c) 2024-2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package transport

import "errors"

// Connection-layer sentinel errors (design.md §3.5). Protocol-layer errors
// (URP handshake, UNO object references) belong to the bridge, never here.
// Every transport error wraps its original cause so errors.Is / errors.As
// keep working across the boundary.
var (
	// ErrSSHAuth reports SSH user authentication failure.
	ErrSSHAuth = errors.New("transport: ssh authentication failed")
	// ErrSSHHostKey reports SSH server host key verification failure.
	ErrSSHHostKey = errors.New("transport: ssh host key verification failed")
	// ErrSSHForward reports the SSH server refused the forwarded channel.
	ErrSSHForward = errors.New("transport: ssh forwarding failed")
	// ErrConfig reports an invalid transport configuration.
	ErrConfig = errors.New("transport: invalid configuration")
)

// chain links a transport sentinel and the original cause so errors.Is /
// errors.As traverse both branches. It replaces a dual-%w fmt.Errorf, which
// the repository's errorlint configuration forbids.
type chain struct {
	sentinel error
	cause    error
}

func (c chain) Error() string { return c.sentinel.Error() + ": " + c.cause.Error() }

func (c chain) Unwrap() []error { return []error{c.sentinel, c.cause} }
