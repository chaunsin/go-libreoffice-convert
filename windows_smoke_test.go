// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

//go:build windows

package loconvert

import (
	"context"
	"crypto/rand"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chaunsin/go-libreoffice-convert/internal/platform"
	"github.com/chaunsin/go-libreoffice-convert/internal/uno"
	"github.com/chaunsin/go-libreoffice-convert/transport"
)

// Windows real-machine smoke (FR-04 / AC-118 / AC-119). It is gated by
// LO_TEST_WINDOWS_SMOKE so `go test ./...` stays free of external
// dependencies; LO_TEST_SOFFICE must name the LibreOffice executable the
// Standalone runtime launches.
const (
	windowsSmokeEnv   = "LO_TEST_WINDOWS_SMOKE"
	windowsSofficeEnv = "LO_TEST_SOFFICE"
)

// smokeSamples are the three document families converted to PDF.
var smokeSamples = []string{"sample.docx", "sample.xlsx", "sample.pptx"}

// TestWindowsSmoke starts a Standalone runtime on a real Windows LibreOffice,
// converts the three document families to PDF, republishes one output onto an
// existing destination, and proves that Close leaves no export temp file, no
// staging residue and no live staging accounting behind.
func TestWindowsSmoke(t *testing.T) {
	exe := requireWindowsSmoke(t)

	before := windowsImagePIDs(t, filepath.Base(exe))
	children := windowsImagePIDs(t, "soffice.bin")

	root := t.TempDir()
	outDir := filepath.Join(root, "out")
	staging := filepath.Join(root, "staging")

	for _, dir := range []string{outDir, staging} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatalf("create %s: %v", dir, err)
		}
	}

	c, err := New(
		WithConfig(Config{
			Mode:       ModeStandalone,
			Standalone: StandaloneConfig{Executable: exe, WorkerCount: 1},
		}),
		WithTempDir(staging),
	)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	closed := false

	t.Cleanup(func() {
		if !closed {
			_ = c.Close()
		}
	})

	for _, name := range smokeSamples {
		src := filepath.Join("testdata", name)
		dst := filepath.Join(outDir, strings.TrimSuffix(name, filepath.Ext(name))+".pdf")

		windowsConvert(t, c, src, dst, nil)

		// Republish onto the destination that already exists so the
		// existing-target replace path runs on a real Windows filesystem.
		overwrite := true

		windowsConvert(t, c, src, dst, &overwrite)
	}

	if err := c.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	closed = true

	assertNoExportTemp(t, outDir)
	assertDirEmpty(t, staging, "caller-provided staging directory")

	m := c.Metrics()
	if m.TempFilesLive != 0 || m.TempBytesLive != 0 {
		t.Errorf("staging accounting after Close: TempFilesLive=%d TempBytesLive=%d, want 0/0",
			m.TempFilesLive, m.TempBytesLive)
	}

	assertDirectChildExited(t, exe, before)
	assertDirectChildExited(t, "soffice.bin", children)
}

