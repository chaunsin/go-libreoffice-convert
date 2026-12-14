// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package remote

import (
	"context"
	"errors"
	"testing"

	"github.com/chaunsin/go-libreoffice-convert/transport"
)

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
