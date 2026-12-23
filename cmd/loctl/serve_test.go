// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	loconvert "github.com/chaunsin/go-libreoffice-convert"
)

type httpTestConverter struct{ fakeConverterClient }

func (c *httpTestConverter) WritePrometheus(w io.Writer) error {
	_, err := io.WriteString(w, "loconvert_tasks_started_total 1\n")
	return err
}

func TestServeWorkerOptions(t *testing.T) {
	original := newConverter

	t.Cleanup(func() { newConverter = original })

	for _, test := range []struct {
		name           string
		args           []string
		workers, queue int
		wantErr        string
	}{
		{"default", []string{"serve"}, 1, 1, ""},
		{"local pool", []string{"serve", "--workers=3"}, 3, 3, ""},
		{"remote endpoint", []string{"--remote", "serve"}, 0, 1, ""},
		{"remote process count", []string{"--remote", "serve", "--workers=2"}, 0, 0, "--workers is only valid in standalone mode"},
		{"remote explicit default count", []string{"--remote", "serve", "--workers=1"}, 0, 0, "--workers is only valid in standalone mode"},
		{"zero", []string{"serve", "--workers=0"}, 0, 0, ""},
		{"negative", []string{"serve", "--workers=-1"}, 0, 0, ""},
		{"overflow", []string{"serve", "--workers=9223372036854775807"}, 0, 0, ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			var got loconvert.Config

			newConverter = func(_ context.Context, opts ...loconvert.Option) (cmdConverter, error) {
				for _, opt := range opts {
					opt(&got)
				}
				return nil, errors.New("stop after configuration")
			}

			var code int

			stderr := captureStderr(t, func() { code = run(test.args) })

			if test.queue == 0 {
				if code != exitUsage || got.Limits.MaxInputSize != 0 {
					t.Fatalf("invalid command reached startup or returned wrong exit code %d", code)
				}

				if test.wantErr != "" && !strings.Contains(stderr, test.wantErr) {
					t.Fatalf("stderr = %q, want substring %q", stderr, test.wantErr)
				}
				return
			}

			if code != exitFailed || got.Standalone.WorkerCount != test.workers || got.Pool.QueueSize != test.queue {
				t.Fatalf("exit %d, workers %d, queue %d", code, got.Standalone.WorkerCount, got.Pool.QueueSize)
			}

			if got.Limits.MaxInputSize != httpDocumentLimit || got.Limits.MaxOutputSize != httpDocumentLimit {
				t.Fatalf("document limits = %+v", got.Limits)
			}
		})
	}
}

func TestServeFailurePrefixes(t *testing.T) {
	t.Run("startup", func(t *testing.T) {
		original := newConverter

		t.Cleanup(func() { newConverter = original })

		newConverter = func(context.Context, ...loconvert.Option) (cmdConverter, error) {
			return nil, errors.New("startup failed")
		}

		var code int

		stderr := captureStderr(t, func() { code = run([]string{"serve"}) })
		if code != exitFailed {
			t.Fatalf("startup failure exit = %d, want %d", code, exitFailed)
		}

		if stderr != "loctl: startup failed\n" {
			t.Fatalf("stderr = %q, want loctl-prefixed startup failure", stderr)
		}
	})

	t.Run("listen", func(t *testing.T) {
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("reserve loopback listener: %v", err)
		}

		defer func() { _ = listener.Close() }()

		withMockConverter(t, &httpTestConverter{fakeConverterClient: fakeConverterClient{
			caps: &loconvert.Capabilities{},
		}})

		var code int

		stderr := captureStderr(t, func() {
			code = run([]string{"serve", "--listen", listener.Addr().String()})
		})
		if code != exitFailed {
			t.Fatalf("listen failure exit = %d, want %d", code, exitFailed)
		}

		if !strings.HasPrefix(stderr, "loctl: ") {
			t.Fatalf("stderr = %q, want loctl prefix", stderr)
		}
	})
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
	handler := conversionHandler(client, 1)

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

			if test.name == "convert" && response.Header().Get("Content-Length") != "9" {
				t.Fatalf("unexpected response size %q", response.Header().Get("Content-Length"))
			}
		})
	}
}

