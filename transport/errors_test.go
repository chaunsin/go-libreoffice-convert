// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package transport

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

type customError struct {
	detail string
}

func (e *customError) Error() string {
	return e.detail
}

func TestErrorsSentinels(t *testing.T) {
	sentinels := []struct {
		name string
		err  error
		want string
	}{
		{"ErrSSHAuth", ErrSSHAuth, "transport: ssh authentication failed"},
		{"ErrSSHHostKey", ErrSSHHostKey, "transport: ssh host key verification failed"},
		{"ErrSSHForward", ErrSSHForward, "transport: ssh forwarding failed"},
		{"ErrConfig", ErrConfig, "transport: invalid configuration"},
	}

	for _, tc := range sentinels {
		t.Run(tc.name, func(t *testing.T) {
			if tc.err == nil {
				t.Fatalf("%s is nil", tc.name)
			}

			if tc.err.Error() != tc.want {
				t.Fatalf("expected error string %q, got %q", tc.want, tc.err.Error())
			}
		})
	}
}

func TestChainFormatting(t *testing.T) {
	sentinel := ErrSSHForward
	cause := errors.New("remote port 2002 connection refused")
	c := chain{sentinel: sentinel, cause: cause}

	got := c.Error()

	want := sentinel.Error() + ": " + cause.Error()
	if got != want {
		t.Fatalf("expected formatted string %q, got %q", want, got)
	}

	if !strings.HasPrefix(got, "transport: ssh forwarding failed: ") {
		t.Fatalf("expected prefix 'transport: ssh forwarding failed: ', got %q", got)
	}
}

func TestChainUnwrapAndErrorsIs(t *testing.T) {
	sentinel := ErrSSHAuth
	cause := errors.New("bad publickey")
	unrelated := errors.New("unrelated error")

	c := chain{sentinel: sentinel, cause: cause}

	// Unwrap returns both branches.
	unwrapped := c.Unwrap()
	if len(unwrapped) != 2 {
		t.Fatalf("expected 2 unwrapped errors, got %d", len(unwrapped))
	}

	if !errors.Is(unwrapped[0], sentinel) || !errors.Is(unwrapped[1], cause) {
		t.Fatalf("unexpected unwrapped errors: %#v", unwrapped)
	}

	// errors.Is matches sentinel
	if !errors.Is(c, sentinel) {
		t.Fatalf("expected errors.Is to match sentinel %v", sentinel)
	}

	// errors.Is matches cause
	if !errors.Is(c, cause) {
		t.Fatalf("expected errors.Is to match cause %v", cause)
	}

	// errors.Is does not match unrelated
	if errors.Is(c, unrelated) {
		t.Fatalf("errors.Is should not match unrelated error")
	}
}

func TestChainErrorsAs(t *testing.T) {
	sentinel := ErrSSHHostKey
	cause := &customError{detail: "fingerprint mismatch: SHA256:abc"}
	c := chain{sentinel: sentinel, cause: cause}

	var target *customError
	if !errors.As(c, &target) {
		t.Fatalf("expected errors.As to find *customError in chain")
	}

	if target == nil || target.detail != "fingerprint mismatch: SHA256:abc" {
		t.Fatalf("unexpected target value: %#v", target)
	}

	// Wrap in an outer fmt.Errorf to ensure deeper traversal works.
	wrapped := fmt.Errorf("outer wrapper: %w", c)

	if _, ok := errors.AsType[*customError](wrapped); !ok {
		t.Fatalf("expected errors.As to find *customError in nested wrapped error")
	}

	if !errors.Is(wrapped, ErrSSHHostKey) {
		t.Fatalf("expected nested wrapped error to match ErrSSHHostKey")
	}
}

func TestNewSSHWrapsErrConfig(t *testing.T) {
	dir := t.TempDir()
	keyPath := writeTempED25519Key(t, dir)

	badKeyPath := filepath.Join(dir, "bad_key")
	if err := os.WriteFile(badKeyPath, []byte("not-a-private-key"), 0o600); err != nil {
		t.Fatalf("write bad key: %v", err)
	}

	knownHostsPath := filepath.Join(dir, "known_hosts")
	if err := os.WriteFile(knownHostsPath, []byte("localhost ssh-ed25519 AAAA\n"), 0o600); err != nil {
		t.Fatalf("write known_hosts: %v", err)
	}

	cases := []struct {
		name string
		cfg  SSHConfig
	}{
		{
			name: "missing private key",
			cfg: SSHConfig{
				Address:        "ssh.example.com:22",
				User:           "uno",
				PrivateKeyPath: filepath.Join(dir, "missing"),
				KnownHostsPath: knownHostsPath,
			},
		},
		{
			name: "invalid private key",
			cfg: SSHConfig{
				Address:        "ssh.example.com:22",
				User:           "uno",
				PrivateKeyPath: badKeyPath,
				KnownHostsPath: knownHostsPath,
			},
		},
		{
			name: "missing known_hosts",
			cfg: SSHConfig{
				Address:        "ssh.example.com:22",
				User:           "uno",
				PrivateKeyPath: keyPath,
				KnownHostsPath: filepath.Join(dir, "missing_known_hosts"),
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := NewSSH(tc.cfg)
			if !errors.Is(err, ErrConfig) {
				t.Fatalf("NewSSH err = %v, want ErrConfig", err)
			}
		})
	}
}

func TestSSHHandshakeCancelPreservesCtxErr(t *testing.T) {
	dir := t.TempDir()
	keyPath := writeTempED25519Key(t, dir)

	_, hostPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("gen host key: %v", err)
	}

	hostPub, err := ssh.NewPublicKey(hostPriv.Public())
	if err != nil {
		t.Fatalf("host pub: %v", err)
	}

	knownHostsPath := filepath.Join(dir, "known_hosts")
	line := fmt.Sprintf("pipe.local %s %s\n", hostPub.Type(), base64.StdEncoding.EncodeToString(hostPub.Marshal()))

	if writeErr := os.WriteFile(knownHostsPath, []byte(line), 0o600); writeErr != nil {
		t.Fatalf("write known_hosts: %v", writeErr)
	}

	tr, err := NewSSH(SSHConfig{
		Address:          "pipe.local:22",
		User:             "uno",
		PrivateKeyPath:   keyPath,
		KnownHostsPath:   knownHostsPath,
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

func writeTempED25519Key(t *testing.T, dir string) string {
	t.Helper()

	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}

	block, err := ssh.MarshalPrivateKey(priv, "test")
	if err != nil {
		t.Fatalf("marshal key: %v", err)
	}

	path := filepath.Join(dir, "id_ed25519")
	if err := os.WriteFile(path, pem.EncodeToMemory(block), 0o600); err != nil {
		t.Fatalf("write key: %v", err)
	}

	return path
}
