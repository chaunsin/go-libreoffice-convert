// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package transport

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"syscall"
	"time"
)

type pipeAddr string

func (pipeAddr) Network() string  { return "pipe" }
func (p pipeAddr) String() string { return string(p) }

type pipeConn struct {
	*os.File

	addr pipeAddr
}

func (c *pipeConn) LocalAddr() net.Addr  { return c.addr }
func (c *pipeConn) RemoteAddr() net.Addr { return c.addr }

func dialPipe(ctx context.Context, name string) (net.Conn, error) {
	// The acceptor passes osl::Security, so the name embeds the process user
	// SID (sal/osl/w32/{pipe,security}.cxx in core 34554daa).
	token, err := syscall.OpenCurrentProcessToken()
	if err != nil {
		return nil, fmt.Errorf("transport: open Windows user token: %w", err)
	}
	defer func() { _ = token.Close() }()

	user, err := token.GetTokenUser()
	if err != nil {
		return nil, fmt.Errorf("transport: resolve Windows pipe owner: %w", err)
	}

	sid, err := user.User.Sid.String()
	if err != nil {
		return nil, fmt.Errorf("transport: format Windows pipe owner: %w", err)
	}

	p := "\\\\.\\pipe\\OSL_PIPE_" + sid + "_" + name

	path, err := syscall.UTF16PtrFromString(p)
	if err != nil {
		return nil, err
	}

	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()

	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}

		file, err := syscall.CreateFile(path, syscall.GENERIC_READ|syscall.GENERIC_WRITE, 0, nil,
			syscall.OPEN_EXISTING, syscall.FILE_FLAG_OVERLAPPED, 0)
		if err == nil {
			conn := &pipeConn{File: os.NewFile(uintptr(file), p), addr: pipeAddr(name)}
			if deadlineErr := conn.SetDeadline(time.Time{}); deadlineErr != nil {
				_ = conn.Close()
				return nil, fmt.Errorf("transport: configure pipe deadlines: %w", deadlineErr)
			}
			return conn, nil
		}

		const errorPipeBusy syscall.Errno = 231
		if !errors.Is(err, errorPipeBusy) {
			return nil, fmt.Errorf("transport: open UNO pipe: %w", err)
		}

		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-ticker.C:
		}
	}
}