func TestHTTPBusyAndCancellation(t *testing.T) {
	entered := make(chan struct{})
	returned := make(chan struct{})
	client := &httpTestConverter{fakeConverterClient: fakeConverterClient{
		convertFn: func(ctx context.Context, req *loconvert.Request) (*loconvert.Result, error) {
			switch req.OutputFormat {
			case "txt":
				return &loconvert.Result{}, nil
			case "odt":
				return nil, &loconvert.Error{Code: loconvert.ErrQueueFull}
			}

			close(entered)
			<-ctx.Done()
			return nil, &loconvert.Error{Code: loconvert.ErrCanceled, Cause: ctx.Err()}
		},
	}}
	handler := conversionHandler(client, 2)

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	canceled := httptest.NewRecorder()

	go func() {
		defer close(returned)

		handler.ServeHTTP(canceled, httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/convert", nil))
	}()

	<-entered

	parallel := httptest.NewRecorder()
	handler.ServeHTTP(parallel, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/convert?format=txt", nil))

	if parallel.Code != http.StatusOK {
		t.Fatalf("second worker status = %d, want 200", parallel.Code)
	}

	busy := httptest.NewRecorder()
	handler.ServeHTTP(busy, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/convert?format=odt", strings.NewReader("pending")))

	if busy.Code != http.StatusTooManyRequests || busy.Header().Get("Connection") != "close" {
		t.Fatalf("busy status = %d, headers = %v", busy.Code, busy.Header())
	}

	cancel()
	<-returned

	if canceled.Code != http.StatusServiceUnavailable {
		t.Fatalf("canceled request returned %d, want 503", canceled.Code)
	}
}

func TestHTTPConversionCancellation(t *testing.T) {
	for _, scenario := range []string{"server shutdown", "client disconnect"} {
		t.Run(scenario, func(t *testing.T) {
			base, stop := context.WithCancel(t.Context())
			defer stop()

			entered := make(chan struct{})
			canceled := make(chan struct{})
			client := &httpTestConverter{fakeConverterClient: fakeConverterClient{
				convertFn: func(ctx context.Context, req *loconvert.Request) (*loconvert.Result, error) {
					if _, err := io.Copy(io.Discard, req.SourceReader); err != nil {
						return nil, err
					}

					close(entered)
					<-ctx.Done()
					close(canceled)
					return nil, &loconvert.Error{Code: loconvert.ErrCanceled, Cause: ctx.Err()}
				},
			}}
			conn := openHTTPConversion(base, t, client, 1)

			select {
			case <-entered:
			case <-time.After(2 * time.Second):
				t.Fatal("conversion did not start")
			}

			if scenario == "server shutdown" {
				stop()
				checkConversionResponse(t, conn, http.StatusServiceUnavailable, loconvert.ErrCanceled)
				return
			}

			if err := conn.Close(); err != nil {
				t.Fatal(err)
			}

			select {
			case <-canceled:
			case <-time.After(2 * time.Second):
				t.Fatal("disconnect did not cancel the request")
			}
		})
	}
}

func TestHTTPStalledUpload(t *testing.T) {
	readDone := make(chan error, 1)
	client := &httpTestConverter{fakeConverterClient: fakeConverterClient{
		convertFn: func(ctx context.Context, req *loconvert.Request) (*loconvert.Result, error) {
			if _, err := io.ReadFull(req.SourceReader, make([]byte, 1)); err != nil {
				return nil, err
			}

			// Like the SDK's runIO, return on the task deadline even while the
			// read for the rest of the request is blocked on the socket.
			task, cancel := context.WithTimeout(ctx, 25*time.Millisecond)
			defer cancel()

			go func() {
				_, err := io.Copy(io.Discard, req.SourceReader)
				readDone <- err
			}()

			<-task.Done()
			return nil, &loconvert.Error{Code: loconvert.ErrTimeout, Cause: task.Err()}
		},
	}}
	conn := openHTTPConversion(t.Context(), t, client, 2)
	checkConversionResponse(t, conn, http.StatusGatewayTimeout, loconvert.ErrTimeout)

	select {
	case err := <-readDone:
		if err == nil {
			t.Fatal("partial upload unexpectedly reached EOF")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("upload read outlived the failed request")
	}
}

type slowHTTPResponse struct {
	*httptest.ResponseRecorder

	release <-chan struct{}
}

func (r *slowHTTPResponse) Write(p []byte) (int, error) {
	<-r.release
	return r.ResponseRecorder.Write(p)
}

func TestHTTPSlowDownloadsAreBounded(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})

		var conversions int

		client := &httpTestConverter{fakeConverterClient: fakeConverterClient{
			convertFn: func(_ context.Context, req *loconvert.Request) (*loconvert.Result, error) {
				conversions++
				_, err := io.WriteString(req.DestinationWriter, "%PDF-test")
				return &loconvert.Result{}, err
			},
		}}
		handler := conversionHandler(client, 1)
		request := func() *http.Request {
			return httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/convert", nil)
		}

		for i := range 3 {
			go handler.ServeHTTP(&slowHTTPResponse{httptest.NewRecorder(), release}, request())

			synctest.Wait()

			if conversions != i+1 {
				t.Errorf("slow downloads blocked conversion %d", i+1)
			}
		}

		busy := httptest.NewRecorder()
		handler.ServeHTTP(busy, request())

		if busy.Code != http.StatusTooManyRequests || conversions != 3 {
			t.Errorf("status %d, conversions %d, want 429 before conversion", busy.Code, conversions)
		}

		close(release)
		synctest.Wait()

		next := httptest.NewRecorder()
		handler.ServeHTTP(next, request())

		if next.Code != http.StatusOK || conversions != 4 {
			t.Fatalf("status %d, conversions %d after releasing downloads", next.Code, conversions)
		}
	})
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

// pipeListener serves one in-memory net.Pipe connection to http.Server so
// HTTP/1.1 cancellation and upload-interruption tests need no real socket.
type pipeListener struct {
	conns  chan net.Conn
	closed chan struct{}
	once   sync.Once
}

func newPipeListener(conn net.Conn) *pipeListener {
	ch := make(chan net.Conn, 1)
	ch <- conn
	return &pipeListener{conns: ch, closed: make(chan struct{})}
}

func (l *pipeListener) Accept() (net.Conn, error) {
	select {
	case conn := <-l.conns:
		return conn, nil
	case <-l.closed:
		return nil, net.ErrClosed
	}
}

func (l *pipeListener) Close() error {
	l.once.Do(func() { close(l.closed) })
	return nil
}

func (*pipeListener) Addr() net.Addr {
	return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)}
}