func TestWindowsSmokeRSSRecycle(t *testing.T) {
	exe := requireWindowsSmoke(t)
	before := windowsImagePIDs(t, "soffice.bin")
	c, err := New(WithConfig(Config{
		Mode:       ModeStandalone,
		Standalone: StandaloneConfig{Executable: exe, RestartBackoff: 100 * time.Millisecond},
		Pool:       PoolConfig{MaxMemoryBytes: 1},
	}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	dir := t.TempDir()
	source := filepath.Join("testdata", "sample.docx")
	windowsConvert(t, c, source, filepath.Join(dir, "before.pdf"), nil)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	for c.Metrics().Reconnects == 0 {
		select {
		case <-ctx.Done():
			t.Fatal("over-limit worker was not recycled")
		case <-ticker.C:
		}
	}
	windowsConvert(t, c, source, filepath.Join(dir, "after.pdf"), nil)
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	assertDirectChildExited(t, "soffice.bin", before)
}

func TestWindowsSmokePipe(t *testing.T) {
	exe := requireWindowsSmoke(t)
	before := windowsImagePIDs(t, "soffice.bin")
	profile, err := uno.FileURL(filepath.Join(t.TempDir(), "profile"))
	if err != nil {
		t.Fatal(err)
	}
	name := "lo-ci-" + rand.Text()
	cmd := exec.Command(exe, "--headless", "--norestore", "--nodefault", "--nofirststartwizard", //nolint:gosec // LO_TEST_SOFFICE selects the CI-installed LibreOffice for this test.
		"-env:UserInstallation="+profile, "--accept=pipe,name="+name+";urp;StarOffice.ComponentContext")
	tree, err := platform.StartProcessTree(cmd)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = tree.Close()
		_ = cmd.Wait()
		assertDirectChildExited(t, "soffice.bin", before)
	})
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()

	dialer := &transport.PipeTransport{}
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		conn, dialErr := dialer.DialContext(ctx, "pipe", name)
		if dialErr == nil {
			_ = conn.Close()
			break
		}
		select {
		case <-ctx.Done():
			t.Fatalf("pipe did not become ready: %v", dialErr)
		case <-ticker.C:
		}
	}
	c, err := NewWithContext(ctx, WithConfig(Config{Mode: ModeRemote, Remote: RemoteConfig{
		Endpoints: []Endpoint{{Address: "pipe://" + name}},
	}}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	windowsConvert(t, c, filepath.Join("testdata", "sample.docx"), filepath.Join(t.TempDir(), "pipe.pdf"), nil)
}

// TestWindowsSmokeSDKOwnedStaging covers the SDK-owned staging directory: when
// no TempDir is configured the engine creates a private directory and must
// remove it on Close.
func TestWindowsSmokeSDKOwnedStaging(t *testing.T) {
	exe := requireWindowsSmoke(t)

	tmpRoot := t.TempDir()
	// The engine stages into os.MkdirTemp("", "lo-convert-"), which resolves
	// through os.TempDir(); redirect it so the directory lifecycle is observable.
	t.Setenv("TMP", tmpRoot)
	t.Setenv("TEMP", tmpRoot)

	if got := os.TempDir(); !strings.EqualFold(filepath.Clean(got), filepath.Clean(tmpRoot)) {
		t.Fatalf("os.TempDir() = %q, want the redirected %q", got, tmpRoot)
	}

	c, err := New(WithConfig(Config{
		Mode:       ModeStandalone,
		Standalone: StandaloneConfig{Executable: exe, WorkerCount: 1},
	}))
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	closed := false

	t.Cleanup(func() {
		if !closed {
			_ = c.Close()
		}
	})

	windowsConvert(t, c, filepath.Join("testdata", "sample.docx"), filepath.Join(t.TempDir(), "out.pdf"), nil)

	if dirs := stagedDirs(t, tmpRoot); len(dirs) == 0 {
		t.Fatalf("no SDK-owned staging directory under %s while the converter is alive", tmpRoot)
	}

	if err := c.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	closed = true

	if dirs := stagedDirs(t, tmpRoot); len(dirs) != 0 {
		t.Errorf("SDK-owned staging directory survived Close: %v", dirs)
	}
}

// requireWindowsSmoke enforces the smoke gate and returns the LibreOffice
// executable. A missing executable is a failure, never a silent skip: the CI
// job must not report green without converting anything.
func requireWindowsSmoke(t *testing.T) string {
	t.Helper()

	if os.Getenv(windowsSmokeEnv) == "" {
		t.Skipf("%s not set; Windows smoke needs a real LibreOffice installation", windowsSmokeEnv)
	}

	exe := os.Getenv(windowsSofficeEnv)
	if exe == "" {
		t.Fatalf("%s must name the LibreOffice executable to launch", windowsSofficeEnv)
	}

	//nolint:gosec // exe is the CI-provided LO_TEST_SOFFICE path, not caller input.
	if _, err := os.Stat(exe); err != nil {
		t.Fatalf("%s=%q unavailable: %v", windowsSofficeEnv, exe, err)
	}

	return exe
}

// windowsConvert converts src to dst and asserts a valid, non-empty PDF.
func windowsConvert(t *testing.T, c *Converter, src, dst string, overwrite *bool) {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	res, err := c.Convert(ctx, &Request{
		InputPath:    src,
		OutputPath:   dst,
		OutputFormat: "pdf",
		Overwrite:    overwrite,
	})
	if err != nil {
		t.Fatalf("convert %s -> %s: %v", src, dst, err)
	}

	if res.Status != TaskSucceeded {
		t.Fatalf("convert %s status = %s, want succeeded", src, res.Status)
	}

	if !res.OutputValidated {
		t.Errorf("convert %s: OutputValidated = false, want true", src)
	}

	info, err := os.Stat(dst)
	if err != nil {
		t.Fatalf("stat %s: %v", dst, err)
	}

	if info.Size() == 0 {
		t.Fatalf("output %s is empty", dst)
	}

	head := make([]byte, len("%PDF-"))

	f, err := os.Open(dst) //nolint:gosec // path is a t.TempDir output of this test.
	if err != nil {
		t.Fatalf("open %s: %v", dst, err)
	}
	defer func() { _ = f.Close() }()

	if _, err := f.Read(head); err != nil {
		t.Fatalf("read %s: %v", dst, err)
	}

	if string(head) != "%PDF-" {
		t.Fatalf("output %s does not start with the PDF signature (got %q)", dst, head)
	}
}

// assertNoExportTemp proves the destination directory holds no export temp
// file (base.tmp-*) after Close.
func assertNoExportTemp(t *testing.T, dir string) {
	t.Helper()

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read %s: %v", dir, err)
	}

	for _, e := range entries {
		if strings.Contains(e.Name(), ".tmp-") {
			t.Errorf("export temp file %s survived Close", filepath.Join(dir, e.Name()))
		}
	}
}

