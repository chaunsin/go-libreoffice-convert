// Copyright (c) 2024-2026 chaunsin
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
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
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
	if err == nil {
		t.Fatal("expected error for missing key file")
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

// startSSHServer runs an in-process SSH server that authenticates clientPub
// and forwards direct-tcpip channels to a loopback echo backend. It exercises
// the real SSH handshake and forwarding without an external sshd
// (design.md §18.2).
func startSSHServer(t *testing.T, clientPub ssh.PublicKey, allowForward bool) sshServer {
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

			go serveSSH(conn, cfg, echoAddr, allowForward)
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

func serveSSH(conn net.Conn, cfg *ssh.ServerConfig, echoAddr string, allowForward bool) {
	defer func() { _ = conn.Close() }()

	sconn, chans, reqs, err := ssh.NewServerConn(conn, cfg)
	if err != nil {
		return
	}
	defer func() { _ = sconn.Close() }()

	go ssh.DiscardRequests(reqs)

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

func writeKnownHosts(t *testing.T, line string) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "known_hosts")
	if err := os.WriteFile(path, []byte(line+"\n"), 0o600); err != nil {
		t.Fatalf("write known_hosts: %v", err)
	}
	return path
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
