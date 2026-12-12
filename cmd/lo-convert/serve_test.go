// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	loconvert "github.com/chaunsin/go-libreoffice-convert"
)

type httpTestConverter struct{ fakeConverterClient }

func (c *httpTestConverter) WritePrometheus(w io.Writer) error {
	_, err := io.WriteString(w, "loconvert_tasks_started_total 1\n")
	return err
}

func TestHTTPConversionAndObservability(t *testing.T) {
	client := &httpTestConverter{fakeConverterClient: fakeConverterClient{
		caps: &loconvert.Capabilities{},
		convertFn: func(_ context.Context, req *loconvert.Request) (*loconvert.Result, error) {
			data, err := io.ReadAll(req.SourceReader)
			if err != nil {
				return nil, err
			}

			if req.OutputFormat != "pdf" || string(data) != "test-document" {
				return nil, errors.New("unexpected document or format")
			}

			_, err = io.WriteString(req.DestinationWriter, "%PDF-test")
			return &loconvert.Result{}, err
		},
	}}
	handler := conversionHandler(client)

	for _, test := range []struct {
		name, method, path, body string
		size                     int64
		status                   int
		output                   string
	}{
		{"convert", http.MethodPost, "/v1/convert", "test-document", 13, http.StatusOK, "%PDF-test"},
		{"large", http.MethodPost, "/v1/convert?format=pdf", "", httpDocumentLimit + 1, http.StatusRequestEntityTooLarge, "DOCUMENT_TOO_LARGE"},
		{"health", http.MethodGet, "/healthz", "", 0, http.StatusNoContent, ""},
		{"metrics", http.MethodGet, "/metrics", "", 0, http.StatusOK, "loconvert_tasks_started_total 1"},
	} {
		t.Run(test.name, func(t *testing.T) {
			request := httptest.NewRequestWithContext(t.Context(), test.method, test.path, strings.NewReader(test.body))
			request.ContentLength = test.size
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)

			if response.Code != test.status || !strings.Contains(response.Body.String(), test.output) {
				t.Fatalf("status %d, body %q", response.Code, response.Body.String())
			}
		})
	}
}

func TestHTTPBusyAndCancellation(t *testing.T) {
	entered := make(chan struct{})
	returned := make(chan struct{})
	client := &httpTestConverter{fakeConverterClient: fakeConverterClient{
		convertFn: func(ctx context.Context, _ *loconvert.Request) (*loconvert.Result, error) {
			close(entered)
			<-ctx.Done()
			return nil, ctx.Err()
		},
	}}
	handler := conversionHandler(client)

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	go func() {
		defer close(returned)

		handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/convert", nil))
	}()

	<-entered

	busy := httptest.NewRecorder()
	handler.ServeHTTP(busy, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/convert", nil))

	if busy.Code != http.StatusTooManyRequests {
		t.Fatalf("busy status = %d, want 429", busy.Code)
	}

	cancel()
	<-returned
}

func TestHTTPErrorCodeDoesNotExposeCause(t *testing.T) {
	status, code := conversionHTTPError(&loconvert.Error{Code: loconvert.ErrWrongPassword, Message: "private-password"})
	if status != http.StatusUnprocessableEntity || code != "WRONG_PASSWORD" {
		t.Fatalf("status = %d, code = %q", status, code)
	}

	status, _ = conversionHTTPError(&http.MaxBytesError{Limit: 1})
	if status != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized payload = %d, want 413", status)
	}
}
