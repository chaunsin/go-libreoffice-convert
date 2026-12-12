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
		return io.ReadAll(io.LimitReader(input, limit+1))
	}, nil, c.reportIOLeak)
	if err != nil {
		return nil, err
	}

	if int64(len(data)) > limit {
		return nil, fmt.Errorf("%w: direct input exceeds %d bytes", ErrInvalidRequest, limit)
	}
	return data, nil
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
		// Wrapping the Reader hides WriterTo so the copy honors the configured
		// chunk size and checks cancellation for each output write.
		src := struct{ io.Reader }{bytes.NewReader(data)}
		return io.CopyBuffer(ctxWriter{ctx: ctx, w: dst}, src, make([]byte, c.streamBufferSize()))
	}, nil, c.reportIOLeak)
	return err
}
