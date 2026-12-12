// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	loconvert "github.com/chaunsin/go-libreoffice-convert"
)

const (
	defaultHTTPListen = "127.0.0.1:8080"
	httpDocumentLimit = 64 << 20
)

type serveConverter interface {
	cmdConverter
	WritePrometheus(io.Writer) error
}

func serveUsage() {
	fmt.Fprintln(os.Stderr, "Usage: lo-convert serve [--listen IP:port]\n"+
		"POST /v1/convert?format=pdf accepts a document as the raw request body.\n"+
		"GET /healthz reports availability. GET /metrics exposes Prometheus metrics.\n"+
		"The listener must be loopback. Input and output are limited to 64 MiB.")
}

func cmdServe(ctx context.Context, args []string, options func() []loconvert.Option) int {
	flags := flag.NewFlagSet("serve", flag.ContinueOnError)
	flags.Usage = serveUsage

	address := flags.String("listen", defaultHTTPListen, "loopback listener")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return exitOK
		}
		return exitUsage
	}

	host, _, err := net.SplitHostPort(*address)

	if flags.NArg() != 0 || err != nil || !net.ParseIP(host).IsLoopback() {
		serveUsage()
		return exitUsage
	}

	converter, err := newConverter(ctx, append(options(), loconvert.WithLimits(httpDocumentLimit, httpDocumentLimit))...)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return exitFailed
	}
	defer func() {
		if closeErr := converter.Close(); closeErr != nil {
			fmt.Fprintln(os.Stderr, closeErr)
		}
	}()

	client, ok := converter.(serveConverter)
	if !ok {
		fmt.Fprintln(os.Stderr, "lo-convert: converter does not expose metrics")
		return exitFailed
	}

	server := &http.Server{
		Addr: *address, Handler: conversionHandler(client),
		ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 2 * time.Minute,
		WriteTimeout: 2 * time.Minute, IdleTimeout: 30 * time.Second,
		BaseContext: func(net.Listener) context.Context { return ctx },
	}
	done := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		defer close(done)

		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		if shutdownErr := server.Shutdown(shutdownCtx); shutdownErr != nil {
			_ = server.Close()
		}
	})
	err = server.ListenAndServe()

	if !stop() {
		<-done
	}

	if err != nil && !errors.Is(err, http.ErrServerClosed) {
		fmt.Fprintln(os.Stderr, err)
		return exitFailed
	}
	return exitOK
}

func conversionHandler(c serveConverter) http.Handler {
	mux := http.NewServeMux()
	active := make(chan struct{}, 1)

	mux.HandleFunc("POST /v1/convert", func(w http.ResponseWriter, r *http.Request) {
		if r.ContentLength > httpDocumentLimit {
			http.Error(w, "DOCUMENT_TOO_LARGE", http.StatusRequestEntityTooLarge)
			return
		}

		select {
		case active <- struct{}{}:
			defer func() { <-active }()
		default:
			http.Error(w, string(loconvert.ErrQueueFull), http.StatusTooManyRequests)
			return
		}

		format := strings.TrimSpace(r.URL.Query().Get("format"))
		if format == "" {
			format = "pdf"
		}

		body := http.MaxBytesReader(w, r.Body, httpDocumentLimit)
		defer func() { _ = body.Close() }()

		var output bytes.Buffer

		_, err := c.Convert(r.Context(), &loconvert.Request{
			SourceReader: body, DestinationWriter: &output, OutputFormat: format,
		})
		if err != nil {
			if r.Context().Err() != nil {
				return
			}

			status, code := conversionHTTPError(err)
			http.Error(w, code, status)
			return
		}

		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("X-Content-Type-Options", "nosniff")

		if strings.EqualFold(format, "pdf") {
			w.Header().Set("Content-Type", "application/pdf")
		}

		_, _ = output.WriteTo(w)
	})
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		if _, err := c.Capabilities(r.Context()); err != nil {
			http.Error(w, string(loconvert.ErrWorkerUnhealthy), http.StatusServiceUnavailable)
			return
		}

		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET /metrics", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")

		if err := c.WritePrometheus(w); err != nil {
			fmt.Fprintln(os.Stderr, "lo-convert: write metrics:", err)
		}
	})
	return mux
}

func conversionHTTPError(err error) (int, string) {
	if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
		return http.StatusRequestEntityTooLarge, "DOCUMENT_TOO_LARGE"
	}

	converted, ok := errors.AsType[*loconvert.Error](err)
	if !ok {
		return http.StatusInternalServerError, string(loconvert.ErrInternal)
	}

	status := http.StatusInternalServerError

	switch converted.Code { //nolint:exhaustive // Other SDK errors are internal HTTP failures.
	case loconvert.ErrInvalidConfig:
		status = http.StatusBadRequest
	case loconvert.ErrUnsupportedFormat, loconvert.ErrDocumentLoad, loconvert.ErrWrongPassword:
		status = http.StatusUnprocessableEntity
	case loconvert.ErrTimeout:
		status = http.StatusGatewayTimeout
	case loconvert.ErrQueueFull:
		status = http.StatusTooManyRequests
	case loconvert.ErrWorkerUnhealthy, loconvert.ErrClosed:
		status = http.StatusServiceUnavailable
	}
	return status, string(converted.Code)
}
