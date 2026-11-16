// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"

	loconvert "github.com/chaunsin/go-libreoffice-convert"
)

// sceneBatch converts a slice of requests: equal length, same order, and a
// failing item reported through Result.Err without stopping the others.
func sceneBatch(ctx context.Context, args []string) error {
	srcs, err := sources(args)
	if err != nil {
		return err
	}

	dir, err := outputDir()
	if err != nil {
		return err
	}

	c, err := newConverter()
	if err != nil {
		return err
	}
	defer func() { _ = c.Close() }()

	requests := make([]*loconvert.Request, 0, len(srcs)+1)
	for i, src := range srcs {
		requests = append(requests, baseRequest(src, filepath.Join(dir, fmt.Sprintf("batch-%d.pdf", i))))
	}

	// A missing source makes one item fail deterministically.
	requests = append(requests, baseRequest(filepath.Join(dir, "missing.docx"), filepath.Join(dir, "missing.pdf")))

	results, err := c.ConvertBatch(ctx, requests)
	if err != nil {
		return fmt.Errorf("convertBatch overall failure: %w", err)
	}

	if len(results) != len(requests) {
		return fmt.Errorf("got %d results for %d requests", len(results), len(requests))
	}

	for i, res := range results {
		if res.Err != nil {
			_, _ = fmt.Fprintf(os.Stdout, "batch[%d]: %s -> FAILED: %v\n", i, res.InputPath, res.Err)
			continue
		}

		printResult(fmt.Sprintf("batch[%d]", i), res)
	}
	return nil
}

// scenePipeline submits many requests through ConvertStream. Production and
// result consumption are both channel-driven: a slow consumer applies
// backpressure instead of buffering the whole result set. Canceling the ctx
// stops dispatch; in-flight tasks converge on their own deadlines.
func scenePipeline(ctx context.Context, args []string) error {
	srcs, err := sources(args)
	if err != nil {
		return err
	}

	dir, err := outputDir()
	if err != nil {
		return err
	}

	c, err := newConverter()
	if err != nil {
		return err
	}
	defer func() { _ = c.Close() }()

	const total = 20

	requests := make(chan *loconvert.Request)

	go func() {
		defer close(requests)

		for i := range total {
			req := baseRequest(srcs[i%len(srcs)], filepath.Join(dir, fmt.Sprintf("pipeline-%02d.pdf", i)))

			select {
			case requests <- req:
			case <-ctx.Done():
				return
			}
		}
	}()

	ok, failed := 0, 0

	for res := range c.ConvertStream(ctx, requests) {
		if res.Err != nil {
			_, _ = fmt.Fprintf(os.Stdout, "pipeline item failed: %s: %v\n", res.InputPath, res.Err)
			failed++
		} else {
			ok++
		}

		// Slow consumer: without backpressure this would queue every result.
		time.Sleep(5 * time.Millisecond)
	}

	_, _ = fmt.Fprintf(os.Stdout, "pipeline: %d succeeded, %d failed, %d submitted (in-flight stayed bounded)\n", ok, failed, total)
	return nil
}

// sceneIter uses the iter.Seq2 form. Breaking out of the loop cancels the
// underlying production, so the remaining requests are never converted.
func sceneIter(ctx context.Context, args []string) error {
	srcs, err := sources(args)
	if err != nil {
		return err
	}

	dir, err := outputDir()
	if err != nil {
		return err
	}

	c, err := newConverter()
	if err != nil {
		return err
	}
	defer func() { _ = c.Close() }()

	const (
		submitted = 10
		consumed  = 3
	)

	seq := c.ConvertIter(ctx, func(yield func(*loconvert.Request) bool) {
		for i := range submitted {
			if !yield(baseRequest(srcs[i%len(srcs)], filepath.Join(dir, fmt.Sprintf("iter-%02d.pdf", i)))) {
				return
			}
		}
	})

	seen := 0

	for res, err := range seq {
		if err != nil {
			_, _ = fmt.Fprintf(os.Stdout, "iter[%d]: %v\n", seen, err)
		} else {
			printResult(fmt.Sprintf("iter[%d]", seen), res)
		}

		seen++
		if seen >= consumed {
			break // cancels the remaining 7 requests
		}
	}

	_, _ = fmt.Fprintf(os.Stdout, "iter: consumed %d of %d submitted; break canceled production\n", seen, submitted)
	_, _ = fmt.Fprintln(os.Stdout, "iter: in-flight tasks converge on their own deadlines (a CONNECTION log after cancel is expected)")
	return nil
}
