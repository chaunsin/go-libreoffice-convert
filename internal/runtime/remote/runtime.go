// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

// Package remote implements the Remote run mode: the SDK connects to
// separately deployed LibreOffice endpoints through an SSH tunnel (or an
// explicit custom transport). It never starts or stops remote processes
// (docs/design.md §7).
package remote

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/chaunsin/go-libreoffice-convert/internal/runtime"
	"github.com/chaunsin/go-libreoffice-convert/transport"
)

var _ runtime.Runtime = (*Runtime)(nil)

// Endpoint is one remote UNO target reachable from the SSH server
// (design.md §7.2). Address is what the SSH server can reach, not a public
// address of the Go client.
type Endpoint struct {
	ID      string
	Network string
	Address string
}

// Config mirrors the public loconvert.RemoteConfig (design.md §8.5).
type Config struct {
	Endpoints []Endpoint
	SSH       transport.SSHConfig
	Transport transport.Transport
	// ConnectTimeout is kept for config symmetry but not consulted: the worker
	// pool bounds every dial (initial and reconnect) with its DialTimeout.
	ConnectTimeout time.Duration
}

// Runtime owns the remote endpoints and the secure transport used to reach
// them. Connection health, failure isolation and reconnection are handled by
// the shared worker pool, which re-runs the UNO handshake on every reconnect
// (design.md §7.4).
type Runtime struct {
	cfg Config
	tr  transport.Transport
}

// New validates the endpoints and builds the transport. SSH and a custom
// transport are mutually exclusive; plaintext TCP is never a default
// (design.md §8.5).
func New(cfg Config) (*Runtime, error) { //nolint:gocritic // hugeParam: Config is a value-type constructor argument, symmetric with standalone.New.
	if len(cfg.Endpoints) == 0 {
		return nil, errors.New("remote: at least one endpoint is required")
	}

	for _, ep := range cfg.Endpoints {
		if ep.Address == "" {
			return nil, fmt.Errorf("remote: endpoint %q has no address", ep.ID)
		}
	}

	hasSSH := cfg.SSH.Address != ""
	if hasSSH && cfg.Transport != nil {
		return nil, errors.New("remote: SSH and custom Transport are mutually exclusive")
	}

	var tr transport.Transport

	switch {
	case cfg.Transport != nil:
		tr = cfg.Transport
	case hasSSH:
		t, err := transport.NewSSH(cfg.SSH)
		if err != nil {
			return nil, err
		}

		tr = t
	default:
		return nil, errors.New("remote: a secure transport is required (set SSH or an explicit Transport)")
	}

	return &Runtime{cfg: cfg, tr: tr}, nil
}

// Start validates readiness. Remote connections are dialed lazily by the
// engine, so there is no process to launch here.
func (r *Runtime) Start(_ context.Context) error { return nil }

// Endpoints returns the configured remote addresses.
func (r *Runtime) Endpoints() []string {
	out := make([]string, 0, len(r.cfg.Endpoints))
	for _, ep := range r.cfg.Endpoints {
		out = append(out, ep.Address)
	}
	return out
}

// Transport returns the SSH or custom transport.
func (r *Runtime) Transport() transport.Transport { return r.tr }

// Close releases nothing: remote LibreOffice processes are not owned by the
// SDK (design.md §7.1, §18.5).
func (r *Runtime) Close() error { return nil }
