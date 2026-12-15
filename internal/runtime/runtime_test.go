// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package runtime_test

import (
	"context"
	"testing"

	"github.com/chaunsin/go-libreoffice-convert/internal/runtime"
	"github.com/chaunsin/go-libreoffice-convert/internal/runtime/remote"
	"github.com/chaunsin/go-libreoffice-convert/internal/runtime/standalone"
	"github.com/chaunsin/go-libreoffice-convert/transport"
)

// Compile-time checks: ensure standalone and remote both implement runtime.Runtime.
var (
	_ runtime.Runtime = (*standalone.Runtime)(nil)
	_ runtime.Runtime = (*remote.Runtime)(nil)
)

func TestRemoteRuntimeFulfillsRuntimeInterface(t *testing.T) {
	tr := transport.NewTCP()
	cfg := remote.Config{
		Endpoints: []remote.Endpoint{
			{ID: "w1", Address: "127.0.0.1:2002"},
			{ID: "w2", Address: "127.0.0.1:2003"},
		},
		Transport: tr,
	}

	rImpl, err := remote.New(cfg)
	if err != nil {
		t.Fatalf("remote.New: %v", err)
	}

	// Assign to runtime.Runtime interface
	var r runtime.Runtime = rImpl

	if r.Transport() != tr {
		t.Fatal("Transport() did not return configured transport")
	}

	eps := r.Endpoints()
	if len(eps) != 2 || eps[0] != "127.0.0.1:2002" || eps[1] != "127.0.0.1:2003" {
		t.Fatalf("Endpoints() mismatch: %v", eps)
	}

	if err := r.Start(context.Background()); err != nil {
		t.Fatalf("Start() failed: %v", err)
	}

	if err := r.Close(); err != nil {
		t.Fatalf("Close() failed: %v", err)
	}
}
