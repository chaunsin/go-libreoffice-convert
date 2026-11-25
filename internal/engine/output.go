// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"time"
)

// zipMagic is the leading signature of OOXML and ODF containers.
var zipMagic = []byte("PK\x03\x04")

// magicByFormat is the built-in static signature table (FR-06 / A10). The
// signature data deliberately does not come from the capability table, which
// carries no signature fields (H8). Formats not listed here degrade to
// "exists + non-empty" and are flagged in Result.OutputValidated.
var magicByFormat = map[string][]byte{
	"pdf":  []byte("%PDF-"),
	"docx": zipMagic,
	"xlsx": zipMagic,
	"pptx": zipMagic,
	"odt":  zipMagic,
	"ods":  zipMagic,
	"odp":  zipMagic,
	"odg":  zipMagic,
}

// validateOutput checks the exported temporary file: it exists, is non-empty,
// fits the optional output cap and starts with the expected signature. It
// reports whether a signature check actually ran (A10 degrade flag).
func (c *Converter) validateOutput(path, format string) (int64, bool, error) {
	info, err := os.Stat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return 0, false, fmt.Errorf("%w: export produced no file", ErrOutputInvalid)
		}
		return 0, false, fmt.Errorf("converter: stat export %q: %w", path, err)
	}

	if !info.Mode().IsRegular() {
		return 0, false, fmt.Errorf("%w: export %q is not a regular file", ErrOutputInvalid, path)
	}

	if info.Size() == 0 {
		return 0, false, fmt.Errorf("%w: export is empty", ErrOutputInvalid)
	}

	if c.opts.Limits.MaxOutputSize > 0 && info.Size() > c.opts.Limits.MaxOutputSize {
		return 0, false, fmt.Errorf("%w: output exceeds %d bytes", ErrOutputInvalid, c.opts.Limits.MaxOutputSize)
	}

	magic, ok := magicByFormat[format]
	if !ok {
		return info.Size(), false, nil
	}

	f, err := os.Open(path)
	if err != nil {
		return 0, false, fmt.Errorf("converter: open export %q: %w", path, err)
	}
	defer func() { _ = f.Close() }()

	head := make([]byte, len(magic))
	if _, err := io.ReadFull(f, head); err != nil {
		return 0, false, fmt.Errorf("%w: reading %d signature bytes: %v", ErrOutputInvalid, len(magic), err)
	}

	if !bytes.Equal(head, magic) {
		return 0, false, fmt.Errorf("%w: output does not start with the %q signature", ErrOutputInvalid, format)
	}
	return info.Size(), true, nil
}

// exportWatchMaxInterval is the floor of the backoff cap: an idle export is
// still checked at least once per second. Active growth keeps the configured
// short interval (tight MaxOutputSize detection); a stable file backs off to
// avoid hammering a slow remote filesystem once per task.
const exportWatchMaxInterval = time.Second

// exportWatchBase resolves the configured initial poll interval. Hand-built
// Converters that omit the option still get the documented default.
func (c *Converter) exportWatchBase() time.Duration {
	if c.opts.ExportWatchInterval > 0 {
		return c.opts.ExportWatchInterval
	}
	return DefaultExportWatchInterval
}

// nextExportWatchInterval doubles the poll interval up to the effective cap.
// Keeping it a pure helper makes the backoff schedule testable without
// wall-clock waits; a base above the floor becomes the cap so growth cannot
// invert the schedule.
func nextExportWatchInterval(current, base time.Duration) time.Duration {
	limit := max(exportWatchMaxInterval, base)
	// Doubling a very large configured base would overflow into a negative
	// duration and turn the watchdog into a busy loop (5.1). Saturate instead.
	if current > math.MaxInt64/2 {
		return limit
	}
	return min(2*current, limit)
}

// exportWatchResult is the watchdog outcome. err is non-nil when the watchdog
// aborted the export; held is the byte count charged to the staging quota that
// the caller must release when the export temp file's lifecycle ends.
type exportWatchResult struct {
	err  error
	held int64
}

