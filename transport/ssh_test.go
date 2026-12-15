// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package transport

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

type sshServer struct {
	addr        string
	hostKeyLine string
}

func TestSSHConfigValidation(t *testing.T) {
	full := SSHConfig{Address: "h:22", User: "u", PrivateKeyPath: "k", KnownHostsPath: "kh"}

	cases := []struct {
		name string
		mut  func(*SSHConfig)
	}{
		{"address", func(c *SSHConfig) { c.Address = "" }},
		{"user", func(c *SSHConfig) { c.User = "" }},
		{"key", func(c *SSHConfig) { c.PrivateKeyPath = "" }},
		{"knownhosts", func(c *SSHConfig) { c.KnownHostsPath = "" }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := full
			tc.mut(&cfg)

			_, err := NewSSH(cfg)
			if !errors.Is(err, ErrConfig) {
				t.Fatalf("expected ErrConfig, got %v", err)
			}
		})
	}
}

func TestNewSSHMissingKeyFile(t *testing.T) {
	_, err := NewSSH(SSHConfig{
		Address:        "h:22",
		User:           "u",
		PrivateKeyPath: filepath.Join(t.TempDir(), "absent"),
		KnownHostsPath: filepath.Join(t.TempDir(), "kh"),
	})
	if !errors.Is(err, ErrConfig) {
		t.Fatalf("expected ErrConfig for missing key file, got %v", err)
	}
}

func TestSSHTunnelEndToEnd(t *testing.T) {
	keyPath, signer := genKeyFile(t)
	srv := startSSHServer(t, signer.PublicKey(), true)
	knownHosts := writeKnownHosts(t, srv.hostKeyLine)

	tr, err := NewSSH(testSSHConfig(srv, keyPath, knownHosts))
	if err != nil {
		t.Fatalf("NewSSH: %v", err)
	}

	conn, err := tr.DialContext(context.Background(), "tcp", "127.0.0.1:2002")
	if err != nil {
		t.Fatalf("dial: %v", err)
	}

	want := []byte("uno-over-ssh\x00\xff")
	if _, err := conn.Write(want); err != nil {
		t.Fatalf("write: %v", err)
	}

	got := make([]byte, len(want))
	if _, err := io.ReadFull(conn, got); err != nil {
		t.Fatalf("read: %v", err)
	}

	if !bytes.Equal(got, want) {
		t.Fatalf("echo mismatch: got %q want %q", got, want)
	}

	if err := conn.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	// Repeated Close must be safe and return the same result (design.md §18.1).
	if err := conn.Close(); err != nil {
		t.Fatalf("repeated close: %v", err)
	}
}

func TestSSHHostKeyMismatch(t *testing.T) {
	keyPath, signer := genKeyFile(t)
	srv := startSSHServer(t, signer.PublicKey(), true)

	// A known_hosts entry for a different host key must be rejected.
	_, otherPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	otherSigner, err := ssh.NewSignerFromKey(otherPriv)
	if err != nil {
		t.Fatal(err)
	}

	otherPub := otherSigner.PublicKey()
	host, port, _ := net.SplitHostPort(srv.addr)
	wrongLine := fmt.Sprintf("[%s]:%s %s %s", host, port, otherPub.Type(), base64.StdEncoding.EncodeToString(otherPub.Marshal()))
	knownHosts := writeKnownHosts(t, wrongLine)

	tr, err := NewSSH(testSSHConfig(srv, keyPath, knownHosts))
	if err != nil {
		t.Fatalf("NewSSH: %v", err)
	}

	_, err = tr.DialContext(context.Background(), "tcp", "127.0.0.1:2002")
	if !errors.Is(err, ErrSSHHostKey) {
		t.Fatalf("expected ErrSSHHostKey, got %v", err)
	}
}

func TestSSHAuthFailure(t *testing.T) {
	keyPath, _ := genKeyFile(t)
	// The server authorizes a different key, so the client is rejected.
	_, authorizedSigner := genKeyFile(t)
	srv := startSSHServer(t, authorizedSigner.PublicKey(), true)
	knownHosts := writeKnownHosts(t, srv.hostKeyLine)

	tr, err := NewSSH(testSSHConfig(srv, keyPath, knownHosts))
	if err != nil {
		t.Fatalf("NewSSH: %v", err)
	}

	_, err = tr.DialContext(context.Background(), "tcp", "127.0.0.1:2002")
	if !errors.Is(err, ErrSSHAuth) {
		t.Fatalf("expected ErrSSHAuth, got %v", err)
	}
}

