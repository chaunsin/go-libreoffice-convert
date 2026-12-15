// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package remote

import (
	"context"
	"errors"
	"net"
	"testing"

	"github.com/chaunsin/go-libreoffice-convert/transport"
)

type recordTransport struct {
	err     error
	network string
	address string
	calls   int
}

func (t *recordTransport) DialContext(_ context.Context, network, address string) (net.Conn, error) {
	t.network = network
	t.address = address
	t.calls++
	return nil, t.err
}

func TestNewValidation(t *testing.T) {
	cases := []struct {
		name string
		cfg  Config
	}{
		{"no endpoints", Config{Transport: transport.NewTCP()}},
		{"blank address", Config{Endpoints: []Endpoint{{ID: "w1", Address: " \t"}}, Transport: transport.NewTCP()}},
		{"empty address", Config{Endpoints: []Endpoint{{ID: "w1"}}, Transport: transport.NewTCP()}},
		{"ssh and custom", Config{
			Endpoints: []Endpoint{{ID: "w1", Address: "127.0.0.1:2002"}},
			SSH:       transport.SSHConfig{Address: "host:22"},
			Transport: transport.NewTCP(),
		}},
		{"no secure transport", Config{Endpoints: []Endpoint{{ID: "w1", Address: "127.0.0.1:2002"}}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := New(tc.cfg); !errors.Is(err, transport.ErrConfig) {
				t.Fatalf("New error = %v, want transport.ErrConfig", err)
			}
		})
	}
}

func TestNewWithCustomTransport(t *testing.T) {
	tr := transport.NewTCP()
	cfg := Config{
		Endpoints: []Endpoint{
			{ID: "w1", Address: "127.0.0.1:2002"},
			{ID: "w2", Address: "127.0.0.1:2003"},
		},
		Transport: tr,
	}

	r, err := New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	if r.Transport() != tr {
		t.Fatal("Transport() did not return the custom transport")
	}

	eps := r.Endpoints()
	if len(eps) != 2 || eps[0] != "127.0.0.1:2002" || eps[1] != "127.0.0.1:2003" {
		t.Fatalf("Endpoints() = %v", eps)
	}

	if err := r.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}

	if err := r.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

func TestNewSSHKeyError(t *testing.T) {
	cfg := Config{
		Endpoints: []Endpoint{{ID: "w1", Address: "127.0.0.1:2002"}},
		SSH: transport.SSHConfig{
			Address:        "host:22",
			User:           "uno",
			PrivateKeyPath: "/nonexistent/key",
			KnownHostsPath: "/nonexistent/known_hosts",
		},
	}
	if _, err := New(cfg); err == nil {
		t.Fatal("missing SSH key accepted")
	}
}

func TestEndpointsTrimmedAndRouted(t *testing.T) {
	endpointErr := errors.New("endpoint transport")
	fallbackErr := errors.New("fallback transport")
	endpointTr := &recordTransport{err: endpointErr}
	fallbackTr := &recordTransport{err: fallbackErr}

	r, err := New(Config{
		Endpoints: []Endpoint{
			{ID: "w1", Address: " 127.0.0.1:2002 ", Transport: endpointTr},
			{ID: "w2", Address: "127.0.0.1:2003"},
		},
		Transport: fallbackTr,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	eps := r.Endpoints()
	if len(eps) != 2 || eps[0] != "127.0.0.1:2002" || eps[1] != "127.0.0.1:2003" {
		t.Fatalf("Endpoints() = %v, want trimmed addresses", eps)
	}

	ctx := context.Background()

	if _, err := r.Transport().DialContext(ctx, "tcp", "127.0.0.1:2002"); !errors.Is(err, endpointErr) {
		t.Fatalf("endpoint dial error = %v, want %v", err, endpointErr)
	}

	if endpointTr.calls != 1 || fallbackTr.calls != 0 {
		t.Fatalf("endpoint calls = %d, fallback calls = %d; want 1 and 0", endpointTr.calls, fallbackTr.calls)
	}

	if _, err := r.Transport().DialContext(ctx, "tcp", "127.0.0.1:2003"); !errors.Is(err, fallbackErr) {
		t.Fatalf("fallback dial error = %v, want %v", err, fallbackErr)
	}

	if _, err := r.Transport().DialContext(ctx, "tcp", "127.0.0.1:9999"); !errors.Is(err, fallbackErr) {
		t.Fatalf("unlisted dial error = %v, want %v", err, fallbackErr)
	}

	if fallbackTr.calls != 2 {
		t.Fatalf("fallback calls = %d, want 2", fallbackTr.calls)
	}
}

func TestEndpointTransportPipeRoute(t *testing.T) {
	pipeErr := errors.New("pipe transport")
	pipeTr := &recordTransport{err: pipeErr}
	tr := endpointTransport{
		fallback: &recordTransport{},
		routes:   map[string]transport.Transport{"pipe://lo-1": pipeTr},
	}

	if _, err := tr.DialContext(context.Background(), "tcp", "pipe://lo-1"); !errors.Is(err, pipeErr) {
		t.Fatalf("pipe dial error = %v, want %v", err, pipeErr)
	}

	if pipeTr.network != "pipe" || pipeTr.address != "lo-1" {
		t.Fatalf("pipe dial = (%q, %q), want (%q, %q)", pipeTr.network, pipeTr.address, "pipe", "lo-1")
	}
}

func TestNewPipeEndpointDefaultRoute(t *testing.T) {
	r, err := New(Config{
		Endpoints: []Endpoint{{ID: "w1", Address: " pipe://lo-1 "}},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	if eps := r.Endpoints(); len(eps) != 1 || eps[0] != "pipe://lo-1" {
		t.Fatalf("Endpoints() = %v, want [pipe://lo-1]", eps)
	}

	ep, ok := r.Transport().(endpointTransport)
	if !ok {
		t.Fatalf("Transport() = %T, want endpointTransport", r.Transport())
	}

	if _, ok := ep.routes["pipe://lo-1"].(*transport.PipeTransport); !ok {
		t.Fatalf("pipe route = %T, want *transport.PipeTransport", ep.routes["pipe://lo-1"])
	}

	if ep.fallback != nil {
		t.Fatal("fallback transport set without SSH or custom transport")
	}
}

func TestEndpointTransportNoRouteNoFallback(t *testing.T) {
	tr := endpointTransport{routes: map[string]transport.Transport{}}

	if _, err := tr.DialContext(context.Background(), "tcp", "127.0.0.1:2002"); !errors.Is(err, transport.ErrConfig) {
		t.Fatalf("DialContext error = %v, want transport.ErrConfig", err)
	}
}
