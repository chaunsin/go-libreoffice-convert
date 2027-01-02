// Copyright (c) 2026-2027 chaunsin
// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package loconvert

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

func TestIntegrationStandaloneCrashRecovery(t *testing.T) {
	exe := os.Getenv("LO_TEST_SOFFICE")
	if exe == "" {
		t.Skip("LO_TEST_SOFFICE is not set")
	}

	t.Run("idle crash with default Reconnect", func(t *testing.T) {
		c, runtimeDir := startCrashTestConverter(t, exe)
		dir := t.TempDir()

		convertAndCheckPDF(t, c, filepath.Join(dir, "baseline.pdf"))
		killRuntimeGroups(t, runtimeDir)
		waitStandaloneRecovered(t, c)

		convertAndCheckPDF(t, c, filepath.Join(dir, "after-recovery.pdf"))

		m := c.Metrics()
		if m.WorkersRemoved != 0 || m.WorkersIdle != 1 || m.WorkersReconnecting != 0 {
			t.Fatalf("final worker metrics = removed:%d idle:%d reconnecting:%d, want 0/1/0 (full: %+v)",
				m.WorkersRemoved, m.WorkersIdle, m.WorkersReconnecting, m)
		}
	})

	t.Run("in-flight kill with default Reconnect", func(t *testing.T) {
		c, runtimeDir := startCrashTestConverter(t, exe)
		dir := t.TempDir()

		convertAndCheckPDF(t, c, filepath.Join(dir, "baseline.pdf"))

		bgCtx, cancelBg := context.WithCancel(context.Background())

		var bgWG sync.WaitGroup

		bgWG.Go(func() {
			for i := 0; bgCtx.Err() == nil; i++ {
				out := filepath.Join(dir, fmt.Sprintf("inflight-%d.pdf", i))
				_, _ = c.Convert(bgCtx, &Request{
					InputPath:    filepath.Join("testdata", "sample.docx"),
					OutputPath:   out,
					OutputFormat: "pdf",
				})
			}
		})

		stopBg := sync.OnceFunc(func() {
			cancelBg()
			bgWG.Wait()
		})
		defer stopBg()

		// Kill only once the worker is actually busy so the in-flight failure
		// drives Drain -> reconnect. Stop background traffic right after the kill
		// so it cannot keep the single worker Busy and starve idle-state sampling.
		busyDeadline := time.Now().Add(15 * time.Second)
		for c.Metrics().WorkersBusy != 1 {
			if time.Now().After(busyDeadline) {
				t.Fatalf("worker did not become busy before kill: %+v", c.Metrics())
			}

			time.Sleep(5 * time.Millisecond)
		}

		killRuntimeGroups(t, runtimeDir)
		stopBg()
		waitStandaloneRecovered(t, c)

		convertAndCheckPDF(t, c, filepath.Join(dir, "after-recovery.pdf"))

		m := c.Metrics()
		if m.WorkersRemoved != 0 || m.WorkersIdle != 1 || m.WorkersReconnecting != 0 {
			t.Fatalf("final worker metrics = removed:%d idle:%d reconnecting:%d, want 0/1/0 (full: %+v)",
				m.WorkersRemoved, m.WorkersIdle, m.WorkersReconnecting, m)
		}
	})
}

func startCrashTestConverter(t *testing.T, exe string) (*Converter, string) {
	t.Helper()

	runtimeDir := t.TempDir()

	startCtx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()

	c, err := NewWithContext(startCtx, WithConfig(Config{
		Mode: ModeStandalone,
		Standalone: StandaloneConfig{
			Executable:  exe,
			WorkerCount: 1,
			RuntimeDir:  runtimeDir,
		},
		Health: HealthConfig{Interval: 200 * time.Millisecond},
	}))
	if err != nil {
		t.Fatalf("NewWithContext: %v", err)
	}

	t.Cleanup(func() { _ = c.Close() })

	return c, runtimeDir
}

func convertAndCheckPDF(t *testing.T, c *Converter, out string) {
	t.Helper()

	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()

	res, err := c.Convert(ctx, &Request{
		InputPath:    filepath.Join("testdata", "sample.docx"),
		OutputPath:   out,
		OutputFormat: "pdf",
	})
	if err != nil || res == nil || res.Err != nil {
		t.Fatalf("Convert(%s): res=%+v err=%v, want success", out, res, err)
	}

	assertPDFOutput(t, out)
}

func killRuntimeGroups(t *testing.T, runtimeDir string) {
	t.Helper()

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	pgids := make(map[int]struct{})
	selfPID := os.Getpid()
	selfPGID, _ := syscall.Getpgid(selfPID)

	addPGID := func(pgid int) {
		if pgid <= 0 || pgid == selfPGID {
			return
		}

		pgids[pgid] = struct{}{}
	}

	out, err := exec.CommandContext(ctx, "ps", "-axo", "pid=,pgid=,command=").Output()
	switch {
	case err == nil:
		for line := range strings.SplitSeq(string(out), "\n") {
			if !strings.Contains(line, runtimeDir) {
				continue
			}

			fields := strings.Fields(line)
			if len(fields) < 2 {
				continue
			}

			if pid, pidErr := strconv.Atoi(fields[0]); pidErr != nil || pid == selfPID {
				continue
			}

			if pgid, convErr := strconv.Atoi(fields[1]); convErr == nil {
				addPGID(pgid)
			}
		}
	case errors.Is(err, syscall.EPERM) || errors.Is(err, os.ErrPermission):
		// Some macOS hosts block exec of the setuid-root /bin/ps from sandboxed
		// parents. pgrep is not setuid and can list PIDs for group resolution.
		pout, perr := exec.CommandContext(ctx, "pgrep", "-f", runtimeDir).Output() //nolint:gosec // G204: pattern is this test's unique TempDir path.
		if perr != nil {
			t.Fatalf("ps denied (%v) and pgrep -f failed: %v (%s)", err, perr, pout)
		}

		for field := range strings.FieldsSeq(string(pout)) {
			pid, convErr := strconv.Atoi(field)
			if convErr != nil || pid <= 0 || pid == selfPID {
				continue
			}

			if pgid, getErr := syscall.Getpgid(pid); getErr == nil {
				addPGID(pgid)
			}
		}
	default:
		t.Fatalf("ps -axo pid=,pgid=,command=: %v", err)
	}

	if len(pgids) == 0 {
		t.Fatalf("no process groups matched private RuntimeDir %s; ps output:\n%s", runtimeDir, out)
	}

	for pgid := range pgids {
		if killErr := syscall.Kill(-pgid, syscall.SIGKILL); killErr != nil && !errors.Is(killErr, syscall.ESRCH) {
			t.Fatalf("SIGKILL process group %d: %v", pgid, killErr)
		}
	}
}

func waitStandaloneRecovered(t *testing.T, c *Converter) {
	t.Helper()

	deadline := time.Now().Add(25 * time.Second)
	ticker := time.NewTicker(50 * time.Millisecond)

	defer ticker.Stop()

	var last Metrics

	for {
		last = c.Metrics()
		if last.WorkersIdle == 1 && last.WorkersReconnecting == 0 && last.Reconnects >= 1 {
			return
		}

		if time.Now().After(deadline) {
			t.Fatalf("Standalone worker did not recover within 25s: last Metrics = %+v", last)
		}

		select {
		case <-ticker.C:
		case <-t.Context().Done():
			t.Fatalf("context done while waiting for Standalone recovery: %v (last Metrics = %+v)", t.Context().Err(), last)
		}
	}
}
