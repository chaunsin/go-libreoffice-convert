// Copyright (c) 2026-2027 chaunsin
// SPDX-License-Identifier: Apache-2.0

// Package remote implements the Remote run mode: the SDK connects to
// separately deployed LibreOffice endpoints through an SSH tunnel (or an
// explicit custom transport). It never starts or stops remote processes
// (docs/design.md §7).
package remote

import (
	"context"
	"fmt"
	"net"
	"strings"

	"github.com/chaunsin/go-libreoffice-convert/internal/runtime"
	"github.com/chaunsin/go-libreoffice-convert/transport"
)

var _ runtime.Runtime = (*Runtime)(nil)

// Endpoint describes one remote UNO target (design.md §7.2).
type Endpoint struct {
	// Transport, when non-nil, overrides the Config default transport for this
	// endpoint. For a pipe:// Address it is still called with ("pipe", name).
	Transport transport.Transport
	ID        string
	// Address is a host:port reachable from the SSH server for TCP endpoints
	// (not a public address of the Go client), or pipe://NAME for a local UNO
	// pipe on the SDK host (which bypasses SSH under the default pipe route).
	Address string
}

// Config mirrors the public loconvert.RemoteConfig (design.md §8.5).
type Config struct {
	Endpoints []Endpoint
	// SSH enables an SSH tunnel only when SSH.Address != "" and is then mutually
	// exclusive with Transport. Local pipe:// endpoints using the default
	// PipeTransport route bypass SSH.
	SSH transport.SSHConfig
	// Transport is the fallback transport for endpoints that have neither a
	// non-nil Endpoint.Transport nor the default pipe:// route. Plaintext TCP is
	// never a default: any endpoint without its own route requires SSH or Transport.
	Transport transport.Transport
}

// Runtime owns the remote endpoints and the secure transport used to reach
// them. Connection health, failure isolation and reconnection are handled by
// the shared worker pool, which re-runs the UNO handshake on every reconnect
// (design.md §7.4).
type Runtime struct {
	cfg Config
	tr  transport.Transport
}

// New validates the endpoints and builds the transport. SSH (when SSH.Address
// is non-empty) and a custom Config.Transport are mutually exclusive; plaintext
// TCP is never a default (design.md §8.5). Endpoints that all have their own
// pipe:// route (default PipeTransport or Endpoint.Transport) do not require
// SSH or Config.Transport.
func New(cfg Config) (*Runtime, error) {
	if len(cfg.Endpoints) == 0 {
		return nil, fmt.Errorf("%w: remote mode requires at least one endpoint", transport.ErrConfig)
	}

	endpoints := make([]Endpoint, len(cfg.Endpoints))
	for i, ep := range cfg.Endpoints {
		ep.Address = strings.TrimSpace(ep.Address)
		if ep.Address == "" {
			return nil, fmt.Errorf("%w: remote endpoint %q has no address", transport.ErrConfig, ep.ID)
		}

		endpoints[i] = ep
	}

	cfg.Endpoints = endpoints

	hasSSH := cfg.SSH.Address != ""
	if hasSSH && cfg.Transport != nil {
		return nil, fmt.Errorf("%w: SSH and custom Transport are mutually exclusive", transport.ErrConfig)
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
	}

	routes := make(map[string]transport.Transport)

	for _, ep := range cfg.Endpoints {
		addr := ep.Address

		dial := ep.Transport
		if dial == nil && strings.HasPrefix(addr, "pipe://") {
			dial = &transport.PipeTransport{}
		}

		if dial != nil {
			routes[addr] = dial
		} else if tr == nil {
			return nil, fmt.Errorf("%w: remote mode requires SSH or an explicit Transport", transport.ErrConfig)
		}
	}

	if len(routes) > 0 {
		tr = endpointTransport{fallback: tr, routes: routes}
	}

	return &Runtime{cfg: cfg, tr: tr}, nil
}

// Start validates readiness. Remote connections are dialed by the engine
// during NewWithContext (concurrently, all-or-nothing), so there is no
// process to launch here.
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

type endpointTransport struct {
	fallback transport.Transport
	routes   map[string]transport.Transport
}

func (t endpointTransport) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	if dial := t.routes[address]; dial != nil {
		if name, pipe := strings.CutPrefix(address, "pipe://"); pipe {
			return dial.DialContext(ctx, "pipe", name)
		}
		return dial.DialContext(ctx, network, address)
	}

	if t.fallback == nil {
		return nil, fmt.Errorf("%w: no transport for endpoint %q", transport.ErrConfig, address)
	}
	return t.fallback.DialContext(ctx, network, address)
}
