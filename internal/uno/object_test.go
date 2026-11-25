// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package uno

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/chaunsin/go-libreoffice-convert/internal/unotype"
	"github.com/chaunsin/go-libreoffice-convert/internal/urp"
)

func TestSupportedServiceNames(t *testing.T) {
	want := []string{"com.sun.star.text.TextDocument", "com.sun.star.document.OfficeDocument"}

	var queries atomic.Int32

	f := newFakeTransport()
	f.handle = serviceHandle(func() (any, []any, error) {
		queries.Add(1)
		return []any{want[0], want[1]}, nil, nil
	})

	s := testSession(t, f)
	defer func() { _ = s.Close() }()

	// The session context stands in for a loaded document object; each call on
	// it must issue its own authoritative query, independent of the remote OID.
	doc := s.Context()

	first, err := doc.SupportedServiceNames(context.Background())
	if err != nil {
		t.Fatalf("first query: %v", err)
	}

	if !slices.Equal(first, want) {
		t.Fatalf("services = %v, want %v", first, want)
	}

	// Mutating a result must not affect the next call: every call performs a
	// fresh authoritative roundtrip.
	first[0] = "mutated"

	second, err := doc.SupportedServiceNames(context.Background())
	if err != nil {
		t.Fatalf("second query: %v", err)
	}

	if !slices.Equal(second, want) {
		t.Fatalf("services = %v, want %v", second, want)
	}

	if got := queries.Load(); got != 2 {
		t.Fatalf("getSupportedServiceNames roundtrips = %d, want 2", got)
	}
}

func TestSupportedServiceNamesConcurrent(t *testing.T) {
	const service = "com.sun.star.text.TextDocument"

	var queries atomic.Int32

	f := newFakeTransport()
	f.handle = serviceHandle(func() (any, []any, error) {
		queries.Add(1)
		return []any{service}, nil, nil
	})

	s := testSession(t, f)
	defer func() { _ = s.Close() }()

	doc := s.Context()

	const callers = 16

	var (
		wg   sync.WaitGroup
		errs = make(chan error, callers)
	)

	for range callers {
		wg.Go(func() {
			names, err := doc.SupportedServiceNames(context.Background())
			if err != nil {
				errs <- err
				return
			}

			if len(names) != 1 || names[0] != service {
				errs <- fmt.Errorf("services = %v, want [%s]", names, service)
			}
		})
	}

	wg.Wait()
	close(errs)

	for err := range errs {
		t.Error(err)
	}

	if got := queries.Load(); got != callers {
		t.Fatalf("getSupportedServiceNames roundtrips = %d, want %d", got, callers)
	}
}

func TestSupportedServiceNamesErrorRetry(t *testing.T) {
	queryErr := errors.New("scripted service query failure")
	service := "com.sun.star.text.TextDocument"

	var queries atomic.Int32

	f := newFakeTransport()
	f.handle = serviceHandle(func() (any, []any, error) {
		if queries.Add(1) == 1 {
			return nil, nil, queryErr
		}
		return []any{service}, nil, nil
	})

	s := testSession(t, f)
	defer func() { _ = s.Close() }()

	doc := s.Context()
	ctx := context.Background()

	if _, err := doc.SupportedServiceNames(ctx); !errors.Is(err, queryErr) {
		t.Fatalf("first query err = %v, want %v", err, queryErr)
	}

	names, err := doc.SupportedServiceNames(ctx)
	if err != nil {
		t.Fatalf("retry after failure: %v", err)
	}

	if len(names) != 1 || names[0] != service {
		t.Fatalf("services = %v, want [%s]", names, service)
	}

	// Every call is authoritative: even after a successful retry the next
	// call issues another roundtrip.
	if _, err := doc.SupportedServiceNames(ctx); err != nil {
		t.Fatalf("third query: %v", err)
	}

	if got := queries.Load(); got != 3 {
		t.Fatalf("getSupportedServiceNames roundtrips = %d, want 3", got)
	}
}

func TestSupportedServiceNamesProtocolErrors(t *testing.T) {
	for _, tc := range []struct {
		name  string
		reply any
	}{
		{name: "not a sequence", reply: "text"},
		{name: "non-string element", reply: []any{42}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeTransport()
			f.handle = serviceHandle(func() (any, []any, error) {
				return tc.reply, nil, nil
			})

			s := testSession(t, f)
			defer func() { _ = s.Close() }()

			_, err := s.Context().SupportedServiceNames(context.Background())
			if !errors.Is(err, urp.ErrProtocol) {
				t.Fatalf("err = %v, want ErrProtocol", err)
			}
		})
	}
}