func TestSSHForwardRefused(t *testing.T) {
	keyPath, signer := genKeyFile(t)
	srv := startSSHServer(t, signer.PublicKey(), false) // forwarding disabled
	knownHosts := writeKnownHosts(t, srv.hostKeyLine)

	tr, err := NewSSH(testSSHConfig(srv, keyPath, knownHosts))
	if err != nil {
		t.Fatalf("NewSSH: %v", err)
	}

	_, err = tr.DialContext(context.Background(), "tcp", "127.0.0.1:2002")
	if !errors.Is(err, ErrSSHForward) {
		t.Fatalf("expected ErrSSHForward, got %v", err)
	}
}

func TestSSHConfigDefaults(t *testing.T) {
	// Zero values should trigger defaults.
	cfg := SSHConfig{}.withDefaults()
	if cfg.ConnectTimeout != 10*time.Second {
		t.Fatalf("expected default ConnectTimeout 10s, got %v", cfg.ConnectTimeout)
	}

	if cfg.HandshakeTimeout != 10*time.Second {
		t.Fatalf("expected default HandshakeTimeout 10s, got %v", cfg.HandshakeTimeout)
	}

	if cfg.KeepAliveInterval != 0 {
		t.Fatalf("expected default KeepAliveInterval 0, got %v", cfg.KeepAliveInterval)
	}

	// Negative values or explicit overrides should be respected.
	custom := SSHConfig{
		ConnectTimeout:    3 * time.Second,
		HandshakeTimeout:  7 * time.Second,
		KeepAliveInterval: -5 * time.Second,
	}.withDefaults()
	if custom.ConnectTimeout != 3*time.Second {
		t.Fatalf("expected custom ConnectTimeout 3s, got %v", custom.ConnectTimeout)
	}

	if custom.HandshakeTimeout != 7*time.Second {
		t.Fatalf("expected custom HandshakeTimeout 7s, got %v", custom.HandshakeTimeout)
	}

	if custom.KeepAliveInterval != 0 {
		t.Fatalf("expected normalized KeepAliveInterval 0 for negative input, got %v", custom.KeepAliveInterval)
	}
}

func TestNewSSHPassphrase(t *testing.T) {
	passphrase := []byte("secret-passphrase-123")
	keyPath, pub := genEncryptedKeyFile(t, passphrase)
	srv := startSSHServer(t, pub, true)
	knownHosts := writeKnownHosts(t, srv.hostKeyLine)

	// 1. Correct passphrase succeeds.
	cfg := testSSHConfig(srv, keyPath, knownHosts)
	cfg.PrivateKeyPassphrase = passphrase

	tr, err := NewSSH(cfg)
	if err != nil {
		t.Fatalf("expected NewSSH to succeed with correct passphrase, got %v", err)
	}

	if tr == nil {
		t.Fatal("expected non-nil SSHTransport")
	}

	// 2. Wrong passphrase fails with parse error.
	cfgWrong := testSSHConfig(srv, keyPath, knownHosts)
	cfgWrong.PrivateKeyPassphrase = []byte("wrong-passphrase")

	_, err = NewSSH(cfgWrong)
	if err == nil {
		t.Fatal("expected error with wrong passphrase")
	}

	if !strings.Contains(err.Error(), "parse ssh private key") {
		t.Fatalf("expected 'parse ssh private key' error, got %v", err)
	}

	// 3. Encrypted key without passphrase fails with parse error / passphrase missing.
	cfgNoPass := testSSHConfig(srv, keyPath, knownHosts)
	cfgNoPass.PrivateKeyPassphrase = nil

	_, err = NewSSH(cfgNoPass)
	if err == nil {
		t.Fatal("expected error when passphrase is not provided for encrypted key")
	}

	if !strings.Contains(err.Error(), "parse ssh private key") {
		t.Fatalf("expected 'parse ssh private key' error, got %v", err)
	}
}

