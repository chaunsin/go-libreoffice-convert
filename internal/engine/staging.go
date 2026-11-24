// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/chaunsin/go-libreoffice-convert/internal/uno"
	"github.com/chaunsin/go-libreoffice-convert/internal/unotype"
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

// reserveNow charges n bytes only when they fit immediately, reporting false
// otherwise. Unlike reserve it never waits: the export watchdog cannot apply
// backpressure because LibreOffice writes the export file remotely and keeps
// writing while a waiter blocks, so an over-quota export must abort instead.
func (t *tempSpace) reserveNow(n int64) bool {
	t.mu.Lock()
	defer t.mu.Unlock()

	if t.used+n > t.quota {
		return false
	}

	t.used += n
	return true
}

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

// runIO runs fn in a goroutine and returns its result, or ctx.Err() as soon as
// ctx is done. A hung reader/writer therefore cannot hold the task (and its
// worker slot) past the deadline. fn keeps running until its IO unblocks; it
// must check ctx and clean up its own resources so an abandoned copy still
// releases the staging file and quota once the IO returns.
func runIO[T any](ctx context.Context, fn func() (T, error), onLeak ...func()) (T, error) {
	type result struct {
		val T
		err error
	}

	ch := make(chan result, 1)

	go func() {
		val, err := fn()
		ch <- result{val: val, err: err}
	}()

	select {
	case <-ctx.Done():
		// fn may have finished at the same instant as the deadline. Prefer
		// its result when it is already available so a completed IO is never
		// reported as a leak.
		select {
		case r := <-ch:
			return r.val, r.err
		default:
		}

		// A non-cooperative fn can still block forever in Read/Write; Go
		// cannot kill that goroutine. Report the contract violation so the
		// caller can count and log it instead of leaking silently.
		for _, report := range onLeak {
			if report != nil {
				report()
			}
		}

		var zero T
		return zero, ctx.Err()
	case r := <-ch:
		return r.val, r.err
	}
}

// stage reads r into a fresh file under the private temp directory. Staging
// enforces MaxTempFileSize during the copy, MaxInputSize at completion, and
// the global quota chunk by chunk: an over-quota task waits between chunks
// (backpressure) and gives up on ctx cancellation. A hung reader cannot hold
// the task past its deadline (runIO).
func (c *Converter) stage(ctx context.Context, r io.Reader) (*stagedFile, error) {
	return runIO(ctx, func() (*stagedFile, error) { return c.stageCopy(ctx, r) }, c.reportIOLeak)
}

