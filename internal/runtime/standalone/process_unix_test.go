// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package standalone

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestStopKillsProcessGroup verifies that stopping a worker reaps grandchildren
// in its process group, not just the direct child (the orphaned soffice.bin
// scenario). Without group signaling the grandchild survives stop.
//
// This test deliberately uses a real child process: process-group membership,
// SIGKILL delivery and reaping are OS behaviors that an in-memory test double
// cannot reproduce. Other supervision tests use the same fake LO binary but
// observe process handles and done channels rather than asserting timing.
func TestStopKillsProcessGroup(t *testing.T) {
	exe := buildFakeLO(t)
	t.Setenv("FAKELLO_SPAWN_CHILD", "1")

	port, err := allocPort()
	if err != nil {
		if isSandboxNetworkErr(err) {
			t.Skipf("skipping: allocPort failed due to sandbox restriction: %v", err)
		}

		t.Fatalf("allocPort: %v", err)
	}

	dirs := workerDirs{profile: t.TempDir(), tmp: t.TempDir(), logs: t.TempDir()}

	p, err := startProcess(exe, port, dirs)
	if err != nil {
		t.Fatalf("startProcess: %v", err)
	}

	if err := waitReady(context.Background(), p, port, 5*time.Second); err != nil {
		if isSandboxNetworkErr(err) {
			t.Skipf("skipping: waitReady failed due to sandbox restriction: %v", err)
		}

		t.Fatalf("waitReady: %v", err)
	}

	gpid := waitGrandchildPid(t, filepath.Join(dirs.logs, "soffice.log"))

	if err := p.stop(2 * time.Second); err != nil {
		t.Fatalf("stop: %v", err)
	}

	deadline := time.Now().Add(5 * time.Second)
	for syscall.Kill(gpid, 0) == nil {
		if time.Now().After(deadline) {
			t.Fatalf("grandchild %d survived process-group stop", gpid)
		}

		time.Sleep(20 * time.Millisecond)
	}
}

func waitGrandchildPid(t *testing.T, logPath string) int {
	t.Helper()

	deadline := time.Now().Add(5 * time.Second)

	for time.Now().Before(deadline) {
		data, err := os.ReadFile(logPath)
		if err == nil {
			for line := range strings.SplitSeq(string(data), "\n") {
				if pid, ok := strings.CutPrefix(line, "grandchild "); ok {
					if n, aerr := strconv.Atoi(pid); aerr == nil {
						return n
					}
				}
			}
		}

		time.Sleep(20 * time.Millisecond)
	}

	t.Fatal("grandchild pid never appeared in the worker log")
	return 0
}
