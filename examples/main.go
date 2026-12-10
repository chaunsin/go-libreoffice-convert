// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

// Command examples demonstrates the go-libreoffice-convert SDK across common
// scenarios, using the public loconvert and transport packages. Except for
// "standalone", it never starts LibreOffice: point LO_ENDPOINT (or
// EXAMPLE_ENDPOINT) at an already-running headless URP instance. The
// "standalone" scene shows the root loconvert API starting and managing its
// own LibreOffice process.
//
//	go run ./examples basic
//	go run ./examples stream-io
//	go run ./examples scenes        # list every scenario
//
// See examples/README.md for prerequisites and the full scenario table.
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	loconvert "github.com/chaunsin/go-libreoffice-convert"
	"github.com/chaunsin/go-libreoffice-convert/transport"
)

const defaultEndpoint = "127.0.0.1:2002"

func run(args []string) error {
	if len(args) == 0 {
		usage(os.Stdout)
		return errors.New("missing scenario name")
	}

	if args[0] == "scenes" {
		for _, name := range sceneNames() {
			_, _ = fmt.Fprintln(os.Stdout, name)
		}
		return nil
	}

	scene, ok := sceneFuncs()[args[0]]
	if !ok {
		usage(os.Stdout)
		return fmt.Errorf("unknown scenario %q", args[0])
	}

	ctx, cancel := taskCtx()
	defer cancel()

	return scene(ctx, args[1:])
}

type sceneFunc func(ctx context.Context, args []string) error

func sceneFuncs() map[string]sceneFunc {
	return map[string]sceneFunc{
		"basic":        sceneBasic,
		"stream-io":    sceneStreamIO,
		"filter-data":  sceneFilterData,
		"batch":        sceneBatch,
		"pipeline":     scenePipeline,
		"iter":         sceneIter,
		"capabilities": sceneCapabilities,
		"options":      sceneOptions,
		"passwords":    scenePasswords,
		"interaction":  sceneInteraction,
		"errors":       sceneErrors,
		"metrics":      sceneMetrics,
		"multiworker":  sceneMultiWorker,
		"remote":       sceneRemote,
		"standalone":   sceneStandalone,
	}
}

func sceneNames() []string {
	names := make([]string, 0, len(sceneFuncs()))
	for name := range sceneFuncs() {
		names = append(names, name)
	}

	slices.Sort(names)
	return names
}

func usage(w *os.File) {
	_, _ = fmt.Fprintln(w, "usage: go run ./examples <scenario> [args]")
	_, _ = fmt.Fprintln(w, "\nscenarios:")
	_, _ = fmt.Fprintln(w, "  "+strings.Join(sceneNames(), "\n  "))
	_, _ = fmt.Fprintln(w, "\nenv: LO_ENDPOINT / EXAMPLE_ENDPOINT, EXAMPLE_FIXTURE_DIR, EXAMPLE_ENDPOINTS, LO_EXECUTABLE (standalone only), LO_PASSWORD (interaction only)")
}

// endpoint resolves the URP endpoint shared by every scenario.
func endpoint() string {
	if v := os.Getenv("LO_ENDPOINT"); v != "" {
		return v
	}

	if v := os.Getenv("EXAMPLE_ENDPOINT"); v != "" {
		return v
	}
	return defaultEndpoint
}

// fixtureDir points at the repository's conversion fixtures. Override it when
// running the examples from outside the repository tree. The fallback keeps
// `go test ./examples` (whose cwd is the package directory) working.
func fixtureDir() string {
	if v := os.Getenv("EXAMPLE_FIXTURE_DIR"); v != "" {
		return v
	}

	root := filepath.Join("internal", "engine", "testdata")
	if _, err := os.Stat(root); err == nil {
		return root
	}
	return filepath.Join("..", root)
}

// fixture resolves one of the checked-in sample documents.
func fixture(name string) (string, error) {
	path := filepath.Join(fixtureDir(), name)

	if _, err := os.Stat(path); err != nil {
		return "", fmt.Errorf("fixture %q not found (run from the repository root or set EXAMPLE_FIXTURE_DIR): %w", path, err)
	}
	return path, nil
}

// fixtures returns the three sample documents (DOCX/XLSX/PPTX).
func fixtures() ([]string, error) {
	names := []string{"sample.docx", "sample.xlsx", "sample.pptx"}
	paths := make([]string, 0, len(names))

	for _, name := range names {
		path, err := fixture(name)
		if err != nil {
			return nil, err
		}

		paths = append(paths, path)
	}
	return paths, nil
}

// sources uses caller-provided paths, or falls back to the checked-in samples.
func sources(args []string) ([]string, error) {
	if len(args) > 0 {
		return args, nil
	}
	return fixtures()
}

func taskCtx() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), 2*time.Minute)
}

// newConverter builds a Converter with the shared endpoint; extra options
// (limits, buffering, health checks) can be layered on top. Remote mode with
// an explicit TCPTransport connects to the already-running instance without
// starting anything; a real deployment would use Remote.SSH instead.
func newConverter(opts ...loconvert.Option) (*loconvert.Converter, error) {
	cfg := loconvert.Config{
		Mode: loconvert.ModeRemote,
		Remote: loconvert.RemoteConfig{
			Endpoints: []loconvert.Endpoint{{ID: "example", Address: endpoint()}},
			Transport: transport.NewTCP(),
		},
	}

	all := append([]loconvert.Option{loconvert.WithConfig(cfg)}, opts...)

	c, err := loconvert.New(all...)
	if err != nil {
		return nil, fmt.Errorf("loconvert.New: %w", err)
	}
	return c, nil
}

// outputDir creates a private directory for this run's PDFs, so examples do
// not write into the repository.
func outputDir() (string, error) {
	dir, err := os.MkdirTemp("", "lo-example-")
	if err != nil {
		return "", fmt.Errorf("create output dir: %w", err)
	}
	return dir, nil
}

func baseRequest(src, dst string) *loconvert.Request {
	return &loconvert.Request{
		InputPath:    src,
		OutputPath:   dst,
		OutputFormat: "pdf",
		Options:      map[string]any{"readOnly": true},
	}
}

// firstSource picks the first caller path or the DOCX fixture.
func firstSource(args []string) (string, error) {
	if len(args) > 0 {
		return args[0], nil
	}
	return fixture("sample.docx")
}

// printResult renders the parts of Result most useful when learning the API.
func printResult(label string, res *loconvert.Result) {
	_, _ = fmt.Fprintf(os.Stdout, "%s: filter=%s size=%dB validated=%t load=%s export=%s total=%s\n",
		label, res.FilterName, res.Size, res.OutputValidated,
		res.LoadDuration.Round(time.Millisecond), res.ExportDuration.Round(time.Millisecond),
		res.Duration.Round(time.Millisecond))
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, "example:", err)

		os.Exit(1)
	}
}
