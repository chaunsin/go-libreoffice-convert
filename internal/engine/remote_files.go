// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/chaunsin/go-libreoffice-convert/internal/uno"
)

// SharedPath ties a client mount to its absolute path on the LibreOffice host.
type SharedPath struct {
	LocalRoot  string
	RemoteRoot string
}

func resolveSharedPaths(mappings []SharedPath) ([]SharedPath, error) {
	out := make([]SharedPath, 0, len(mappings))
	for _, mapping := range mappings {
		if !filepath.IsAbs(mapping.LocalRoot) {
			return nil, fmt.Errorf("converter: shared local root %q must be absolute", mapping.LocalRoot)
		}

		local, err := filepath.EvalSymlinks(mapping.LocalRoot)
		if err != nil {
			return nil, fmt.Errorf("converter: resolve shared local root %q: %w", mapping.LocalRoot, err)
		}

		info, err := os.Stat(local)
		if err != nil {
			return nil, fmt.Errorf("converter: stat shared local root %q: %w", local, err)
		}

		if !info.IsDir() {
			return nil, fmt.Errorf("converter: shared local root %q is not a directory", local)
		}

		if _, err := uno.AbsoluteFileURL(mapping.RemoteRoot); err != nil {
			return nil, fmt.Errorf("converter: invalid shared remote root: %w", err)
		}

		out = append(out, SharedPath{LocalRoot: local, RemoteRoot: mapping.RemoteRoot})
	}
	return out, nil
}

func (c *Converter) fileURL(local string) (string, error) {
	if len(c.opts.SharedPaths) == 0 {
		return uno.FileURL(local)
	}

	var (
		remote string
		best   int
	)

	for _, mapping := range c.opts.SharedPaths {
		relative, err := filepath.Rel(mapping.LocalRoot, local)
		if err != nil || !filepath.IsLocal(relative) || len(mapping.LocalRoot) <= best {
			continue
		}

		remote = strings.TrimRight(mapping.RemoteRoot, "/") + "/" + filepath.ToSlash(relative)
		best = len(mapping.LocalRoot)
	}

	if best == 0 {
		return "", fmt.Errorf("%w: path %q is outside the configured shared mounts", ErrInvalidRequest, local)
	}
	return uno.AbsoluteFileURL(remote)
}

func (c *Converter) readTransferInput(ctx context.Context, reader io.Reader, source *sourceRef) ([]byte, error) {
	if reader != nil {
		return c.readDirectInput(ctx, reader)
	}

	if err := c.verifySource(source); err != nil {
		return nil, err
	}

	f, err := os.Open(source.path)
	if err != nil {
		return nil, fmt.Errorf("open transfer source: %w", err)
	}

	defer func() { _ = f.Close() }()

	info, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("stat transfer source: %w", err)
	}

	if !os.SameFile(info, source.info) || info.Size() != source.info.Size() {
		return nil, fmt.Errorf("%w: transfer source changed before reading", ErrInvalidRequest)
	}
	return c.readDirectInput(ctx, f)
}

func (c *Converter) publishTransferOutput(ctx context.Context, req Request, source *sourceRef, data []byte) error {
	if req.DestinationWriter != nil {
		return c.publishDirectOutput(ctx, req.DestinationWriter, data)
	}

	// The transfer is complete, so reserve exactly the bytes that will be
	// staged beside the destination until the file is published or removed.
	size := int64(len(data))
	if err := c.temp.reserve(ctx, size); err != nil {
		return err
	}
	defer c.temp.release(size)

	tmp, err := c.exportTemp(req)
	if err != nil {
		return err
	}
	defer cleanupTemp([]string{tmp}, c.log)

	if err := ctx.Err(); err != nil {
		return err
	}

	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return fmt.Errorf("write transfer output: %w", err)
	}
	return c.finalizeOutput(ctx, tmp, req.Destination, nil, req.Overwrite, source)
}
