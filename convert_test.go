// Copyright (c) 2024-2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package loconvert

import (
	"context"
	"errors"
	"net"
	"testing"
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
			Endpoints: []Endpoint{{ID: "w1", Network: "tcp", Address: "127.0.0.1:1"}},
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

func isCode(err error, code ErrorCode) bool {
	var e *Error
	return errors.As(err, &e) && e.Code == code
}
