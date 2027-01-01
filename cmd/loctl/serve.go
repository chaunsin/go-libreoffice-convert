// Copyright (c) 2026-2027 chaunsin
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	loconvert "github.com/chaunsin/go-libreoffice-convert"
)

const (
	defaultHTTPListen = "127.0.0.1:8080"
	httpDocumentLimit = 64 << 20
	// httpRequestsPerWorker allows one running conversion, one queued request
	// and one downloading response per worker. The SDK schedules conversions.
	httpRequestsPerWorker = 3
)

type serveConverter interface {
	cmdConverter
	WritePrometheus(io.Writer) error
}

func serveUsage() {
	fmt.Fprintln(os.Stderr, "Usage: loctl serve [--listen IP:port] [--workers N]\n"+
		"--listen defaults to 127.0.0.1:8080; the listener must be loopback.\n"+
		"--workers starts N local LibreOffice processes (standalone only, default 1;\n"+
		"passing --workers explicitly with --remote exits 1).\n"+
		"POST /v1/convert?format=pdf accepts a document as the raw request body.\n"+
		"GET /healthz reports availability. GET /metrics exposes Prometheus metrics.\n"+
		"Input and output are limited to 64 MiB.")
}

func cmdServe(ctx context.Context, args []string, cfg *loconvert.Config) int {
	flags := flag.NewFlagSet("serve", flag.ContinueOnError)
	flags.Usage = serveUsage

	address := flags.String("listen", defaultHTTPListen, "loopback listener")
	workerCount := max(1, cfg.Standalone.WorkerCount)
	flags.IntVar(&workerCount, "workers", workerCount, "local LibreOffice processes (standalone only)")

	if status, ok := parseFlags(flags, args); !ok {
		return status
	}

	workersSet := false

	flags.Visit(func(f *flag.Flag) {
		if f.Name == "workers" {
			workersSet = true
		}
	})

	if cfg.Mode != loconvert.ModeStandalone && workersSet {
		return failUsage("--workers is only valid in standalone mode")
	}

	host, _, err := net.SplitHostPort(*address)

	if flags.NArg() != 0 || err != nil || !net.ParseIP(host).IsLoopback() {
		serveUsage()
		return exitUsage
	}

	if cfg.Mode == loconvert.ModeStandalone {
		cfg.Standalone.WorkerCount = workerCount
	} else {
		workerCount = len(cfg.Remote.Endpoints)
	}

	if workerCount < 1 || workerCount > math.MaxInt/httpRequestsPerWorker {
		return failUsage("invalid worker count %d", workerCount)
	}

	cfg.Pool.QueueSize = workerCount

	converter, err := newConverter(ctx, loconvert.WithConfig(*cfg), loconvert.WithLimits(httpDocumentLimit, httpDocumentLimit))
	if err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "loctl: %v\n", err)
		return exitFailed
	}

	defer closeConverter(converter)

	client, ok := converter.(serveConverter)
	if !ok {
		fmt.Fprintln(os.Stderr, "loctl: converter does not expose metrics")
		return exitFailed
	}

	server := &http.Server{
		Addr: *address, Handler: conversionHandler(client, workerCount),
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
		_, _ = fmt.Fprintf(os.Stderr, "loctl: %v\n", err)
		return exitFailed
	}
	return exitOK
}

func conversionHandler(c serveConverter, workers int) http.Handler {
	mux := http.NewServeMux()
	// Convert releases its worker before WriteTo. Bound the buffers that slow
	// clients can retain after that point, including subsequent conversions.
	pending := make(chan struct{}, httpRequestsPerWorker*workers)

	mux.HandleFunc("POST /v1/convert", func(w http.ResponseWriter, r *http.Request) {
		if r.ContentLength > httpDocumentLimit {
			writeConversionError(w, http.StatusRequestEntityTooLarge, "DOCUMENT_TOO_LARGE")
			return
		}

		select {
		case pending <- struct{}{}:
			defer func() { <-pending }()
		default:
			writeConversionError(w, http.StatusTooManyRequests, string(loconvert.ErrQueueFull))
			return
		}

		format := strings.TrimSpace(r.URL.Query().Get("format"))
		if format == "" {
			format = "pdf"
		}

		// The SDK reads in a goroutine. Keep the ResponseWriter on this goroutine.
		body := http.MaxBytesReader(nil, r.Body, httpDocumentLimit)

		var output bytes.Buffer

		_, err := c.Convert(r.Context(), &loconvert.Request{
			SourceReader: body, DestinationWriter: &output, OutputFormat: format,
		})
		if err != nil {
			status, code := conversionHTTPError(err)
			if code == string(loconvert.ErrTimeout) || code == string(loconvert.ErrCanceled) {
				// Convert can return while its upload read is still blocked. Interrupt
				// that read before Close or HTTP/1 may wait for the remaining body.
				w.Header().Set("Connection", "close")

				deadlineErr := http.NewResponseController(w).SetReadDeadline(time.Now())
				if deadlineErr != nil && !errors.Is(deadlineErr, http.ErrNotSupported) {
					fmt.Fprintln(os.Stderr, "loctl: interrupt upload:", deadlineErr)
				}

				_ = body.Close()
			}

			// BaseContext is canceled on shutdown even when the client is still
			// connected. Returning without a response would send an empty 200.
			writeConversionError(w, status, code)
			return
		}

		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Length", strconv.Itoa(output.Len()))
		w.Header().Set("X-Content-Type-Options", "nosniff")

		if strings.EqualFold(format, "pdf") {
			w.Header().Set("Content-Type", "application/pdf")
		}

		if _, writeErr := output.WriteTo(w); writeErr != nil && r.Context().Err() == nil {
			fmt.Fprintln(os.Stderr, "loctl: write conversion response:", writeErr)
		}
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
			fmt.Fprintln(os.Stderr, "loctl: write metrics:", err)
		}
	})
	return mux
}

func writeConversionError(w http.ResponseWriter, status int, code string) {
	// On early rejection, HTTP/1 otherwise drains a small or chunked upload
	// before sending the status, which can stall on a slow client.
	if status == http.StatusTooManyRequests || status == http.StatusRequestEntityTooLarge {
		w.Header().Set("Connection", "close")
	}

	http.Error(w, code, status)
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
	case loconvert.ErrWorkerUnhealthy, loconvert.ErrClosed, loconvert.ErrCanceled:
		status = http.StatusServiceUnavailable
	}
	return status, string(converted.Code)
}