func TestNewSSHInvalidKeyData(t *testing.T) {
	invalidKeyPath := filepath.Join(t.TempDir(), "corrupted_id_ed25519")
	if err := os.WriteFile(invalidKeyPath, []byte("NOT-A-VALID-SSH-PRIVATE-KEY\n"), 0o600); err != nil {
		t.Fatalf("write invalid key: %v", err)
	}

	knownHostsPath := filepath.Join(t.TempDir(), "known_hosts")
	if err := os.WriteFile(knownHostsPath, []byte("example.com ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAA\n"), 0o600); err != nil {
		t.Fatalf("write known_hosts: %v", err)
	}

	_, err := NewSSH(SSHConfig{
		Address:        "127.0.0.1:22",
		User:           "user",
		PrivateKeyPath: invalidKeyPath,
		KnownHostsPath: knownHostsPath,
	})
	if !errors.Is(err, ErrConfig) {
		t.Fatalf("expected ErrConfig with invalid key data, got %v", err)
	}

	if !strings.Contains(err.Error(), "parse ssh private key") {
		t.Fatalf("expected 'parse ssh private key' in error chain, got %v", err)
	}
}

func TestNewSSHInvalidKnownHosts(t *testing.T) {
	keyPath, _ := genKeyFile(t)

	// 1. Invalid known_hosts file content (contains bad line without any valid keys).
	invalidKnownHosts := filepath.Join(t.TempDir(), "known_hosts_corrupted")
	if err := os.WriteFile(invalidKnownHosts, []byte("invalid known hosts line without keys\n"), 0o600); err != nil {
		t.Fatalf("write invalid known_hosts: %v", err)
	}

	_, err := NewSSH(SSHConfig{
		Address:        "127.0.0.1:22",
		User:           "user",
		PrivateKeyPath: keyPath,
		KnownHostsPath: invalidKnownHosts,
	})
	if !errors.Is(err, ErrConfig) {
		t.Fatalf("expected ErrConfig with invalid known_hosts content, got %v", err)
	}

	if !strings.Contains(err.Error(), "load known_hosts") {
		t.Fatalf("expected 'load known_hosts' error, got %v", err)
	}

	// 2. Non-existent known_hosts file path.
	_, err = NewSSH(SSHConfig{
		Address:        "127.0.0.1:22",
		User:           "user",
		PrivateKeyPath: keyPath,
		KnownHostsPath: filepath.Join(t.TempDir(), "nonexistent_known_hosts"),
	})
	if !errors.Is(err, ErrConfig) {
		t.Fatalf("expected ErrConfig with non-existent known_hosts path, got %v", err)
	}

	if !strings.Contains(err.Error(), "load known_hosts") {
		t.Fatalf("expected 'load known_hosts' error, got %v", err)
	}
}

func TestClassifySSH(t *testing.T) {
	// 1. KeyError -> ErrSSHHostKey
	keyErr := &knownhosts.KeyError{}

	classifiedKey := classifySSH(keyErr)
	if !errors.Is(classifiedKey, ErrSSHHostKey) {
		t.Fatalf("expected ErrSSHHostKey, got %v", classifiedKey)
	}

	if !errors.Is(classifiedKey, keyErr) {
		t.Fatalf("expected underlying keyErr to be preserved, got %v", classifiedKey)
	}

	// 2. Auth error containing "unable to authenticate" -> ErrSSHAuth
	authErr := errors.New("ssh: unable to authenticate, attempted methods [publickey]")

	classifiedAuth := classifySSH(authErr)
	if !errors.Is(classifiedAuth, ErrSSHAuth) {
		t.Fatalf("expected ErrSSHAuth, got %v", classifiedAuth)
	}

	if !errors.Is(classifiedAuth, authErr) {
		t.Fatalf("expected underlying authErr to be preserved, got %v", classifiedAuth)
	}

	// 3. Generic error -> wrapped with "transport: ssh handshake: "
	genericErr := errors.New("connection reset by peer")

	classifiedGeneric := classifySSH(genericErr)
	if errors.Is(classifiedGeneric, ErrSSHHostKey) || errors.Is(classifiedGeneric, ErrSSHAuth) {
		t.Fatalf("generic error must not map to ErrSSHHostKey or ErrSSHAuth: %v", classifiedGeneric)
	}

	if !strings.HasPrefix(classifiedGeneric.Error(), "transport: ssh handshake: ") {
		t.Fatalf("expected 'transport: ssh handshake: ' prefix, got %v", classifiedGeneric)
	}

	if !errors.Is(classifiedGeneric, genericErr) {
		t.Fatalf("expected underlying generic error to be preserved, got %v", classifiedGeneric)
	}
}

