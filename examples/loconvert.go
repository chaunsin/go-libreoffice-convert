// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"

	loconvert "github.com/chaunsin/go-libreoffice-convert"
	"github.com/chaunsin/go-libreoffice-convert/transport"
)

// sceneStandalone demonstrates the root loconvert API in Standalone mode: the
// SDK discovers, starts and manages its own headless LibreOffice process, then
// converts through the shared engine. Unlike the other scenes this one starts
// LibreOffice, so it requires a local installation (or LO_EXECUTABLE).
func sceneStandalone(ctx context.Context, args []string) error {
	src, err := firstSource(args)
	if err != nil {
		return err
	}

	dir, err := outputDir()
	if err != nil {
		return err
	}

	cfg := loconvert.Config{
		Mode: loconvert.ModeStandalone,
		Standalone: loconvert.StandaloneConfig{
			WorkerCount:    1,
			StartupTimeout: 30 * time.Second,
		},
		Pool:    loconvert.PoolConfig{MaxWorkers: 1},
		Timeout: loconvert.TimeoutConfig{TaskTimeout: 60 * time.Second},
	}

	c, err := loconvert.New(loconvert.WithConfig(cfg))
	if err != nil {
		return fmt.Errorf("loconvert.New (standalone): %w", err)
	}
	defer func() { _ = c.Close() }()

	printVersion("standalone", c.Version())

	res, err := c.Convert(ctx, &loconvert.Request{
		InputPath:    src,
		OutputPath:   filepath.Join(dir, "standalone.pdf"),
		OutputFormat: "pdf",
		Options:      map[string]any{"readOnly": true},
	})
	if err != nil {
		return fmt.Errorf("convert (standalone): %w", err)
	}

	printRootResult("standalone", res)
	return nil
}

// sceneRemote demonstrates the root loconvert API in Remote mode through an
// explicit transport. It connects to an already-running instance (LO_ENDPOINT)
// using TCPTransport, so it starts nothing. For a real deployment set
// Remote.SSH (host key verified, key-based auth) instead of Remote.Transport.
func sceneRemote(ctx context.Context, args []string) error {
	src, err := firstSource(args)
	if err != nil {
		return err
	}

	dir, err := outputDir()
	if err != nil {
		return err
	}

	cfg := loconvert.Config{
		Mode: loconvert.ModeRemote,
		Remote: loconvert.RemoteConfig{
			Endpoints: []loconvert.Endpoint{
				{ID: "worker-001", Address: endpoint()},
			},
			Transport: transport.NewTCP(),
		},
		Timeout: loconvert.TimeoutConfig{TaskTimeout: 60 * time.Second},
	}

	c, err := loconvert.New(loconvert.WithConfig(cfg))
	if err != nil {
		return fmt.Errorf("loconvert.New (remote): %w", err)
	}
	defer func() { _ = c.Close() }()

	printVersion("remote", c.Version())

	if healthErr := c.HealthCheck(ctx); healthErr != nil {
		return fmt.Errorf("healthCheck (remote): %w", healthErr)
	}

	res, err := c.Convert(ctx, &loconvert.Request{
		InputPath:    src,
		OutputPath:   filepath.Join(dir, "remote.pdf"),
		OutputFormat: "pdf",
		Options:      map[string]any{"readOnly": true},
	})
	if err != nil {
		return fmt.Errorf("convert (remote): %w", err)
	}

	printRootResult("remote", res)
	return nil
}

func printVersion(label string, v loconvert.VersionInfo) {
	_, _ = fmt.Fprintf(os.Stdout, "%s: libreoffice %d.%d.%d (raw=%q buildID=%q)\n",
		label, v.Major, v.Minor, v.Patch, v.Raw, v.BuildID)
}

func printRootResult(label string, res *loconvert.Result) {
	_, _ = fmt.Fprintf(os.Stdout, "%s: worker=%s format=%s filter=%s size=%dB validated=%t total=%s -> %s\n",
		label, res.WorkerID, res.OutputFormat, res.FilterName, res.Size, res.OutputValidated,
		res.Duration.Round(time.Millisecond), res.OutputPath)
}
