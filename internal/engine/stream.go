// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"math"

	"github.com/chaunsin/go-libreoffice-convert/internal/uno"
	"github.com/chaunsin/go-libreoffice-convert/internal/unotype"
)

// directStreamURL lets LibreOffice use streams from the MediaDescriptor.
// See document/MediaDescriptor.idl and sfx2/source/view/frmload.cxx
// in official core 34554daa.
const directStreamURL = "private:stream"

func streamProperty(name, oid string, kind *unotype.Type) *unotype.Struct {
	return uno.PropertyValueOf(name, unotype.Any{Type: kind, Value: unotype.Interface{Type: kind, OID: oid}})
}

func (c *Converter) readDirectInput(ctx context.Context, input io.Reader) ([]byte, error) {
	limit := min(c.opts.MaxTempFileSize, c.temp.quota, math.MaxInt64-1)
	if inputCap := c.opts.Limits.MaxInputSize; inputCap > 0 {
		limit = min(limit, inputCap)
	}

	data, err := runIO(ctx, func() ([]byte, error) {
		return io.ReadAll(io.LimitReader(ctxReader{ctx: ctx, r: input}, limit+1))
	}, c.reportIOLeak)
	if err != nil {
		return nil, chainedError{sentinel: ErrIO, cause: fmt.Errorf("converter: read direct input: %w", err)}
	}

	if int64(len(data)) > limit {
		return nil, fmt.Errorf("%w: direct input exceeds %d bytes", ErrInvalidRequest, limit)
	}
	return data, nil
}

// ctxReader stops a copy between reads and discards a read that returns after
// cancellation. runIO handles returning promptly from a blocked Read.
type ctxReader struct {
	ctx context.Context //nolint:containedctx // short-lived copy adapter carrying the operation's deadline.
	r   io.Reader
}

func (r ctxReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}

	n, err := r.r.Read(p)
	if canceled := r.ctx.Err(); canceled != nil {
		return 0, canceled
	}
	return n, err
}

func validateDirectOutput(data []byte, format string) (int64, bool, error) {
	if len(data) == 0 {
		return 0, false, fmt.Errorf("%w: export is empty", ErrOutputInvalid)
	}

	magic, ok := magicByFormat[format]
	if ok && !bytes.HasPrefix(data, magic) {
		return 0, false, fmt.Errorf("%w: output does not start with the %q signature", ErrOutputInvalid, format)
	}
	return int64(len(data)), ok, nil
}

func (c *Converter) publishDirectOutput(ctx context.Context, dst io.Writer, data []byte) error {
	_, err := runIO(ctx, func() (int64, error) {
		// The entire validated output is already in memory. Write bounded
		// slices directly, without allocating a second copy buffer.
		writer := ctxWriter{ctx: ctx, w: dst}

		chunk := c.streamBufferSize()
		for len(data) > 0 {
			part := data[:min(chunk, len(data))]

			n, writeErr := writer.Write(part)
			if writeErr != nil {
				return 0, writeErr
			}

			if n != len(part) {
				return 0, io.ErrShortWrite
			}

			data = data[n:]
		}
		return 0, nil
	}, c.reportIOLeak)
	if err != nil {
		return chainedError{sentinel: ErrIO, cause: fmt.Errorf("converter: write direct output: %w", err)}
	}
	return nil
}