func TestSSHDialTCPFailure(t *testing.T) {
	keyPath, _ := genKeyFile(t)
	knownHosts := genValidKnownHosts(t, "127.0.0.1:1")

	// Port 1 on 127.0.0.1 is closed.
	tr, err := NewSSH(SSHConfig{
		Address:          "127.0.0.1:1",
		User:             "user",
		PrivateKeyPath:   keyPath,
		KnownHostsPath:   knownHosts,
		ConnectTimeout:   100 * time.Millisecond,
		HandshakeTimeout: 100 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewSSH: %v", err)
	}

	_, err = tr.DialContext(context.Background(), "tcp", "127.0.0.1:2002")
	if err == nil {
		t.Fatal("expected dial error when SSH address is unreachable")
	}

	if !strings.Contains(err.Error(), "transport: ssh dial 127.0.0.1:1") {
		t.Fatalf("expected 'transport: ssh dial 127.0.0.1:1' in error, got %v", err)
	}
}

func TestSSHHandshakeFailure(t *testing.T) {
	// Start a non-SSH plain TCP listener that closes immediately after greeting with non-SSH bytes.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer func() { _ = ln.Close() }()

	go func() {
		for {
			conn, acceptErr := ln.Accept()
			if acceptErr != nil {
				return
			}

			_, _ = conn.Write([]byte("HTTP/1.1 400 Bad Request\r\n\r\n"))
			_ = conn.Close()
		}
	}()

	keyPath, _ := genKeyFile(t)
	knownHosts := genValidKnownHosts(t, ln.Addr().String())

	tr, err := NewSSH(SSHConfig{
		Address:          ln.Addr().String(),
		User:             "user",
		PrivateKeyPath:   keyPath,
		KnownHostsPath:   knownHosts,
		ConnectTimeout:   1 * time.Second,
		HandshakeTimeout: 1 * time.Second,
	})
	if err != nil {
		t.Fatalf("NewSSH: %v", err)
	}

	_, err = tr.DialContext(context.Background(), "tcp", "127.0.0.1:2002")
	if err == nil {
		t.Fatal("expected handshake failure when server sends invalid SSH protocol banner")
	}

	if !strings.Contains(err.Error(), "transport: ssh handshake") {
		t.Fatalf("expected 'transport: ssh handshake' error, got %v", err)
	}
}

func TestSSHHandshakeContextCancel(t *testing.T) {
	// Listener that accepts connection but never writes, hanging the handshake.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer func() { _ = ln.Close() }()

	done := make(chan struct{})
	defer close(done)

	go func() {
		conn, acceptErr := ln.Accept()
		if acceptErr != nil {
			return
		}
		defer func() { _ = conn.Close() }()

		// Hold connection open without sending SSH protocol greeting until test finishes.
		<-done
	}()

	keyPath, _ := genKeyFile(t)
	knownHosts := genValidKnownHosts(t, ln.Addr().String())

	tr, err := NewSSH(SSHConfig{
		Address:          ln.Addr().String(),
		User:             "user",
		PrivateKeyPath:   keyPath,
		KnownHostsPath:   knownHosts,
		ConnectTimeout:   1 * time.Second,
		HandshakeTimeout: 1 * time.Second,
	})
	if err != nil {
		t.Fatalf("NewSSH: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()

	_, err = tr.DialContext(ctx, "tcp", "127.0.0.1:2002")
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected context.DeadlineExceeded during SSH handshake, got %v", err)
	}
}

func TestSSHHandshakeTimeout(t *testing.T) {
	// Listener that never writes the SSH banner; only HandshakeTimeout can end it.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer func() { _ = ln.Close() }()

	done := make(chan struct{})
	defer close(done)

	go func() {
		conn, acceptErr := ln.Accept()
		if acceptErr != nil {
			return
		}
		defer func() { _ = conn.Close() }()

		<-done
	}()

	keyPath, _ := genKeyFile(t)
	knownHosts := genValidKnownHosts(t, ln.Addr().String())

	tr, err := NewSSH(SSHConfig{
		Address:          ln.Addr().String(),
		User:             "user",
		PrivateKeyPath:   keyPath,
		KnownHostsPath:   knownHosts,
		ConnectTimeout:   time.Second,
		HandshakeTimeout: 50 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewSSH: %v", err)
	}

	start := time.Now()

	_, err = tr.DialContext(context.Background(), "tcp", "127.0.0.1:2002")
	if err == nil {
		t.Fatal("expected handshake timeout error")
	}

	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("handshake took %v, want bounded by HandshakeTimeout", elapsed)
	}

	if !strings.Contains(err.Error(), "transport: ssh handshake") {
		t.Fatalf("expected 'transport: ssh handshake' error, got %v", err)
	}
}

func TestSSHHandshakeCancelPreservesCtxErr(t *testing.T) {
	keyPath, _ := genKeyFile(t)

	_, hostPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("gen host key: %v", err)
	}

	hostPub, err := ssh.NewPublicKey(hostPriv.Public())
	if err != nil {
		t.Fatalf("host pub: %v", err)
	}

	knownHosts := writeKnownHosts(t,
		fmt.Sprintf("pipe.local %s %s", hostPub.Type(), base64.StdEncoding.EncodeToString(hostPub.Marshal())))

	tr, err := NewSSH(SSHConfig{
		Address:          "pipe.local:22",
		User:             "uno",
		PrivateKeyPath:   keyPath,
		KnownHostsPath:   knownHosts,
		HandshakeTimeout: 5 * time.Second,
	})
	if err != nil {
		t.Fatalf("NewSSH: %v", err)
	}

	clientConn, serverConn := net.Pipe()
	defer func() { _ = serverConn.Close() }()

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	// Cancel immediately once the peer blocks on reading the banner, using no TCP ports.
	go func() {
		buf := make([]byte, 64)
		_, _ = serverConn.Read(buf)

		cancel()
	}()

	_, err = tr.handshake(ctx, clientConn)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("handshake err = %v, want context.Canceled in chain", err)
	}
}

