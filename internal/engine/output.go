// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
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

	for i, b := range magic {
		if head[i] != b {
			return 0, false, fmt.Errorf("%w: output does not start with the %q signature", ErrOutputInvalid, format)
		}
	}
	return info.Size(), true, nil
}

// exportWatchInterval bounds how far a remote export may overshoot the cap
// between two Stat polls. storeToURL writes through LibreOffice, so the SDK
// cannot intercept the byte stream and must poll the file and cancel instead.
const exportWatchInterval = 100 * time.Millisecond

// exportWatchResult is the watchdog outcome. err is non-nil when the watchdog
// aborted the export; held is the byte count charged to the staging quota that
// the caller must release when the export temp file's lifecycle ends.
type exportWatchResult struct {
	err  error
	held int64
}

// watchExport polls the export temp file while LibreOffice writes it remotely.
// It enforces MaxOutputSize and charges observed growth against the staging
// quota; either violation cancels the export context so storeToURL aborts
// early instead of filling the disk. The returned channel receives exactly one
// result once ctx is done or a violation fired.
func (c *Converter) watchExport(ctx context.Context, cancel context.CancelFunc, path string) <-chan exportWatchResult {
	done := make(chan exportWatchResult, 1)

	go func() {
		var held int64

		limit := c.opts.Limits.MaxOutputSize
		ticker := time.NewTicker(exportWatchInterval)

		defer ticker.Stop()

		for {
			select {
			case <-ctx.Done():
				done <- exportWatchResult{held: held}
				return
			case <-ticker.C:
			}

			info, err := os.Stat(path)
			if err != nil {
				// LibreOffice may not have created the file yet.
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
			}
		}
	}()

	return done
}

// finalizeOutput moves the validated export to its final place: an atomic
// rename onto the destination path, or a streamed copy into
// DestinationWriter. The destination is re-resolved and re-checked here so a
// symlink swapped after validation cannot redirect the rename (C-L5).
func (c *Converter) finalizeOutput(ctx context.Context, tmp, destination string, writer io.Writer) error {
	if writer != nil {
		_, err := copyFile(ctx, writer, tmp, c.opts.StreamBufferSize)
		return err
	}

	dest, err := c.resolveWhitelisted(destination)
	if err != nil {
		return err
	}

	if err := replaceFile(tmp, dest); err != nil {
		return fmt.Errorf("converter: replace %q: %w", dest, err)
	}
	return nil
}

// replaceFile renames tmp onto destination. POSIX rename replaces the target
// atomically; Windows cannot overwrite an existing target with os.Rename, so
// it degrades to remove-then-rename (FR-06 / A4: compile-verified only).
func replaceFile(tmp, dst string) error {
	err := os.Rename(tmp, dst)
	if err != nil && runtime.GOOS == "windows" && errors.Is(err, os.ErrExist) {
		if rmErr := os.Remove(dst); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
			return rmErr
		}

		err = os.Rename(tmp, dst)
	}
	return err
}

// copyFile streams a file into w in StreamBufferSize chunks. A hung writer
// cannot hold the task past its deadline (runIO); ctxWriter also stops the
// copy at the next chunk boundary once ctx is done.
func copyFile(ctx context.Context, w io.Writer, path string, bufSize int) (int64, error) {
	return runIO(ctx, func() (int64, error) {
		f, err := os.Open(path) //nolint:gosec // path is the converter-owned export temp file.
		if err != nil {
			return 0, fmt.Errorf("converter: open %q: %w", path, err)
		}
		defer func() { _ = f.Close() }()

		n, err := io.CopyBuffer(ctxWriter{ctx: ctx, w: w}, f, make([]byte, bufSize))
		if err != nil {
			return n, fmt.Errorf("converter: copy export to writer: %w", err)
		}
		return n, nil
	})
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