// openHTTPConversion sends just one byte so the caller can leave the upload
// incomplete while reading the HTTP/1.1 response on the same connection.
func openHTTPConversion(ctx context.Context, t *testing.T, client *httpTestConverter, size int) net.Conn {
	t.Helper()

	clientConn, serverConn := net.Pipe()
	listener := newPipeListener(serverConn)
	server := &http.Server{
		Handler:           conversionHandler(client, 1),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       2 * time.Minute,
		BaseContext:       func(net.Listener) context.Context { return ctx },
	}
	serveDone := make(chan struct{})

	go func() {
		defer close(serveDone)

		_ = server.Serve(listener)
	}()

	t.Cleanup(func() {
		_ = clientConn.Close()

		shutdownCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()

		if err := server.Shutdown(shutdownCtx); err != nil {
			_ = server.Close()
		}

		<-serveDone
	})

	if err := clientConn.SetDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatal(err)
	}

	if _, err := fmt.Fprintf(clientConn, "POST /v1/convert HTTP/1.1\r\nHost: localhost\r\nContent-Length: %d\r\n\r\nx", size); err != nil {
		t.Fatal(err)
	}
	return clientConn
}

func checkConversionResponse(t *testing.T, conn net.Conn, status int, code loconvert.ErrorCode) {
	t.Helper()

	response, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = response.Body.Close() }()

	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}

	if response.StatusCode != status || strings.TrimSpace(string(body)) != string(code) {
		t.Fatalf("response %d %q, want %d %q", response.StatusCode, body, status, code)
	}
}