func TestManagedConnCloseWaitsKeepAlive(t *testing.T) {
	c1, c2 := net.Pipe()
	defer func() { _ = c2.Close() }()

	mc := &managedConn{
		Conn:          c1,
		tcp:           c1,
		stop:          make(chan struct{}),
		keepAliveDone: make(chan struct{}),
	}

	go mc.keepAlive(time.Hour)

	if err := mc.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	select {
	case <-mc.keepAliveDone:
	default:
		t.Fatal("managedConn.Close returned before keepAlive exited")
	}
}

func TestSSHKeepAliveNormalShutdown(t *testing.T) {
	keyPath, signer := genKeyFile(t)

	var keepaliveCount atomic.Int32

	keepaliveCh := make(chan struct{}, 1)

	srv := startSSHServerWithKeepaliveTracker(t, signer.PublicKey(), &keepaliveCount, keepaliveCh)
	knownHosts := writeKnownHosts(t, srv.hostKeyLine)

	cfg := testSSHConfig(srv, keyPath, knownHosts)
	cfg.KeepAliveInterval = 10 * time.Millisecond

	tr, err := NewSSH(cfg)
	if err != nil {
		t.Fatalf("NewSSH: %v", err)
	}

	conn, err := tr.DialContext(context.Background(), "tcp", "127.0.0.1:2002")
	if err != nil {
		t.Fatalf("DialContext: %v", err)
	}

	// Wait for the keepalive request deterministically without timing flakiness.
	select {
	case <-keepaliveCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for keepalive request")
	}

	count := keepaliveCount.Load()
	if count < 1 {
		t.Fatalf("expected at least 1 keepalive request, got %d", count)
	}

	// Closing connection must cleanly terminate keepAlive goroutine.
	if err := conn.Close(); err != nil {
		t.Fatalf("conn.Close: %v", err)
	}
}

