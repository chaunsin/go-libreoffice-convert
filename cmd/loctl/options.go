// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// parseOptionMap decodes a CLI JSON object (e.g. '{"Quality":90,"PageRange":"1-3"}')
// into the flat name→value map the engine expects for FilterData, LoadOptions
// and StoreOptions.
// An empty spec yields an empty map (no options). Values are mapped to
// UNO-friendly Go types: JSON integers become int32 (UNO long, the common
// filter-property type) or int64 (hyper) when out of int32 range, fractional
// numbers become float64 (double), and bool/string pass through. Nested objects,
// arrays and null are rejected because filter, load and store properties are
// flat scalars. For exact UNO types use the SDK (loconvert.PDFExportOptions or
// typed FilterData/LoadOptions/StoreOptions values).
func parseOptionMap(spec string) (map[string]any, error) {
	if strings.TrimSpace(spec) == "" {
		return map[string]any{}, nil
	}

	var raw map[string]any

	dec := json.NewDecoder(strings.NewReader(spec))
	dec.UseNumber()

	if err := dec.Decode(&raw); err != nil {
		return nil, fmt.Errorf("option map must be a JSON object: %w", err)
	}

	if raw == nil {
		return nil, errors.New("option map must be a JSON object, got null")
	}

	if err := dec.Decode(new(any)); !errors.Is(err, io.EOF) {
		return nil, errors.New("option map must contain a single JSON object")
	}

	out := make(map[string]any, len(raw))
	for key, value := range raw {
		converted, err := optionValue(key, value)
		if err != nil {
			return nil, err
		}

		out[key] = converted
	}
	return out, nil
}

// optionValue converts one decoded JSON value to its UNO-friendly Go type.
func optionValue(key string, value any) (any, error) {
	switch v := value.(type) {
	case json.Number:
		return numberValue(key, v)
	case bool:
		return v, nil
	case string:
		return v, nil
	default:
		return nil, fmt.Errorf("option %q: unsupported value %v (want a string, bool or number)", key, value)
	}
}

// numberValue maps a JSON number to int32 (long) by default, int64 (hyper) for
// integers beyond int32, and float64 (double) for fractional values.
func numberValue(key string, n json.Number) (any, error) {
	text := n.String()
	if strings.ContainsAny(text, ".eE") {
		f, err := strconv.ParseFloat(text, 64)
		if err != nil {
			return nil, fmt.Errorf("option %q: invalid number %q: %w", key, text, err)
		}
		return f, nil
	}

	if i, err := strconv.ParseInt(text, 10, 32); err == nil {
		return int32(i), nil
	}

	if i, err := strconv.ParseInt(text, 10, 64); err == nil {
		return i, nil
	}
	return nil, fmt.Errorf("option %q: number %q out of range", key, text)
}
