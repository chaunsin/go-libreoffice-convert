// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

// Command fakelo is a test stand-in for soffice used only by the standalone
// runtime tests. It listens on the loopback port named in --accept and accepts
// connections until killed. It speaks no UNO; it exists to exercise process
// supervision and restart without a real LibreOffice install.
//
// With FAKELLO_SPAWN_CHILD set it also starts a long-lived grandchild in its own
// process group and prints the grandchild pid to stdout, so tests can verify
// group-wide termination. With --hold it just sleeps (the grandchild mode).
package main

import (
	"net"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"time"
)

func main() {
	args := os.Args[1:]
	if slices.Contains(args, "--hold") {
		time.Sleep(time.Hour)
		return
	}

	port := acceptPort(args)
	if port == "" {
		os.Exit(2)
	}

	l, err := net.Listen("tcp", "127.0.0.1:"+port)
	if err != nil {
		os.Exit(3)
	}
	defer func() { _ = l.Close() }()

	if os.Getenv("FAKELLO_SPAWN_CHILD") != "" {
		spawnChild()
	}

	for {
		conn, err := l.Accept()
		if err != nil {
			return
		}
		_ = conn.Close()
	}
}

// spawnChild is deliberately not waited on: the grandchild outlives fakelo
// unless the whole process group is killed, mirroring the orphaned soffice.bin
// scenario.
func spawnChild() {
	exe, err := os.Executable()
	if err != nil {
		return
	}

	cmd := exec.Command(exe, "--hold") //nolint:gosec // G204: re-executing this test binary itself as the grandchild.
	if err := cmd.Start(); err != nil {
		return
	}

	_, _ = os.Stdout.WriteString("grandchild " + strconv.Itoa(cmd.Process.Pid) + "\n")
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