func TestSSHKeepAliveErrorShutdown(t *testing.T) {
	keyPath, signer := genKeyFile(t)

	var keepaliveCount atomic.Int32

	srv := startSSHServerWithKeepaliveTracker(t, signer.PublicKey(), &keepaliveCount, nil)
	knownHosts := writeKnownHosts(t, srv.hostKeyLine)

	cfg := testSSHConfig(srv, keyPath, knownHosts)
	cfg.KeepAliveInterval = 10 * time.Millisecond

	tr, err := NewSSH(cfg)
	if err != nil {
		t.Fatalf("NewSSH: %v", err)
	}

	conn, err := tr.DialContext(context.Background(), "tcp", "127.0.0.1:2002")
	if err != nil {
		t.Fatalf("DialContext: %v", err)
	}

	mc, ok := conn.(*managedConn)
	if !ok {
		t.Fatalf("expected *managedConn, got %T", conn)
	}

	// Close the underlying client directly to trigger SendRequest error in keepAlive loop.
	_ = mc.client.Close()

	// Wait past the keepalive interval; keepAlive must exit on SendRequest error without hanging.
	select {
	case <-mc.keepAliveDone:
	case <-time.After(5 * time.Second):
		t.Fatal("keepAlive loop did not exit after SendRequest error")
	}

	_ = conn.Close()
}

func testSSHConfig(srv sshServer, keyPath, knownHosts string) SSHConfig {
	return SSHConfig{
		Address:          srv.addr,
		User:             "test",
		PrivateKeyPath:   keyPath,
		KnownHostsPath:   knownHosts,
		ConnectTimeout:   5 * time.Second,
		HandshakeTimeout: 5 * time.Second,
	}
}

func writeKnownHosts(t *testing.T, line string) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "known_hosts")
	if err := os.WriteFile(path, []byte(line+"\n"), 0o600); err != nil {
		t.Fatalf("write known_hosts: %v", err)
	}
	return path
}

func genValidKnownHosts(t *testing.T, addr string) string {
	t.Helper()

	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}

	sshPub, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatalf("new public key: %v", err)
	}

	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		host = addr
		port = "22"
	}

	line := fmt.Sprintf("[%s]:%s %s %s", host, port, sshPub.Type(), base64.StdEncoding.EncodeToString(sshPub.Marshal()))
	return writeKnownHosts(t, line)
}

// genKeyFile generates an ed25519 private key, writes it as an OpenSSH PEM
// file and returns the path plus the parsed signer.
func genKeyFile(t *testing.T) (string, ssh.Signer) {
	t.Helper()

	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}

	block, err := ssh.MarshalPrivateKey(priv, "test")
	if err != nil {
		t.Fatalf("marshal key: %v", err)
	}

	path := filepath.Join(t.TempDir(), "id_ed25519")
	if writeErr := os.WriteFile(path, pem.EncodeToMemory(block), 0o600); writeErr != nil {
		t.Fatalf("write key: %v", writeErr)
	}

	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatalf("signer: %v", err)
	}
	return path, signer
}

func genEncryptedKeyFile(t *testing.T, passphrase []byte) (string, ssh.PublicKey) {
	t.Helper()

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}

	block, err := ssh.MarshalPrivateKeyWithPassphrase(priv, "test-comment", passphrase)
	if err != nil {
		t.Fatalf("marshal key with passphrase: %v", err)
	}

	path := filepath.Join(t.TempDir(), "id_ed25519_encrypted")
	if writeErr := os.WriteFile(path, pem.EncodeToMemory(block), 0o600); writeErr != nil {
		t.Fatalf("write encrypted key: %v", writeErr)
	}

	sshPub, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatalf("ssh.NewPublicKey: %v", err)
	}
	return path, sshPub
}

type keepaliveTracker struct {
	count  *atomic.Int32
	notify chan struct{}
}

// startSSHServer runs an in-process SSH server that authenticates clientPub
// and forwards direct-tcpip channels to a loopback echo backend. It exercises
// the real SSH handshake and forwarding without an external sshd
// (design.md §18.2).
func startSSHServer(t *testing.T, clientPub ssh.PublicKey, allowForward bool) sshServer {
	t.Helper()
	return startSSHServerWithTracker(t, clientPub, allowForward, nil)
}

