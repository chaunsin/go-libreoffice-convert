// Copyright (c) 2024-2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

// Command fakelo is a test stand-in for soffice used only by the standalone
// runtime tests. It listens on the loopback port named in --accept and accepts
// connections until killed. It speaks no UNO; it exists to exercise process
// supervision and restart without a real LibreOffice install.
package main

import (
	"net"
	"os"
	"strings"
)

func main() {
	port := acceptPort(os.Args[1:])
	if port == "" {
		os.Exit(2)
	}

	l, err := net.Listen("tcp", "127.0.0.1:"+port)
	if err != nil {
		os.Exit(3)
	}
	defer func() { _ = l.Close() }()

	for {
		conn, err := l.Accept()
		if err != nil {
			return
		}
		_ = conn.Close()
	}
}

func acceptPort(args []string) string {
	for _, a := range args {
		if !strings.HasPrefix(a, "--accept=") {
			continue
		}
		for _, part := range strings.Split(a, ",") {
			if !strings.HasPrefix(part, "port=") {
				continue
			}
			port := strings.TrimPrefix(part, "port=")
			if i := strings.IndexByte(port, ';'); i >= 0 {
				port = port[:i]
			}
			return port
		}
	}
	return ""
}