// assertDirEmpty proves a directory carries no residue.
func assertDirEmpty(t *testing.T, dir, what string) {
	t.Helper()

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read %s: %v", dir, err)
	}

	if len(entries) != 0 {
		names := make([]string, 0, len(entries))
		for _, e := range entries {
			names = append(names, e.Name())
		}

		t.Errorf("%s %s is not empty after Close: %v", what, dir, names)
	}
}

// stagedDirs lists the SDK-owned staging directories under root.
func stagedDirs(t *testing.T, root string) []string {
	t.Helper()

	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatalf("read %s: %v", root, err)
	}

	var dirs []string

	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "lo-convert-") {
			dirs = append(dirs, e.Name())
		}
	}

	return dirs
}

// windowsImagePIDs lists the PIDs currently running under an image name.
func windowsImagePIDs(t *testing.T, image string) map[string]struct{} {
	t.Helper()

	out, err := exec.Command("tasklist", "/FI", "IMAGENAME eq "+image, "/FO", "CSV", "/NH").Output() //nolint:gosec // image comes from the test-controlled LO_TEST_SOFFICE.
	if err != nil {
		t.Fatalf("tasklist %s: %v", image, err)
	}

	pids := make(map[string]struct{})

	for line := range strings.SplitSeq(string(out), "\n") {
		fields := strings.Split(strings.TrimSpace(line), ",")
		if len(fields) < 2 {
			continue
		}

		name := strings.Trim(fields[0], `"`)
		if !strings.EqualFold(name, image) {
			continue
		}

		pids[strings.Trim(fields[1], `"`)] = struct{}{}
	}

	return pids
}

// assertDirectChildExited waits for new processes of the selected image to
// exit. Callers check both the launcher and the LibreOffice worker image.
func assertDirectChildExited(t *testing.T, exe string, before map[string]struct{}) {
	t.Helper()

	image := filepath.Base(exe)
	deadline := time.Now().Add(30 * time.Second)

	for {
		var leaked []string

		for pid := range windowsImagePIDs(t, image) {
			if _, ok := before[pid]; !ok {
				leaked = append(leaked, pid)
			}
		}

		if len(leaked) == 0 {
			break
		}

		if time.Now().After(deadline) {
			t.Fatalf("direct child %s still running after Close: pids %v", image, leaked)
		}

		time.Sleep(500 * time.Millisecond)
	}

	if leftovers := windowsImagePIDs(t, "soffice.bin"); len(leftovers) > 0 {
		t.Logf("known limitation: %d soffice.bin process(es) still running; Windows has no Job Objects, "+
			"so the process tree is not reaped", len(leftovers))
	}
}
