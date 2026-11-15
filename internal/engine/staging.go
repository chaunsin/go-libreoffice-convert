// Copyright (c) 2024-2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/chaunsin/go-libreoffice-convert/internal/uno"
)

// tempSpace tracks the private staging directory: the live file count and the
// total staged bytes held across tasks. FR-20: over-quota tasks wait
// (backpressure, ctx-cancelable) instead of growing unbounded.
type tempSpace struct {
	dir   string
	quota int64

	mu     sync.Mutex
	used   int64
	files  int
	freed  chan struct{}
	waitNs atomic.Int64
}

func newTempSpace(dir string, quota int64) *tempSpace {
	return &tempSpace{dir: dir, quota: quota, freed: make(chan struct{})}
}

// reserve waits until n more bytes fit under the quota, then adds them. It is
// called repeatedly during staging with the running file size, which slows
// the staging loop down instead of letting temp usage grow past the cap. A
// single file larger than the quota fails fast.
func (t *tempSpace) reserve(ctx context.Context, n int64) error {
	if n > t.quota {
		return fmt.Errorf("converter: staging needs %d bytes, quota is %d", n, t.quota)
	}

	for {
		t.mu.Lock()

		if t.used+n <= t.quota {
			t.used += n
			t.mu.Unlock()
			return nil
		}

		ch := t.freed
		t.mu.Unlock()

		waitStart := time.Now()

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ch:
		}

		t.waitNs.Add(int64(time.Since(waitStart)))
	}
}

// waitTotal returns the cumulative backpressure wait in nanoseconds.
func (t *tempSpace) waitTotal() int64 { return t.waitNs.Load() }

// liveFiles returns the number of currently registered staging files.
func (t *tempSpace) liveFiles() int64 {
	t.mu.Lock()

	defer t.mu.Unlock()

	return int64(t.files)
}

// liveBytes returns the bytes currently held under the staging quota.
func (t *tempSpace) liveBytes() int64 {
	t.mu.Lock()

	defer t.mu.Unlock()

	return t.used
}

// release returns held bytes and wakes waiters.
func (t *tempSpace) release(n int64) {
	if n <= 0 {
		return
	}

	t.mu.Lock()
	t.used -= n
	close(t.freed)
	t.freed = make(chan struct{})
	t.mu.Unlock()
}

// register and deregister count files for observability; the quota charges
// staging bytes only.
func (t *tempSpace) register()   { t.mu.Lock(); t.files++; t.mu.Unlock() }
func (t *tempSpace) deregister() { t.mu.Lock(); t.files--; t.mu.Unlock() }

// stagedFile is an input byte stream staged into the private temp directory.
// LibreOffice only accepts file:// URLs (D3), so every byte-stream input must
// be fully staged before load; the L2/L3 distinction (FR-20) changes only the
// quota accounting timing, not the on-disk outcome (spec §7 honesty note).
type stagedFile struct {
	path  string
	held  int64
	files *tempSpace
}

// cleanup removes the staged file and releases the quota.
func (s *stagedFile) cleanup() error {
	if s == nil {
		return nil
	}

	err := os.Remove(s.path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("converter: remove staged file %s: %w", s.path, err)
	}

	s.files.release(s.held)
	s.files.deregister()
	return nil
}

