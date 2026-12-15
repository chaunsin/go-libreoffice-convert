// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package transport

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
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

	c.KeepAliveInterval = max(c.KeepAliveInterval, 0)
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

// SSHTransport tunnels UNO connections through an SSH server (design.md §3.3,
// §4). For the UNO bridge it returns the same net.Conn as TCPTransport; the
// SSH handshake, host-key verification, public-key authentication and
// direct-tcpip forwarding all stay inside this package and never reach the
// bridge.
type SSHTransport struct {
	cfg     SSHConfig
	signer  ssh.Signer
	hostKey ssh.HostKeyCallback
}

// NewSSH validates the configuration, parses the private key and builds the
// known_hosts host-key callback. It never falls back to ignoring host keys
// (design.md §4.4). A parse or validation failure leaves no resources open.
func NewSSH(cfg SSHConfig) (*SSHTransport, error) {
	cfg = cfg.withDefaults()
	if err := cfg.validate(); err != nil {
		return nil, err
	}

	key, err := os.ReadFile(cfg.PrivateKeyPath)
	if err != nil {
		return nil, chain{ErrConfig, fmt.Errorf("read ssh private key: %w", err)}
	}

	var signer ssh.Signer
	if len(cfg.PrivateKeyPassphrase) > 0 {
		signer, err = ssh.ParsePrivateKeyWithPassphrase(key, cfg.PrivateKeyPassphrase)
	} else {
		signer, err = ssh.ParsePrivateKey(key)
	}

	if err != nil {
		return nil, chain{ErrConfig, fmt.Errorf("parse ssh private key: %w", err)}
	}

	hostKey, err := knownhosts.New(cfg.KnownHostsPath)
	if err != nil {
		return nil, chain{ErrConfig, fmt.Errorf("load known_hosts: %w", err)}
	}

	return &SSHTransport{cfg: cfg, signer: signer, hostKey: hostKey}, nil
}

// DialContext implements Transport. address is the UNO endpoint as reachable
// from the SSH server (design.md §7.2), not a public address. Each call builds
// an independent SSH session so its lifetime maps one-to-one onto the returned
// connection (design.md §3.4). Reusing one shared client across workers was
// evaluated in Phase 3 and deliberately rejected: it would couple one worker's
// teardown to every other worker sharing the client; see docs/deployment.md §1.1
// for the capacity sizing this one-connection-per-worker model requires.
func (t *SSHTransport) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	tcp, err := t.dialTCP(ctx)
	if err != nil {
		return nil, err
	}

	client, err := t.handshake(ctx, tcp)
	if err != nil {
		_ = tcp.Close()
		return nil, err
	}

	conn, err := client.DialContext(ctx, network, address)
	if err != nil {
		_ = client.Close()

		cause := fmt.Errorf("forward %s: %w", address, err)
		if cerr := ctx.Err(); cerr != nil && !errors.Is(err, cerr) {
			cause = errors.Join(cause, cerr)
		}
		return nil, chain{ErrSSHForward, cause}
	}

	mc := &managedConn{Conn: conn, client: client, tcp: tcp, stop: make(chan struct{})}
	if t.cfg.KeepAliveInterval > 0 {
		mc.keepAliveDone = make(chan struct{})
		go mc.keepAlive(t.cfg.KeepAliveInterval)
	}
	return mc, nil
}

func (t *SSHTransport) dialTCP(ctx context.Context) (net.Conn, error) {
	d := net.Dialer{Timeout: t.cfg.ConnectTimeout}

	conn, err := d.DialContext(ctx, "tcp", t.cfg.Address)
	if err != nil {
		return nil, fmt.Errorf("transport: ssh dial %s: %w", t.cfg.Address, err)
	}
	return conn, nil
}

func (t *SSHTransport) handshake(ctx context.Context, tcp net.Conn) (*ssh.Client, error) {
	cfg := &ssh.ClientConfig{
		User:            t.cfg.User,
		Auth:            []ssh.AuthMethod{ssh.PublicKeys(t.signer)},
		HostKeyCallback: t.hostKey,
	}

	// ssh.NewClientConn takes no context and ignores ClientConfig.Timeout, so
	// bound the handshake with a connection deadline from HandshakeTimeout and
	// cancel an earlier-ending context by closing the connection. Using a
	// separate socket deadline for the context would race its timer and surface
	// a bare i/o timeout instead of the context error.
	_ = tcp.SetDeadline(time.Now().Add(t.cfg.HandshakeTimeout))

	stop := context.AfterFunc(ctx, func() {
		_ = tcp.Close()
	})
	defer stop()

	conn, chans, reqs, err := ssh.NewClientConn(tcp, t.cfg.Address, cfg)
	if err != nil {
		classified := classifySSH(err)
		if cerr := ctx.Err(); cerr != nil && !errors.Is(classified, cerr) {
			return nil, errors.Join(classified, cerr)
		}
		return nil, classified
	}

	// A cancellation that raced with a successful handshake still wins.
	if !stop() {
		_ = conn.Close()
		return nil, ctx.Err()
	}

	// The handshake deadline must not leak into the forwarded channel.
	_ = tcp.SetDeadline(time.Time{})
	return ssh.NewClient(conn, chans, reqs), nil
}

// classifySSH maps handshake failures onto the transport sentinels while
// preserving the original cause (design.md §3.5).
func classifySSH(err error) error {
	if _, ok := errors.AsType[*knownhosts.KeyError](err); ok {
		return chain{ErrSSHHostKey, err}
	}
	// x/crypto exposes no typed authentication error; the client reports
	// "ssh: unable to authenticate, attempted methods [...]".
	if strings.Contains(err.Error(), "unable to authenticate") {
		return chain{ErrSSHAuth, err}
	}
	return fmt.Errorf("transport: ssh handshake: %w", err)
}

// managedConn owns every resource created for one forwarded connection: the
// SSH channel, the SSH client and the underlying TCP connection. Closing it
// releases all three exactly once (design.md §3.4).
type managedConn struct {
	net.Conn

	client        *ssh.Client
	tcp           net.Conn
	stop          chan struct{}
	keepAliveDone chan struct{}

	closeOnce sync.Once
	closeErr  error
}

// Close releases the channel, the client and the TCP connection, and waits
// for the keepalive goroutine to exit. It is idempotent and safe to call
// concurrently.
func (m *managedConn) Close() error {
	m.closeOnce.Do(func() {
		close(m.stop)

		var errChannel, errClient error
		if m.Conn != nil {
			errChannel = m.Conn.Close()
		}

		if m.client != nil {
			errClient = m.client.Close()
		}
		// client.Close already closed the TCP connection; a duplicate close
		// error here is expected and must not surface to the caller.
		if m.tcp != nil {
			_ = m.tcp.Close()
		}

		if m.keepAliveDone != nil {
			<-m.keepAliveDone
		}

		m.closeErr = errors.Join(errChannel, errClient)
	})
	return m.closeErr
}

func (m *managedConn) keepAlive(interval time.Duration) {
	if m.keepAliveDone != nil {
		defer close(m.keepAliveDone)
	}

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-m.stop:
			return
		case <-ticker.C:
			if _, _, err := m.client.SendRequest("keepalive@openssh.com", true, nil); err != nil {
				return
			}
		}
	}
}
