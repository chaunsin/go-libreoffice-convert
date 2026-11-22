// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package loconvert

import (
	"context"
	"errors"
	"net"
	"testing"

	"github.com/chaunsin/go-libreoffice-convert/transport"
)

// failingTransport stands in for a tunnel that cannot reach the remote UNO
// target, exercising the New orchestration error path without LibreOffice.
type failingTransport struct{ err error }

func (f failingTransport) DialContext(context.Context, string, string) (net.Conn, error) {
	return nil, f.err
}

func TestNewRemoteDialFailure(t *testing.T) {
	cfg := Config{
		Mode: ModeRemote,
		Remote: RemoteConfig{
			Endpoints: []Endpoint{{ID: "w1", Address: "127.0.0.1:1"}},
			Transport: failingTransport{err: errors.New("tunnel down")},
		},
	}

	_, err := New(WithConfig(cfg))

	var e *Error
	if !errors.As(err, &e) {
		t.Fatalf("New err = %v, want *Error", err)
	}

	if e.Code != ErrUNOConnect {
		t.Fatalf("New code = %s, want %s", e.Code, ErrUNOConnect)
	}
}

func TestNewInvalidMode(t *testing.T) {
	_, err := New(WithConfig(Config{Mode: Mode(99)}))

	var e *Error
	if !errors.As(err, &e) || e.Code != ErrInvalidConfig {
		t.Fatalf("New err = %v, want INVALID_CONFIG", err)
	}
}

func TestClosedConverter(t *testing.T) {
	c := &Converter{}
	c.closed.Store(true)

	ctx := context.Background()

	if _, err := c.Convert(ctx, &Request{InputPath: "in", OutputPath: "out", OutputFormat: "pdf"}); !isCode(err, ErrClosed) {
		t.Fatalf("Convert after Close = %v, want SDK_CLOSED", err)
	}

	if err := c.HealthCheck(ctx); !isCode(err, ErrClosed) {
		t.Fatalf("HealthCheck after Close = %v, want SDK_CLOSED", err)
	}

	if _, err := c.Capabilities(ctx); !isCode(err, ErrClosed) {
		t.Fatalf("Capabilities after Close = %v, want SDK_CLOSED", err)
	}
}

// contextTransport fails with the caller's context error, standing in for a
// dial that was canceled during startup.
type contextTransport struct{}

func (contextTransport) DialContext(ctx context.Context, _, _ string) (net.Conn, error) {
	return nil, ctx.Err()
}

func TestNewWithContextCanceled(t *testing.T) {
	cfg := Config{
		Mode: ModeRemote,
		Remote: RemoteConfig{
			Endpoints: []Endpoint{{ID: "w1", Address: "127.0.0.1:1"}},
			Transport: contextTransport{},
		},
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := NewWithContext(ctx, WithConfig(cfg))
	if !isCode(err, ErrCanceled) {
		t.Fatalf("NewWithContext error = %v, want CONVERSION_CANCELED", err)
	}
}

func TestNewStartupTransportErrorKeepsCode(t *testing.T) {
	cfg := Config{
		Mode: ModeRemote,
		Remote: RemoteConfig{
			Endpoints: []Endpoint{{ID: "w1", Address: "127.0.0.1:1"}},
			Transport: failingTransport{err: transport.ErrSSHHostKey},
		},
	}

	_, err := NewWithContext(context.Background(), WithConfig(cfg))
	if !isCode(err, ErrSSHHostKey) {
		t.Fatalf("NewWithContext error = %v, want SSH_HOST_KEY_INVALID", err)
	}
}

func isCode(err error, code ErrorCode) bool {
	var e *Error
	return errors.As(err, &e) && e.Code == code
}
