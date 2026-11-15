// Copyright (c) 2024-2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package transport

import (
	"fmt"
	"time"
)

// SSHConfig configures an SSHTransport (design.md §4.3). v1.0 uses public-key
// authentication only; password authentication is deliberately not offered,
// and host-key verification is mandatory (no InsecureIgnoreHostKey).
type SSHConfig struct {
	// Address is the SSH server endpoint, e.g. "lo.example.com:22".
	Address string
	// User is the dedicated SSH account used for TCP forwarding.
	User string
	// PrivateKeyPath points at the SSH private key file.
	PrivateKeyPath string
	// PrivateKeyPassphrase optionally decrypts an encrypted private key.
	PrivateKeyPassphrase []byte
	// KnownHostsPath points at the OpenSSH known_hosts file used to verify
	// the server host key. It is required.
	KnownHostsPath string
	// ConnectTimeout bounds the TCP connection to the SSH server.
	ConnectTimeout time.Duration
	// HandshakeTimeout bounds the SSH handshake and authentication.
	HandshakeTimeout time.Duration
	// KeepAliveInterval sends SSH keepalive requests on the established
	// session. Zero disables keepalive.
	KeepAliveInterval time.Duration
}

func (c SSHConfig) withDefaults() SSHConfig {
	if c.ConnectTimeout <= 0 {
		c.ConnectTimeout = 10 * time.Second
	}

	if c.HandshakeTimeout <= 0 {
		c.HandshakeTimeout = 10 * time.Second
	}

	if c.KeepAliveInterval < 0 {
		c.KeepAliveInterval = 0
	}
	return c
}

func (c SSHConfig) validate() error {
	if c.Address == "" {
		return fmt.Errorf("%w: ssh address is required", ErrConfig)
	}

	if c.User == "" {
		return fmt.Errorf("%w: ssh user is required", ErrConfig)
	}

	if c.PrivateKeyPath == "" {
		return fmt.Errorf("%w: ssh private key path is required", ErrConfig)
	}

	if c.KnownHostsPath == "" {
		return fmt.Errorf("%w: ssh known_hosts path is required (host key verification is mandatory)", ErrConfig)
	}
	return nil
}