func (c *Converter) stageCopy(ctx context.Context, r io.Reader) (*stagedFile, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	f, err := os.CreateTemp(c.temp.dir, "stage-*")
	if err != nil {
		return nil, fmt.Errorf("converter: create staging file: %w", err)
	}

	var (
		registered = false
		path       = f.Name()
		reserved   int64
		fail       = func(err error) (*stagedFile, error) {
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
	)

	c.temp.register()

	registered = true

	var (
		buf   = make([]byte, c.opts.StreamBufferSize)
		total int64
	)

	for {
		if err := ctx.Err(); err != nil {
			return fail(err)
		}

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

	// An abandoned copy (runIO returned on ctx) must not succeed after the
	// deadline; fail so the file and quota are released.
	if err := ctx.Err(); err != nil {
		return fail(err)
	}

	c.m.staged(total, c.opts.SpillThreshold)

	return &stagedFile{path: path, held: total, files: c.temp}, nil
}

// sourceRef pins the identity of a path-mode source at validation time. path is
// already canonical (resolveWhitelisted/realPath resolved every existing
// symlink component); info is the os.Stat captured by checkSourcePath. The pin
// is threaded from validation to the load and re-verified immediately before
// LibreOffice opens the file, so a symlink or inode swap in between is rejected
// (architecture review B2, read-side TOCTOU).
type sourceRef struct {
	path string
	info os.FileInfo
}

// verifySource re-checks the pinned source just before the load: the path must
// still resolve to itself under the whitelist (a swapped ancestor or a
// final-component symlink changes the canonical path), must still be a regular
// file, and must still be the same inode and size captured at validation.
//
// This is a portable Lstat/Stat/SameFile check rather than O_NOFOLLOW: LO opens
// the file:// URL itself, so the SDK cannot make LO use O_NOFOLLOW. The check
// narrows the window to the final re-verify → LoadComponent hop but cannot
// close it entirely; an in-place edit of the same inode is also undetectable
// without reading the file. See docs/decisions-and-open-questions.md §6.19.
func (c *Converter) verifySource(ref *sourceRef) error {
	resolved, err := c.resolveWhitelisted(ref.path)
	if err != nil {
		return err
	}

	if resolved != ref.path {
		return fmt.Errorf("%w: source %q was redirected to %q since validation", ErrInvalidRequest, ref.path, resolved)
	}

	linfo, err := os.Lstat(ref.path)
	if err != nil {
		return fmt.Errorf("converter: lstat source %q: %w", ref.path, err)
	}

	if !linfo.Mode().IsRegular() {
		return fmt.Errorf("%w: source %q is no longer a regular file since validation", ErrInvalidRequest, ref.path)
	}

	info, err := os.Stat(ref.path)
	if err != nil {
		return fmt.Errorf("converter: stat source %q: %w", ref.path, err)
	}

	if !os.SameFile(ref.info, info) {
		return fmt.Errorf("%w: source %q was replaced since validation", ErrInvalidRequest, ref.path)
	}

	if info.Size() != ref.info.Size() {
		return fmt.Errorf("%w: source %q changed size since validation", ErrInvalidRequest, ref.path)
	}
	return nil
}

// sourcePath returns the path LibreOffice will read: the staged copy for a
// byte-stream input, or the validation-pinned canonical path for a path-mode
// source. For path-mode sources it re-verifies the pin (whitelist, symlink,
// inode, size) immediately before returning, so the value handed to
// LoadComponent is the one that passed validation (C-L5 read side, B2).
func (c *Converter) sourcePath(staged *stagedFile, ref *sourceRef) (string, error) {
	if staged != nil {
		return staged.path, nil
	}

	if ref == nil {
		return "", fmt.Errorf("%w: no source path or reader", ErrInvalidRequest)
	}

	if err := c.verifySource(ref); err != nil {
		return "", err
	}
	return ref.path, nil
}

// exportTemp creates the temporary output next to the destination (same
// directory, same filesystem — FR-06) or, for DestinationWriter tasks that
// have no destination path, under the private staging directory. The file is
// created 0600 and pre-named with a random suffix.
func (c *Converter) exportTemp(req Request) (string, error) {
	dir := c.temp.dir
	pattern := "export-*"

	if req.Destination != "" {
		// Resolve and re-check immediately before creating the file, and create
		// it in the resolved directory, so a symlink swapped after validation
		// cannot redirect the export outside the whitelist (C-L5).
		dest, err := c.resolveWhitelisted(req.Destination)
		if err != nil {
			return "", err
		}

		base := filepath.Base(dest)
		dir = filepath.Dir(dest)
		pattern = base + ".tmp-*"
	}

	//nolint:gosec // dir comes from the resolved request destination or the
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
		uno.PropertyValueOf("Hidden", unoBool(true)),
		uno.PropertyValueOf("ReadOnly", unoBool(req.ReadOnly)),
		uno.PropertyValueOf("MacroExecutionMode", unoShort(0)),
		uno.PropertyValueOf("UpdateDocMode", unoShort(0)),
	}

	if req.Password != "" {
		props = append(props, uno.PropertyValueOf("Password", unoString(req.Password)))
	}

	extra, err := propertyValues(req.LoadOptions)
	if err != nil {
		return nil, err
	}

	return append(props, extra...), nil
}

// withInteractionHandler appends the InteractionHandler MediaDescriptor
// property pointing at a client-exported XInteractionHandler (M6a/M6b). The
// value is a UNO interface any; LO calls back on oid during the load. When oid
// is empty it returns props unchanged (v1.0 path, AC-036).
func withInteractionHandler(props []any, oid string) []any {
	if oid == "" {
		return props
	}

	ref := unotype.Interface{OID: oid, Type: uno.XInteractionHandler}
	return append(props, uno.PropertyValueOf("InteractionHandler",
		unotype.Any{Type: uno.XInteractionHandler, Value: ref}))
}

// storeProps builds the export properties for the converter-owned temporary
// output: the resolved internal Filter name, Overwrite=true and, when present,
// the per-filter FilterData options. The temp file always pre-exists
// (os.CreateTemp), so the export must be allowed to replace it (spec §2 step 8);
// the final destination is replaced atomically afterwards.
func storeProps(filterName string, filterData map[string]any) ([]any, error) {
	props := []any{
		uno.PropertyValueOf("FilterName", unoString(filterName)),
		uno.PropertyValueOf("Overwrite", unoBool(true)),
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
