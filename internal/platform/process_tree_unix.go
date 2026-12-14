// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package platform

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os/exec"
	"strconv"
	"strings"
)

// ProcessTree identifies a process group owned by the runtime.
type ProcessTree struct {
	pgid int
}

// StartProcessTree starts the supplied command in a new process group.
func StartProcessTree(cmd *exec.Cmd) (*ProcessTree, error) {
	SetProcessGroup(cmd)

	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return &ProcessTree{pgid: cmd.Process.Pid}, nil
}

// Close releases the process-tree ownership handle. Unix groups have no
// separate handle, and the Standalone runtime owns their shutdown signals.
func (*ProcessTree) Close() error { return nil }

// VerifyTCPPeer is unsupported on Unix; Standalone uses process group signals.
func (*ProcessTree) VerifyTCPPeer(net.Conn) error { return errors.ErrUnsupported }

// ResidentBytes sums RSS for the launcher's group, including child processes.
func (t *ProcessTree) ResidentBytes(ctx context.Context) (int64, error) {
	output, err := exec.CommandContext(ctx, "ps", "-axo", "pgid=,rss=").Output()
	if err != nil {
		return 0, fmt.Errorf("sample process group RSS: %w", err)
	}

	group := strconv.Itoa(t.pgid)

	var total int64

	for line := range strings.SplitSeq(string(output), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 || fields[0] != group {
			continue
		}

		kib, err := strconv.ParseInt(fields[1], 10, 64)
		if err != nil {
			return 0, fmt.Errorf("parse process RSS: %w", err)
		}

		total += kib << 10
	}
	return total, nil
}
