// Copyright (c) 2024-2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

// Package runtime defines the connection-target abstraction shared by the
// Standalone and Remote runtimes (docs/design.md §6, §7). A Runtime owns the
// endpoints a Converter dials and the transport used to reach them; the UNO
// bridge and conversion engine stay identical across both modes.
package runtime

import (
	"context"

	"github.com/chaunsin/go-libreoffice-convert/transport"
)

// Runtime brings up the connection targets for one Converter and releases
// them on Close. Standalone manages local LibreOffice processes; Remote
// connects to separately deployed ones through a tunnel.
// Runtime is a cross-package contract: the standalone and remote subpackages
// implement it and the root loconvert package consumes it, so it is deliberately
// not referenced within this package (iface's "unused within package" rule).
type Runtime interface { //nolint:iface // see above: implemented and consumed by other packages.
	// Start brings the runtime up before the engine dials (standalone: launch
	// processes and wait for the acceptor; remote: validate the transport).
	Start(ctx context.Context) error
	// Endpoints returns one UNO endpoint per worker.
	Endpoints() []string
	// Transport returns the transport used to dial the endpoints.
	Transport() transport.Transport
	// Close releases runtime-owned resources. It never touches processes the
	// SDK did not start.
	Close() error
}