func TestObjectReleaseNil(t *testing.T) {
	var o *Object
	if err := o.Release(); err != nil {
		t.Fatalf("(*Object)(nil).Release() = %v, want nil", err)
	}
}

func TestObjectNilReceiverGuards(t *testing.T) {
	var o *Object
	if o.OID() != "" {
		t.Fatalf("(*Object)(nil).OID() = %q, want empty", o.OID())
	}

	if o.Interface() != nil {
		t.Fatalf("(*Object)(nil).Interface() = %v, want nil", o.Interface())
	}

	if _, _, err := o.Call(context.Background(), GetServiceManager); err == nil {
		t.Fatal("(*Object)(nil).Call succeeded, want error")
	}

	if _, err := o.QueryInterface(context.Background(), XInterface); err == nil {
		t.Fatal("(*Object)(nil).QueryInterface succeeded, want error")
	}

	if _, err := o.SupportedServiceNames(context.Background()); err == nil {
		t.Fatal("(*Object)(nil).SupportedServiceNames succeeded, want error")
	}

	// Non-nil object with nil session/conn must also not panic.
	detached := &Object{oid: "detached"}
	if err := detached.Release(); err != nil {
		t.Fatalf("detached.Release() = %v, want nil", err)
	}

	if _, _, err := detached.Call(context.Background(), GetServiceManager); err == nil {
		t.Fatal("detached.Call succeeded, want error")
	}

	// Nil interface in QueryInterface must be rejected without panicking.
	f := newFakeTransport()

	s := testSession(t, f)
	defer func() { _ = s.Close() }()

	if _, err := s.Context().QueryInterface(context.Background(), nil); err == nil {
		t.Fatal("QueryInterface(nil) succeeded, want error")
	}
}

func TestObjectCallErrorClassification(t *testing.T) {
	t.Run("remote error preserved without protocol wrap", func(t *testing.T) {
		remote := &urp.RemoteError{
			Type:    &unotype.Type{Class: unotype.ClassException, Name: "com.sun.star.lang.IllegalArgumentException"},
			Message: "test remote error",
		}

		f := newFakeTransport()
		f.handle = func(c fakeCall) (any, []any, error) {
			if c.method == GetServiceManager {
				return nil, nil, remote
			}
			return bootstrapHandle(c)
		}

		s := testSession(t, f)
		defer func() { _ = s.Close() }()

		_, _, err := s.Context().Call(context.Background(), GetServiceManager)
		if err == nil {
			t.Fatal("Call succeeded, want error")
		}

		if errors.Is(err, urp.ErrProtocol) {
			t.Fatalf("RemoteError must NOT be marked with ErrProtocol, got %v", err)
		}

		var gotRemote *urp.RemoteError
		if !errors.As(err, &gotRemote) || gotRemote.Message != "test remote error" {
			t.Fatalf("expected *urp.RemoteError, got %v", err)
		}
	})

	t.Run("context canceled preserved without protocol wrap", func(t *testing.T) {
		f := newFakeTransport()
		f.handle = func(c fakeCall) (any, []any, error) {
			if c.method == GetServiceManager {
				return nil, nil, context.Canceled
			}
			return bootstrapHandle(c)
		}

		s := testSession(t, f)
		defer func() { _ = s.Close() }()

		_, _, err := s.Context().Call(context.Background(), GetServiceManager)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}

		if errors.Is(err, urp.ErrProtocol) {
			t.Fatalf("context.Canceled must NOT be marked with ErrProtocol, got %v", err)
		}
	})

	t.Run("generic transport error is marked with protocol", func(t *testing.T) {
		f := newFakeTransport()
		f.handle = func(c fakeCall) (any, []any, error) {
			if c.method == GetServiceManager {
				return nil, nil, errors.New("raw wire error")
			}
			return bootstrapHandle(c)
		}

		s := testSession(t, f)
		defer func() { _ = s.Close() }()

		_, _, err := s.Context().Call(context.Background(), GetServiceManager)
		if err == nil {
			t.Fatal("Call succeeded, want error")
		}

		if !errors.Is(err, urp.ErrProtocol) {
			t.Fatalf("generic error must be marked with ErrProtocol, got %v", err)
		}
	})
}

// serviceHandle answers XServiceInfo queries on top of the bootstrap sequence;
// callers count the getSupportedServiceNames roundtrips in reply so tests can
// assert how many authoritative queries a scenario issued.
func serviceHandle(reply func() (any, []any, error)) func(fakeCall) (any, []any, error) {
	return func(c fakeCall) (any, []any, error) {
		if c.method == GetSupportedServiceNames {
			return reply()
		}
		return bootstrapHandle(c)
	}
}
