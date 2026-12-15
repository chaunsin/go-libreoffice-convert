// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package loconvert

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/chaunsin/go-libreoffice-convert/transport"
)

// Remote + SSH end-to-end (FR-05 / AC-120). transport/ssh_test.go proves the
// tunnel layer against an in-process SSH server with an echo backend; this
// file proves a real sshd plus a real LibreOffice behind it.
//
// The security baseline is not negotiable: public-key authentication only and
// mandatory known_hosts verification. The failure cases are constructed by
// breaking exactly one of those inputs (foreign host key, unauthorized private
// key, endpoint that nothing listens on), never by disabling verification.
const (
	sshE2EEnv         = "LO_TEST_SSH_E2E"
	sshAddrEnv        = "LO_TEST_SSH_ADDR"
	sshUserEnv        = "LO_TEST_SSH_USER"
	sshKeyEnv         = "LO_TEST_SSH_KEY"
	sshKnownHostsEnv  = "LO_TEST_SSH_KNOWN_HOSTS"
	remoteEndpointEnv = "LO_TEST_REMOTE_ENDPOINT"
)

// TestSSHE2E converts a document through an SSH tunnel to a real LibreOffice
// and pins the three failure classifications.
func TestSSHE2E(t *testing.T) {
	cfg, endpoint := requireSSHE2E(t)

	t.Run("convert through the tunnel", func(t *testing.T) {
		c := newSSHConverter(t, cfg, endpoint, false)

		src, err := filepath.Abs(filepath.Join("testdata", "sample.docx"))
		if err != nil {
			t.Fatalf("resolve source: %v", err)
		}

		out := filepath.Join(t.TempDir(), "out.pdf")

		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
		defer cancel()

		res, err := c.Convert(ctx, &Request{
			InputPath:    src,
			OutputPath:   out,
			OutputFormat: "pdf",
		})
		if err != nil {
			t.Fatalf("convert over ssh: %v", err)
		}

		if res.Status != TaskSucceeded {
			t.Fatalf("status = %s, want succeeded", res.Status)
		}

		if !res.OutputValidated {
			t.Error("OutputValidated = false, want true")
		}

		assertPDFOutput(t, out)
	})

	t.Run("transfer document and export over UNO streams", func(t *testing.T) {
		target := endpoint
		src := filepath.Join("testdata", "sample.docx")
		output := filepath.Join(t.TempDir(), "transferred.pdf")

		if isolated := os.Getenv("LO_TEST_SSH_ISOLATED_ENDPOINT"); isolated != "" {
			dir := os.Getenv("LO_TEST_SSH_ISOLATED_DIR")
			if dir == "" {
				t.Fatal("set LO_TEST_SSH_ISOLATED_DIR for the isolated endpoint")
			}

			target = isolated
			src = filepath.Join(dir, "input.docx")
			output = filepath.Join(dir, "transferred.pdf")
		}

		c := newSSHConverter(t, cfg, target, true)

		result, err := c.Convert(t.Context(), &Request{InputPath: src, OutputPath: output, OutputFormat: "pdf"})
		if err != nil || !result.OutputValidated {
			t.Fatalf("stream transfer: %+v, %v", result, err)
		}

		assertPDFOutput(t, output)

		if m := c.Metrics(); m.StagedBytes != 0 || m.TempFilesLive != 0 || m.TempBytesLive != 0 {
			t.Fatalf("stream transfer left staging state: %+v", m)
		}
	})

	t.Run("host key mismatch", func(t *testing.T) {
		broken := cfg
		broken.KnownHostsPath = writeForeignKnownHosts(t, cfg.Address)

		assertSSHNewFails(t, broken, endpoint, ErrSSHHostKey)
	})

	t.Run("unauthorized private key", func(t *testing.T) {
		broken := cfg
		broken.PrivateKeyPath = writeEphemeralPrivateKey(t)

		assertSSHNewFails(t, broken, endpoint, ErrSSHAuthentication)
	})

	t.Run("forward refused", func(t *testing.T) {
		assertSSHNewFails(t, cfg, closedLoopbackEndpoint(t), ErrSSHForward)
	})
}

// requireSSHE2E enforces the e2e gate and returns the SSH configuration plus
// the UNO endpoint the SSH server can reach. A missing variable is a failure,
// not a skip: the job must not report green without a real tunnel.
func requireSSHE2E(t *testing.T) (transport.SSHConfig, string) {
	t.Helper()

	if os.Getenv(sshE2EEnv) == "" {
		t.Skipf("%s not set; SSH e2e needs a real sshd and a real LibreOffice", sshE2EEnv)
	}

	cfg := transport.SSHConfig{
		Address:          os.Getenv(sshAddrEnv),
		User:             os.Getenv(sshUserEnv),
		PrivateKeyPath:   os.Getenv(sshKeyEnv),
		KnownHostsPath:   os.Getenv(sshKnownHostsEnv),
		ConnectTimeout:   15 * time.Second,
		HandshakeTimeout: 15 * time.Second,
	}

	for name, value := range map[string]string{
		sshAddrEnv:       cfg.Address,
		sshUserEnv:       cfg.User,
		sshKeyEnv:        cfg.PrivateKeyPath,
		sshKnownHostsEnv: cfg.KnownHostsPath,
	} {
		if strings.TrimSpace(value) == "" {
			t.Fatalf("%s must be set for the SSH e2e test", name)
		}
	}

	endpoint := os.Getenv(remoteEndpointEnv)
	if strings.TrimSpace(endpoint) == "" {
		t.Fatalf("%s must be set for the SSH e2e test", remoteEndpointEnv)
	}

	return cfg, endpoint
}

