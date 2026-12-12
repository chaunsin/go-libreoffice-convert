// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package transport

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
)

// dialPipe uses LibreOffice's UID-specific pipe name (io/source/acceptor/
// acc_pipe.cxx and sal/osl/unx/pipe.cxx in core 34554daa).
func dialPipe(ctx context.Context, name string) (net.Conn, error) {
	dialer := net.Dialer{}

	socket := "OSL_PIPE_" + strconv.Itoa(os.Getuid()) + "_" + name
	for _, dir := range []string{"/tmp", "/var/tmp"} {
		conn, err := dialer.DialContext(ctx, "unix", filepath.Join(dir, socket))
		if err == nil {
			return conn, nil
		}

		if !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("transport: dial UNO pipe: %w", err)
		}
	}
	return nil, fmt.Errorf("transport: UNO pipe %q: %w", name, os.ErrNotExist)
}