func startSSHServerWithKeepaliveTracker(t *testing.T, clientPub ssh.PublicKey, keepaliveCount *atomic.Int32, notify chan struct{}) sshServer {
	t.Helper()
	return startSSHServerWithTracker(t, clientPub, true, &keepaliveTracker{count: keepaliveCount, notify: notify})
}

func startSSHServerWithTracker(t *testing.T, clientPub ssh.PublicKey, allowForward bool, tracker *keepaliveTracker) sshServer {
	t.Helper()

	_, hostPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("host key: %v", err)
	}

	hostSigner, err := ssh.NewSignerFromKey(hostPriv)
	if err != nil {
		t.Fatalf("host signer: %v", err)
	}

	hostPub := hostSigner.PublicKey()

	cfg := &ssh.ServerConfig{
		PublicKeyCallback: func(_ ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
			if bytes.Equal(key.Marshal(), clientPub.Marshal()) {
				return &ssh.Permissions{}, nil
			}
			return nil, errors.New("unknown public key")
		},
	}
	cfg.AddHostKey(hostSigner)

	echoLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("echo listen: %v", err)
	}

	t.Cleanup(func() { _ = echoLn.Close() })

	go func() {
		for {
			conn, acceptErr := echoLn.Accept()
			if acceptErr != nil {
				return
			}

			go func() {
				defer func() { _ = conn.Close() }()

				_, _ = io.Copy(conn, conn)
			}()
		}
	}()

	echoAddr := echoLn.Addr().String()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("ssh listen: %v", err)
	}

	t.Cleanup(func() { _ = ln.Close() })

	go func() {
		for {
			conn, acceptErr := ln.Accept()
			if acceptErr != nil {
				return
			}

			go serveSSH(conn, cfg, echoAddr, allowForward, tracker)
		}
	}()

	addr := ln.Addr().String()

	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		t.Fatalf("split addr: %v", err)
	}

	line := fmt.Sprintf("[%s]:%s %s %s", host, port, hostPub.Type(), base64.StdEncoding.EncodeToString(hostPub.Marshal()))
	return sshServer{addr: addr, hostKeyLine: line}
}

func serveSSH(conn net.Conn, cfg *ssh.ServerConfig, echoAddr string, allowForward bool, tracker *keepaliveTracker) {
	defer func() { _ = conn.Close() }()

	sconn, chans, reqs, err := ssh.NewServerConn(conn, cfg)
	if err != nil {
		return
	}
	defer func() { _ = sconn.Close() }()

	if tracker == nil {
		go ssh.DiscardRequests(reqs)
	} else {
		go func() {
			for req := range reqs {
				if req.Type != "keepalive@openssh.com" {
					if req.WantReply {
						_ = req.Reply(false, nil)
					}
					continue
				}

				if tracker.count != nil {
					tracker.count.Add(1)
				}

				if tracker.notify != nil {
					select {
					case tracker.notify <- struct{}{}:
					default:
					}
				}

				if req.WantReply {
					_ = req.Reply(true, nil)
				}
			}
		}()
	}

	for newChan := range chans {
		if newChan.ChannelType() != "direct-tcpip" {
			_ = newChan.Reject(ssh.UnknownChannelType, "unsupported channel")
			continue
		}

		if !allowForward {
			_ = newChan.Reject(ssh.Prohibited, "forwarding disabled")
			continue
		}

		var target struct {
			Host           string
			Port           uint32
			OriginatorHost string
			OriginatorPort uint32
		}
		if err := ssh.Unmarshal(newChan.ExtraData(), &target); err != nil {
			_ = newChan.Reject(ssh.ConnectionFailed, "bad forward target")
			continue
		}

		ch, chanReqs, err := newChan.Accept()
		if err != nil {
			continue
		}

		go ssh.DiscardRequests(chanReqs)

		backend, err := net.Dial("tcp", echoAddr)
		if err != nil {
			_ = ch.Close()
			continue
		}

		go func() {
			defer func() { _ = ch.Close() }()
			defer func() { _ = backend.Close() }()

			go func() { _, _ = io.Copy(ch, backend) }()

			_, _ = io.Copy(backend, ch)
		}()
	}
}