// watchExport polls the export temp file while LibreOffice writes it remotely.
// storeToURL writes through LibreOffice, so the SDK cannot intercept the byte
// stream and must poll the file and cancel instead. It enforces MaxOutputSize
// and charges observed growth against the staging quota; either violation
// cancels the export context so storeToURL aborts early instead of filling the
// disk. Polls start at the configured base
// interval and back off exponentially while the file is stable, so a batch of
// long exports does not hammer a remote filesystem at the short interval.
// The returned channel receives exactly one result once ctx is done or a
// violation fired.
func (c *Converter) watchExport(ctx context.Context, cancel context.CancelFunc, path string) <-chan exportWatchResult {
	done := make(chan exportWatchResult, 1)

	go func() {
		var held int64

		limit := c.opts.Limits.MaxOutputSize
		base := c.exportWatchBase()
		interval := base
		timer := time.NewTimer(interval)

		defer timer.Stop()

		for {
			select {
			case <-ctx.Done():
				done <- exportWatchResult{held: held}
				return
			case <-timer.C:
			}

			info, err := os.Stat(path)
			if err != nil {
				// File not created yet: keep the short interval until it exists.
				timer.Reset(interval)
				continue
			}

			size := info.Size()
			if limit > 0 && size > limit {
				cancel()

				done <- exportWatchResult{
					err:  fmt.Errorf("%w: output exceeds %d bytes", ErrOutputInvalid, limit),
					held: held,
				}

				return
			}

			// Overwrite=true lets LibreOffice truncate and rewrite the file;
			// held only grows so a shrink never undercharges the quota.
			if size > held {
				if !c.temp.reserveNow(size - held) {
					cancel()

					done <- exportWatchResult{
						err:  fmt.Errorf("%w: export temp needs %d bytes, staging quota is %d", ErrIO, size, c.temp.quota),
						held: held,
					}

					return
				}

				held = size
				// Active growth: return to the short interval so a breach is
				// caught before the export grows far past the cap. A file that
				// later goes stable backs off again.
				interval = base
				timer.Reset(interval)
				continue
			}

			// Stable (or shrinking) file: back off to reduce Stat load.
			interval = nextExportWatchInterval(interval, base)
			timer.Reset(interval)
		}
	}()

	return done
}

// refuseExistingDest rejects a path-mode destination that already exists when
// overwrite is disabled. It is checked at validation (fail fast) and again at
// the atomic replace point, so a destination created after validation cannot be
// silently overwritten (TOCTOU). Stream destinations (dest == "") are exempt.
func refuseExistingDest(dest string, overwrite bool) error {
	if overwrite || dest == "" {
		return nil
	}

	_, err := os.Lstat(dest)
	if err == nil {
		return fmt.Errorf("%w: destination %q already exists and overwrite is disabled", ErrInvalidRequest, dest)
	}

	if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("converter: lstat destination %q: %w", dest, err)
	}

	return nil
}

// finalizeOutput moves the validated export to its final place: an atomic
// rename onto the destination path, or a streamed copy into
// DestinationWriter. The destination is re-resolved and re-checked here so a
// symlink swapped after validation cannot redirect the rename (C-L5). When
// srcRef is present (path-mode source) the source/destination identity check is
// repeated against the re-resolved destination, closing the final symlink-swap
// window that would otherwise let the rename overwrite the source (B1). When
// overwrite is false an existing destination is refused instead of replaced.
func (c *Converter) finalizeOutput(ctx context.Context, tmp, destination string, writer io.Writer, overwrite bool, srcRef *sourceRef) error {
	if writer != nil {
		_, err := copyFile(ctx, writer, tmp, c.streamBufferSize(), c.reportIOLeak)
		return err
	}

	dest, err := c.resolveWhitelisted(destination)
	if err != nil {
		return err
	}

	if srcRef != nil {
		// The source may have been cleaned up after LO loaded it. With no
		// source inode left there is nothing to overwrite, so skip the identity
		// check rather than failing an otherwise safe replace (5.3). Unexpected
		// stat errors still fail closed.
		if _, serr := os.Stat(srcRef.path); serr != nil {
			if !errors.Is(serr, os.ErrNotExist) {
				return fmt.Errorf("converter: stat source %q: %w", srcRef.path, serr)
			}
		} else {
			same, err := sameFileOrPath(srcRef.path, dest)
			if err != nil {
				return err
			}

			if same {
				return fmt.Errorf("%w: source and destination refer to the same file %q", ErrInvalidRequest, srcRef.path)
			}
		}
	}

	if err := refuseExistingDest(dest, overwrite); err != nil {
		return err
	}

	if err := replaceFile(tmp, dest); err != nil {
		return fmt.Errorf("converter: replace %q: %w", dest, err)
	}
	return nil
}