// stage reads r into a fresh file under the private temp directory. Staging
// enforces MaxTempFileSize during the copy, MaxInputSize at completion, and
// the global quota chunk by chunk: an over-quota task waits between chunks
// (backpressure) and gives up on ctx cancellation.
func (c *Converter) stage(ctx context.Context, r io.Reader) (*stagedFile, error) {
	f, err := os.CreateTemp(c.temp.dir, "stage-*")
	if err != nil {
		return nil, fmt.Errorf("converter: create staging file: %w", err)
	}

	registered := false
	path := f.Name()

	var reserved int64

	fail := func(err error) (*stagedFile, error) {
		_ = f.Close()

		if registered {
			c.temp.deregister()
		}
		// Bytes already reserved by earlier chunks must return to the quota,
		// otherwise a mid-stream failure leaks staging space permanently (M2).
		c.temp.release(reserved)

		_ = os.Remove(path)
		return nil, err
	}

	c.temp.register()

	registered = true

	buf := make([]byte, c.opts.StreamBufferSize)

	var total int64

	for {
		n, readErr := r.Read(buf)
		if n > 0 {
			if total+int64(n) > c.opts.MaxTempFileSize {
				return fail(fmt.Errorf("%w: staged input exceeds %d bytes", ErrIO, c.opts.MaxTempFileSize))
			}

			if err := c.temp.reserve(ctx, int64(n)); err != nil {
				return fail(err)
			}

			reserved += int64(n)
			total += int64(n)

			if _, err := f.Write(buf[:n]); err != nil {
				return fail(fmt.Errorf("converter: write staging file: %w", err))
			}
		}

		if readErr == io.EOF {
			break
		}

		if readErr != nil {
			return fail(fmt.Errorf("converter: read input stream: %w", readErr))
		}
	}

	if err := f.Close(); err != nil {
		return fail(fmt.Errorf("converter: close staging file: %w", err))
	}

	if c.opts.Limits.MaxInputSize > 0 && total > c.opts.Limits.MaxInputSize {
		return fail(fmt.Errorf("%w: input exceeds %d bytes", ErrInvalidRequest, c.opts.Limits.MaxInputSize))
	}

	c.m.staged(total, c.opts.SpillThreshold)

	return &stagedFile{path: path, held: total, files: c.temp}, nil
}

// sourcePath resolves where LibreOffice will read the document from: the
// request path, or the staged copy of a byte-stream input.
func (c *Converter) sourcePath(req Request, staged *stagedFile) (string, error) {
	if staged != nil {
		return staged.path, nil
	}

	if req.Source != "" {
		return req.Source, nil
	}
	return "", fmt.Errorf("%w: no source path or reader", ErrInvalidRequest)
}

// exportTemp creates the temporary output next to the destination (same
// directory, same filesystem — FR-06) or, for DestinationWriter tasks that
// have no destination path, under the private staging directory. The file is
// created 0600 and pre-named with a random suffix.
func (c *Converter) exportTemp(req Request) (string, error) {
	dir := c.temp.dir
	pattern := "export-*"

	if req.Destination != "" {
		base := baseName(req.Destination)
		dir = dirName(req.Destination)
		pattern = base + ".tmp-*"
	}

	//nolint:gosec // dir comes from the validated request destination or the
	// converter-owned temp directory; the random suffix is generated by
	// os.CreateTemp.
	f, err := os.CreateTemp(dir, pattern)
	if err != nil {
		return "", fmt.Errorf("converter: create export temp file: %w", err)
	}

	if err := f.Close(); err != nil {
		return "", fmt.Errorf("converter: export temp file: %w", err)
	}
	return f.Name(), nil
}

// loadProps builds the mandatory load properties (FR-05): hidden, the
// requested ReadOnly mode, macros never executed (MacroExecMode.NEVER_EXECUTE
// = 0) and no external updates (UpdateDocMode.NO_UPDATE = 0). Password is
// optional and per-request: MediaDescriptor.idl:317-328 defines it for both
// loading and storing encrypted documents, so the SDK never decrypts content
// itself.
func loadProps(req Request) ([]any, error) {
	props := []any{
		uno.PropertyValueOf("Hidden", urpBool(true)),
		uno.PropertyValueOf("ReadOnly", urpBool(req.ReadOnly)),
		uno.PropertyValueOf("MacroExecutionMode", urpShort(0)),
		uno.PropertyValueOf("UpdateDocMode", urpShort(0)),
	}

	if req.Password != "" {
		props = append(props, uno.PropertyValueOf("Password", urpString(req.Password)))
	}

	extra, err := propertyValues(req.LoadOptions)
	if err != nil {
		return nil, err
	}

	return append(props, extra...), nil
}

// storeProps builds the export properties for the converter-owned temporary
// output: the resolved internal Filter name, Overwrite=true and, when present,
// the per-filter FilterData options. The temp file always pre-exists
// (os.CreateTemp), so the export must be allowed to replace it (spec §2 step 8);
// the final destination is replaced atomically afterwards.
func storeProps(filterName string, filterData map[string]any) ([]any, error) {
	props := []any{
		uno.PropertyValueOf("FilterName", urpString(filterName)),
		uno.PropertyValueOf("Overwrite", urpBool(true)),
	}

	if len(filterData) > 0 {
		v, err := filterDataValue(filterData)
		if err != nil {
			return nil, err
		}

		props = append(props, uno.PropertyValueOf("FilterData", v))
	}

	return props, nil
}