// newSSHConverter builds a Remote converter over the SSH tunnel.
func newSSHConverter(t *testing.T, cfg transport.SSHConfig, endpoint string, transfer bool) *Converter {
	t.Helper()

	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()

	c, err := NewWithContext(ctx, WithConfig(Config{
		Mode: ModeRemote,
		Remote: RemoteConfig{
			Endpoints:     []Endpoint{{ID: "lo", Address: endpoint}},
			SSH:           cfg,
			TransferFiles: transfer,
		},
	}))
	if err != nil {
		t.Fatalf("New over ssh: %v", err)
	}

	t.Cleanup(func() { _ = c.Close() })

	return c
}

// assertSSHNewFails proves that a broken SSH input keeps its precise public
// classification through the whole SDK stack.
func assertSSHNewFails(t *testing.T, cfg transport.SSHConfig, endpoint string, want ErrorCode) {
	t.Helper()

	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()

	c, err := NewWithContext(ctx, WithConfig(Config{
		Mode: ModeRemote,
		Remote: RemoteConfig{
			Endpoints: []Endpoint{{ID: "lo", Address: endpoint}},
			SSH:       cfg,
		},
	}))
	if err == nil {
		_ = c.Close()

		t.Fatalf("New succeeded, want %s", want)
	}

	e, ok := errors.AsType[*Error](err)
	if !ok {
		t.Fatalf("New err = %v (%T), want *loconvert.Error", err, err)
	}

	if e.Code != want {
		t.Fatalf("New code = %s, want %s (err: %v)", e.Code, want, err)
	}
}

// assertPDFOutput proves the destination is a non-empty PDF.
func assertPDFOutput(t *testing.T, path string) {
	t.Helper()

	info, err := os.Stat(path) //nolint:gosec // The path is a test output in a runner-controlled temporary directory.
	if err != nil {
		t.Fatalf("stat %s: %v", path, err)
	}

	if info.Size() == 0 {
		t.Fatalf("output %s is empty", path)
	}

	head := make([]byte, len("%PDF-"))

	f, err := os.Open(path) //nolint:gosec // path is a t.TempDir output of this test.
	if err != nil {
		t.Fatalf("open %s: %v", path, err)
	}
	defer func() { _ = f.Close() }()

	if _, err := io.ReadFull(f, head); err != nil {
		t.Fatalf("read %s: %v", path, err)
	}

	if string(head) != "%PDF-" {
		t.Fatalf("output %s does not start with the PDF signature (got %q)", path, head)
	}
}

// writeForeignKnownHosts writes a known_hosts file that pins a host key the
// server does not own, so verification must fail.
func writeForeignKnownHosts(t *testing.T, sshAddr string) string {
	t.Helper()

	host, port, err := net.SplitHostPort(sshAddr)
	if err != nil {
		t.Fatalf("%s=%q is not host:port: %v", sshAddrEnv, sshAddr, err)
	}

	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate foreign host key: %v", err)
	}

	sshPub, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatalf("marshal foreign host key: %v", err)
	}

	key := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(sshPub)))

	var content strings.Builder

	fmt.Fprintf(&content, "%s %s\n", host, key)

	if port != "22" {
		fmt.Fprintf(&content, "[%s]:%s %s\n", host, port, key)
	}

	path := filepath.Join(t.TempDir(), "known_hosts")
	if err := os.WriteFile(path, []byte(content.String()), 0o600); err != nil {
		t.Fatalf("write known_hosts: %v", err)
	}

	return path
}

// writeEphemeralPrivateKey writes a private key that no account authorizes.
func writeEphemeralPrivateKey(t *testing.T) string {
	t.Helper()

	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate unauthorized key: %v", err)
	}

	block, err := ssh.MarshalPrivateKey(priv, "lo-convert-e2e-unauthorized")
	if err != nil {
		t.Fatalf("marshal unauthorized key: %v", err)
	}

	path := filepath.Join(t.TempDir(), "id_ed25519")
	if err := os.WriteFile(path, pem.EncodeToMemory(block), 0o600); err != nil {
		t.Fatalf("write unauthorized key: %v", err)
	}

	return path
}

// closedLoopbackEndpoint returns a loopback address nothing listens on, so the
// SSH server must refuse the direct-tcpip forward.
func closedLoopbackEndpoint(t *testing.T) string {
	t.Helper()

	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve a free port: %v", err)
	}

	addr := l.Addr().String()

	if err := l.Close(); err != nil {
		t.Fatalf("close reserved listener: %v", err)
	}

	return addr
}
