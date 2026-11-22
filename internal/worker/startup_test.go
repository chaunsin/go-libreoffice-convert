// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package worker

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"testing"
	"time"
)

// closeErrorSession fails on Close so Pool.Close must report every failure.
type closeErrorSession struct {
	fakeSession

	err error
}

func (s *closeErrorSession) Close() error {
	_ = s.fakeSession.Close()
	return s.err
}

func TestNewDialsEndpointsConcurrently(t *testing.T) {
	entered := make(chan string, 2)
	gate := make(chan struct{})

	//nolint:unparam // the Dial signature is fixed by worker.Config.
	dial := func(_ context.Context, endpoint string, _ *slog.Logger) (Session, error) {
		entered <- endpoint

		<-gate
		return &fakeSession{}, nil
	}

	done := make(chan error, 1)

	go func() {
		p, err := New(context.Background(), []string{"127.0.0.1:2002", "127.0.0.1:2003"},
			WithDial(dial))
		if p != nil {
			_ = p.Close()
		}

		done <- err
	}()

	// A serial implementation would block in the first dial and never send
	// a second endpoint; the gate is always closed so neither side leaks.
	for range 2 {
		select {
		case <-entered:
		case <-time.After(2 * time.Second):
			close(gate)
			t.Fatal("dials were serialized")
		}
	}

	close(gate)

	if err := <-done; err != nil {
		t.Fatalf("New: %v", err)
	}
}

func TestNewAllOrNothingJoinsDialErrors(t *testing.T) {
	first := errors.New("first endpoint failed")
	second := errors.New("second endpoint failed")

	var (
		closedMu sync.Mutex
		closed   int
	)

	dial := func(_ context.Context, endpoint string, _ *slog.Logger) (Session, error) {
		if endpoint == "127.0.0.1:2002" {
			return &closeTrackingSession{closed: &closed, mu: &closedMu}, nil
		}

		if endpoint == "127.0.0.1:2003" {
			return nil, first
		}
		return nil, second
	}

	_, err := New(context.Background(),
		[]string{"127.0.0.1:2002", "127.0.0.1:2003", "127.0.0.1:2004"},
		WithDial(dial))
	if err == nil {
		t.Fatal("New accepted a partial startup")
	}

	if !errors.Is(err, first) || !errors.Is(err, second) {
		t.Fatalf("New error = %v, want both dial failures", err)
	}

	closedMu.Lock()
	defer closedMu.Unlock()

	if closed != 1 {
		t.Fatalf("successful dials closed = %d, want 1", closed)
	}
}

type closeTrackingSession struct {
	fakeSession

	mu     *sync.Mutex
	closed *int
}

func (s *closeTrackingSession) Close() error {
	s.mu.Lock()
	(*s.closed)++
	s.mu.Unlock()
	return nil
}

func TestCloseJoinsSessionErrors(t *testing.T) {
	first := errors.New("first close failed")
	second := errors.New("second close failed")

	s1 := &closeErrorSession{err: first}
	s2 := &closeErrorSession{err: second}

	p, err := New(context.Background(), []string{"127.0.0.1:2002", "127.0.0.1:2003"},
		func(o *Config) {
			o.Dial = func(_ context.Context, endpoint string, _ *slog.Logger) (Session, error) {
				if endpoint == "127.0.0.1:2002" {
					return s1, nil
				}
				return s2, nil
			}
		})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	if err := p.Close(); !errors.Is(err, first) || !errors.Is(err, second) {
		t.Fatalf("Close error = %v, want both session failures", err)
	}

	if s1.closed.Value() != 1 || s2.closed.Value() != 1 {
		t.Fatalf("sessions closed = %d/%d, want 1/1", s1.closed.Value(), s2.closed.Value())
	}
}
