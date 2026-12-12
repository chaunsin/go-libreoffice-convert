// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package loconvert

import (
	"context"
	"errors"
	"maps"

	"github.com/chaunsin/go-libreoffice-convert/internal/engine"
)

// TextSection is one Writer body, Calc sheet or Impress slide.
type TextSection = engine.TextSection

// Preview exports the first page as PDF using the request's input, destination
// and load options. Other PDF filter properties are kept where applicable.
func (c *Converter) Preview(ctx context.Context, req *Request) (*Result, error) {
	if req == nil {
		return nil, newError(ErrInvalidConfig, "preview", "", errors.New("request is required"))
	}

	preview := *req
	preview.OutputFormat = "pdf"
	preview.FilterName = ""
	preview.FilterData = make(map[string]any, len(req.FilterData)+1)
	maps.Copy(preview.FilterData, req.FilterData)
	preview.FilterData["PageRange"] = "1"
	return c.Convert(ctx, &preview)
}

// ExtractText loads a Writer, Calc, or Impress document and returns ordered
// sections. It uses the request's source, load, password and deadline options.
// The document is loaded read-only and no output destination is opened.
func (c *Converter) ExtractText(ctx context.Context, req *Request) ([]TextSection, error) {
	if req == nil {
		return nil, newError(ErrInvalidConfig, "extract", "", errors.New("request is required"))
	}

	if c.closed.Load() {
		return nil, newError(ErrClosed, "extract", "", engine.ErrClosed)
	}

	input := Request{
		InputPath: req.InputPath, SourceReader: req.SourceReader, LoadOptions: req.LoadOptions,
		Password: req.Password, Timeout: req.Timeout, InteractionHandler: req.InteractionHandler,
	}

	task, err := input.toEngineRequest(true)
	if err != nil {
		return nil, err
	}

	result, err := c.engine.Convert(ctx, task)
	if err != nil {
		return nil, mapConverterError(err, "extract", result.Worker)
	}
	return result.Text, nil
}
