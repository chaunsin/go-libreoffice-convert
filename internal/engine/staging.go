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
	return &tempSpace{dir: dir, quota: quota}
}

// reserve waits for one complete allocation, without holding partial chunks.
func (t *tempSpace) reserve(ctx context.Context, n int64) error {
	return t.reserveWithHeadroom(ctx, n, 0)
}

// reserveWithHeadroom leaves space for one staged document to export. All
// readers share that headroom, including readers waiting for a worker.
func (t *tempSpace) reserveWithHeadroom(ctx context.Context, n, headroom int64) error {
	if n > t.quota-headroom {
		return fmt.Errorf("converter: staging needs %d bytes, quota is %d", n, t.quota)
	}

	for {
		if err := ctx.Err(); err != nil {
			return err
		}

		t.mu.Lock()

		if n <= t.quota-t.used-headroom {
			t.used += n
			t.mu.Unlock()
			return nil
		}

		if t.freed == nil {
			t.freed = make(chan struct{})
		}

		ch := t.freed
		t.mu.Unlock()

		waitStart := time.Now()

		select {
		case <-ctx.Done():
			t.waitNs.Add(int64(time.Since(waitStart)))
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

	if n > t.quota-t.used {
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
	if t.freed != nil {
		close(t.freed)
		t.freed = nil
	}
	t.mu.Unlock()
}

// register and deregister count files for observability; the quota charges
// staging bytes only.
func (t *tempSpace) register()   { t.mu.Lock(); t.files++; t.mu.Unlock() }
func (t *tempSpace) deregister() { t.mu.Lock(); t.files--; t.mu.Unlock() }

// stagedFile holds the input staging file and its quota. The caller takes
// ownership of outputReserved when it starts managing the export.
type stagedFile struct {
	path           string
	held           int64
	outputReserved int64
	files          *tempSpace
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

	s.files.release(s.held + s.outputReserved)
	s.files.deregister()
	return nil
}

// runIO runs fn in a goroutine and returns its result, or ctx.Err() as soon as
// ctx is done. A hung reader/writer therefore cannot hold the task (and its
// worker slot) past the deadline. The caller owns the files and quota. The
// single buffered result lets a late callback finish after the caller exits.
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

// streamBufferSize resolves the staging/copy chunk size. Hand-built Converters
// that omit the option get the documented default instead of a zero-length
// slice that stalls Read or panics io.CopyBuffer.
func (c *Converter) streamBufferSize() int {
	if c.opts.StreamBufferSize > 0 {
		return c.opts.StreamBufferSize
	}
	return DefaultStreamBufferSize
}

// outputLimit is the maximum space one export can consume on its own.
func (c *Converter) outputLimit() int64 {
	if limit := c.opts.Limits.MaxOutputSize; limit > 0 {
		return min(limit, c.temp.quota)
	}
	return c.temp.quota
}

// stage reserves the input up front, leaving room for at least one export.
// If one input and one output can fill the quota, admit the whole task alone:
// it can use all space left after reading, even with no output cap (AC-029).
func (c *Converter) stage(ctx context.Context, r io.Reader, needsExport bool) (*stagedFile, error) {
	reservation := min(c.opts.MaxTempFileSize, c.temp.quota)
	if limit := c.opts.Limits.MaxInputSize; limit > 0 {
		reservation = min(reservation, limit)
	}

	headroom := c.outputLimit()
	if reservation >= c.temp.quota-headroom {
		headroom = 0

		if needsExport {
			reservation = c.temp.quota
		}
	}

	if err := c.temp.reserveWithHeadroom(ctx, reservation, headroom); err != nil {
		return nil, err
	}

	f, err := os.CreateTemp(c.temp.dir, "stage-*")
	if err != nil {
		c.temp.release(reservation)
		return nil, fmt.Errorf("converter: create staging file: %w", err)
	}

	c.temp.register()
	sf := &stagedFile{path: f.Name(), held: reservation, files: c.temp}

	total, err := runIO(ctx, func() (int64, error) {
		return c.stageCopy(ctx, r, f)
	}, c.reportIOLeak)
	// The task owns the file and can close it and release its reservation even
	// when the caller's Reader is still blocked. stageCopy checks ctx before
	// writing a late read. os.File coordinates Close with any in-flight Write.
	if closeErr := f.Close(); closeErr != nil {
		err = errors.Join(err, fmt.Errorf("converter: close staging file: %w", closeErr))
	}

	if err != nil {
		return nil, errors.Join(err, sf.cleanup())
	}

	sf.held = total
	if needsExport && headroom == 0 {
		sf.outputReserved = min(c.outputLimit(), c.temp.quota-total)
	}

	c.temp.release(reservation - total - sf.outputReserved)
	c.m.staged(total, c.opts.SpillThreshold)
	return sf, nil
}

// reserveExport runs after load and filter resolution. The caller owns the
// returned bytes until the output file is removed or published. A path input
// has no staged file and its output is charged incrementally by the watchdog.
func (c *Converter) reserveExport(ctx context.Context, staged *stagedFile) (int64, error) {
	if staged == nil {
		return 0, nil
	}

	if staged.held == c.temp.quota {
		return 0, fmt.Errorf("%w: staged input leaves no space for an export", ErrIO)
	}

	if staged.outputReserved > 0 {
		reserved := staged.outputReserved
		staged.outputReserved = 0
		return reserved, nil
	}

	limit := c.outputLimit()
	if err := c.temp.reserve(ctx, limit); err != nil {
		return 0, err
	}
	return limit, nil
}

func (c *Converter) stageCopy(ctx context.Context, r io.Reader, f *os.File) (int64, error) {
	var (
		buf   = make([]byte, c.streamBufferSize())
		src   = ctxReader{ctx: ctx, r: r}
		total int64
	)

	for {
		n, readErr := src.Read(buf)
		if n > 0 {
			size := int64(n)
			if size > c.opts.MaxTempFileSize-total {
				return 0, fmt.Errorf("%w: staged input exceeds %d bytes", ErrIO, c.opts.MaxTempFileSize)
			}

			if limit := c.opts.Limits.MaxInputSize; limit > 0 && size > limit-total {
				return 0, fmt.Errorf("%w: input exceeds %d bytes", ErrInvalidRequest, limit)
			}

			if size > c.temp.quota-total {
				return 0, fmt.Errorf("%w: staged input exceeds %d-byte quota", ErrIO, c.temp.quota)
			}

			if _, err := f.Write(buf[:n]); err != nil {
				return 0, fmt.Errorf("converter: write staging file: %w", err)
			}

			total += size
		}

		if readErr == io.EOF { //nolint:errorlint // io.Reader signals a clean end with io.EOF itself, as checked by io.Copy.
			return total, ctx.Err()
		}

		if readErr != nil {
			return 0, chainedError{sentinel: ErrIO, cause: fmt.Errorf("converter: read input stream: %w", readErr)}
		}
	}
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
		_ = os.Remove(f.Name())
		return "", fmt.Errorf("converter: export temp file: %w", err)
	}
	return f.Name(), nil
}