// replaceFile renames tmp onto destination. POSIX rename replaces the target
// atomically; Windows cannot overwrite an existing target with os.Rename, so
// it degrades to remove-then-rename (FR-06 / A4: compile-verified only). The
// payload is synced before the rename and the parent directory after it, so a
// crash cannot leave the destination pointing at unsynced data.
func replaceFile(tmp, dst string) error {
	if err := syncFile(tmp); err != nil {
		return fmt.Errorf("converter: sync export %q: %w", tmp, err)
	}

	err := os.Rename(tmp, dst)
	if err != nil && runtime.GOOS == "windows" && errors.Is(err, os.ErrExist) {
		if rmErr := os.Remove(dst); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
			return rmErr
		}

		err = os.Rename(tmp, dst)
	}

	if err != nil {
		return err
	}

	return syncDir(filepath.Dir(dst))
}

// syncFile flushes a file's data to stable storage before it is published.
func syncFile(path string) error {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()

	return f.Sync()
}

// syncDir flushes the directory entry created by rename. Windows cannot open
// a directory as a file, and several Unix filesystems reject directory fsync;
// both degrade to payload-only durability instead of failing a published
// conversion (FR-06 / A4: compile-verified only).
func syncDir(path string) error {
	if runtime.GOOS == "windows" {
		return nil
	}

	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()

	if err := f.Sync(); err != nil && !unsupportedSync(err) {
		return err
	}
	return nil
}

// unsupportedSync reports filesystems that reject fsync on a directory fd.
// The rename has already published the output there, so this is best-effort
// durability rather than a conversion failure (NFS/FUSE/overlay/tmpfs).
func unsupportedSync(err error) bool {
	return errors.Is(err, syscall.EINVAL) ||
		errors.Is(err, syscall.EOPNOTSUPP) ||
		errors.Is(err, syscall.ENOTSUP)
}

// copyFile streams a file into w in StreamBufferSize chunks. A hung writer
// cannot hold the task past its deadline (runIO); ctxWriter also stops the
// copy at the next chunk boundary once ctx is done.
func copyFile(ctx context.Context, w io.Writer, path string, bufSize int, onLeak ...func()) (int64, error) {
	if bufSize <= 0 {
		bufSize = DefaultStreamBufferSize
	}

	return runIO(ctx, func() (int64, error) {
		f, err := os.Open(path) //nolint:gosec // path is the converter-owned export temp file.
		if err != nil {
			return 0, fmt.Errorf("converter: open %q: %w", path, err)
		}
		defer func() { _ = f.Close() }()

		n, err := io.CopyBuffer(ctxWriter{ctx: ctx, w: w}, f, make([]byte, bufSize))
		if err != nil {
			return n, chainedError{sentinel: ErrIO, cause: fmt.Errorf("converter: copy export to writer: %w", err)}
		}
		return n, nil
	}, nil, onLeak...)
}

// ctxWriter rejects writes once ctx is done, so an abandoned copy stops at the
// next chunk instead of writing the whole export after the deadline.
type ctxWriter struct {
	ctx context.Context //nolint:containedctx // short-lived per-copy wrapper carrying the deadline, not a stored dependency.
	w   io.Writer
}

func (cw ctxWriter) Write(p []byte) (int, error) {
	if err := cw.ctx.Err(); err != nil {
		return 0, err
	}
	return cw.w.Write(p)
}
