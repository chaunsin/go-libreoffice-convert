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
	"time"

	"github.com/chaunsin/go-libreoffice-convert/internal/unotype"
)

const (
	cacheWriterService = "com.sun.star.text.TextDocument"
	cacheOfficeService = "com.sun.star.document.OfficeDocument"
)

func TestServiceNamesCacheLifecycle(t *testing.T) {
	s, f := newCacheSession(t, serviceReply)
	defer func() { _ = s.Close() }()

	ctx := context.Background()
	want := []string{cacheWriterService, cacheOfficeService}

	const hint = "writer"

	// First call with a hint: miss, one authoritative query on a brand-new
	// document object.
	names, fromCache, err := s.ServiceNames(ctx, freshServiceDoc(s), hint)
	if err != nil {
		t.Fatalf("first ServiceNames: %v", err)
	}

	if fromCache {
		t.Fatal("first ServiceNames reported a cache hit")
	}

	if !slices.Equal(names, want) {
		t.Fatalf("services = %v, want %v", names, want)
	}

	assertServiceQueries(t, f, 1, "first call")

	// Second call with the same hint: hit, no additional UNO roundtrips.
	names, fromCache, err = s.ServiceNames(ctx, freshServiceDoc(s), hint)
	if err != nil {
		t.Fatalf("second ServiceNames: %v", err)
	}

	if !fromCache {
		t.Fatal("second ServiceNames with the same hint was not a cache hit")
	}

	if !slices.Equal(names, want) {
		t.Fatalf("cached services = %v, want %v", names, want)
	}

	assertServiceQueries(t, f, 1, "cache hit")

	// A caller mutating its copy must not corrupt the cached list.
	names[0] = "mutated"

	names, fromCache, err = s.ServiceNames(ctx, freshServiceDoc(s), hint)
	if err != nil {
		t.Fatalf("post-mutation ServiceNames: %v", err)
	}

	if !fromCache || !slices.Equal(names, want) {
		t.Fatalf("mutation leaked into cache: fromCache=%v services=%v", fromCache, names)
	}

	// A different hint is a new cache key: miss and a fresh query.
	_, fromCache, err = s.ServiceNames(ctx, freshServiceDoc(s), "calc")
	if err != nil {
		t.Fatalf("different-hint ServiceNames: %v", err)
	}

	if fromCache {
		t.Fatal("different hint unexpectedly hit the cache")
	}

	assertServiceQueries(t, f, 2, "different hint")

	// Explicit invalidation forces the next call to query again.
	s.InvalidateServiceCache(hint)

	_, fromCache, err = s.ServiceNames(ctx, freshServiceDoc(s), hint)
	if err != nil {
		t.Fatalf("post-invalidate ServiceNames: %v", err)
	}

	if fromCache {
		t.Fatal("call after InvalidateServiceCache unexpectedly hit the cache")
	}

	assertServiceQueries(t, f, 3, "after invalidation")

	// An empty hint is never cached: every call queries again.
	for range 2 {
		_, fromCache, err = s.ServiceNames(ctx, freshServiceDoc(s), "")
		if err != nil {
			t.Fatalf("empty-hint ServiceNames: %v", err)
		}

		if fromCache {
			t.Fatal("empty hint unexpectedly hit the cache")
		}
	}

	assertServiceQueries(t, f, 5, "empty hints")

	hits, misses := s.ServiceCacheStats()
	// The two empty-hint calls bypass the cache and are not counted as misses.
	if hits != 2 || misses != 3 {
		t.Fatalf("stats = (%d hits, %d misses), want (2, 3)", hits, misses)
	}
}

func TestServiceNamesErrorNotCached(t *testing.T) {
	queryErr := errors.New("scripted service query failure")
	calls := 0

	s, f := newCacheSession(t, func() (any, []any, error) {
		calls++
		if calls == 1 {
			return nil, nil, queryErr
		}
		return serviceReply()
	})
	defer func() { _ = s.Close() }()

	ctx := context.Background()

	const hint = "writer"

	_, fromCache, err := s.ServiceNames(ctx, freshServiceDoc(s), hint)
	if !errors.Is(err, queryErr) {
		t.Fatalf("first err = %v, want %v", err, queryErr)
	}

	if fromCache {
		t.Fatal("failed query reported a cache hit")
	}

	assertServiceQueries(t, f, 1, "failed query")

	// The same hint with a fresh doc: the failure was not cached, so a new
	// authoritative query runs and succeeds.
	names, fromCache, err := s.ServiceNames(ctx, freshServiceDoc(s), hint)
	if err != nil {
		t.Fatalf("retry: %v", err)
	}

	if fromCache {
		t.Fatal("retry after a failed query unexpectedly hit the cache")
	}

	if !slices.Equal(names, []string{cacheWriterService, cacheOfficeService}) {
		t.Fatalf("services = %v", names)
	}

	assertServiceQueries(t, f, 2, "retry")

	// The successful answer is now cached.
	_, fromCache, err = s.ServiceNames(ctx, freshServiceDoc(s), hint)
	if err != nil {
		t.Fatalf("cached query: %v", err)
	}

	if !fromCache {
		t.Fatal("successful answer was not cached")
	}

	assertServiceQueries(t, f, 2, "cached after retry")
}

func TestServiceCacheBoundedEntries(t *testing.T) {
	s, _ := newCacheSession(t, serviceReply)
	defer func() { _ = s.Close() }()

	ctx := context.Background()

	for i := range maxServiceCacheEntries {
		hint := fmt.Sprintf("class-%d", i)

		_, fromCache, err := s.ServiceNames(ctx, freshServiceDoc(s), hint)
		if err != nil {
			t.Fatalf("ServiceNames(%q): %v", hint, err)
		}

		if fromCache {
			t.Fatalf("fresh hint %q hit the cache", hint)
		}
	}

	// A new hint cannot be stored once the cap is reached.
	const overflow = "class-overflow"

	_, fromCache, err := s.ServiceNames(ctx, freshServiceDoc(s), overflow)
	if err != nil {
		t.Fatalf("overflow ServiceNames: %v", err)
	}

	if fromCache {
		t.Fatal("overflow hint unexpectedly hit the cache")
	}

	_, fromCache, err = s.ServiceNames(ctx, freshServiceDoc(s), overflow)
	if err != nil {
		t.Fatalf("second overflow ServiceNames: %v", err)
	}

	if fromCache {
		t.Fatal("overflow hint was stored despite the cap")
	}

	// Existing entries still hit.
	_, fromCache, err = s.ServiceNames(ctx, freshServiceDoc(s), "class-0")
	if err != nil {
		t.Fatalf("existing hint ServiceNames: %v", err)
	}

	if !fromCache {
		t.Fatal("existing hint stopped hitting the cache")
	}

	s.serviceCache.mu.RLock()
	size := len(s.serviceCache.names)
	s.serviceCache.mu.RUnlock()

	if size != maxServiceCacheEntries {
		t.Fatalf("cache size = %d, want %d", size, maxServiceCacheEntries)
	}
}

func TestServiceCacheResetOnDiscoverCapabilities(t *testing.T) {
	f := newFakeTransport()
	f.handle = func(c fakeCall) (any, []any, error) {
		if c.method == GetSupportedServiceNames {
			return serviceReply()
		}
		return discoverHandle(c)
	}

	s := testSession(t, f)
	defer func() { _ = s.Close() }()

	ctx := context.Background()

	const hint = "writer"

	_, fromCache, err := s.ServiceNames(ctx, freshServiceDoc(s), hint)
	if err != nil {
		t.Fatalf("first ServiceNames: %v", err)
	}

	if fromCache {
		t.Fatal("first ServiceNames hit the cache")
	}

	if _, discoverErr := s.DiscoverCapabilities(ctx); discoverErr != nil {
		t.Fatalf("DiscoverCapabilities: %v", discoverErr)
	}

	// The capability epoch changed: the same hint must query again.
	_, fromCache, err = s.ServiceNames(ctx, freshServiceDoc(s), hint)
	if err != nil {
		t.Fatalf("post-discovery ServiceNames: %v", err)
	}

	if fromCache {
		t.Fatal("cache survived DiscoverCapabilities")
	}
}

func TestServiceCacheResetOnFailedDiscoverCapabilities(t *testing.T) {
	discoveryErr := errors.New("scripted discovery failure")

	f := newFakeTransport()

	var failDiscovery bool

	f.handle = func(c fakeCall) (any, []any, error) {
		if c.method == GetSupportedServiceNames {
			return serviceReply()
		}

		if failDiscovery && c.method == GetElementNames {
			return nil, nil, discoveryErr
		}
		return discoverHandle(c)
	}

	s := testSession(t, f)
	defer func() { _ = s.Close() }()

	ctx := context.Background()

	const hint = "writer"

	// Prime the cache under the hint and confirm a hit.
	if _, _, err := s.ServiceNames(ctx, freshServiceDoc(s), hint); err != nil {
		t.Fatalf("prime ServiceNames: %v", err)
	}

	if _, fromCache, err := s.ServiceNames(ctx, freshServiceDoc(s), hint); err != nil || !fromCache {
		t.Fatalf("primed ServiceNames: fromCache=%v err=%v, want hit", fromCache, err)
	}

	// A failed refresh still marks a new capability epoch and must reset the
	// cache (capabilities.go promises a reset even on a failed refresh).
	failDiscovery = true

	if _, err := s.DiscoverCapabilities(ctx); !errors.Is(err, discoveryErr) {
		t.Fatalf("DiscoverCapabilities error = %v, want %v", err, discoveryErr)
	}

	// Restore discovery and prove the cached entry was cleared: the same hint
	// must issue a fresh authoritative query instead of hitting the cache.
	failDiscovery = false

	_, fromCache, err := s.ServiceNames(ctx, freshServiceDoc(s), hint)
	if err != nil {
		t.Fatalf("post-failure ServiceNames: %v", err)
	}

	if fromCache {
		t.Fatal("cache survived failed DiscoverCapabilities")
	}
}

func TestServiceCacheResetOnClose(t *testing.T) {
	s, f := newCacheSession(t, serviceReply)
	ctx := context.Background()

	const hint = "writer"

	if _, _, err := s.ServiceNames(ctx, freshServiceDoc(s), hint); err != nil {
		t.Fatalf("ServiceNames: %v", err)
	}

	s.serviceCache.mu.RLock()
	before := len(s.serviceCache.names)
	s.serviceCache.mu.RUnlock()

	if before != 1 {
		t.Fatalf("cache size before Close = %d, want 1", before)
	}

	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	s.serviceCache.mu.RLock()
	after := len(s.serviceCache.names)
	s.serviceCache.mu.RUnlock()

	if after != 0 {
		t.Fatalf("cache size after Close = %d, want 0", after)
	}

	// The fake transport still answers after Close, so the reset is observable
	// as a miss for the same hint.
	if _, fromCache, err := s.ServiceNames(ctx, freshServiceDoc(s), hint); err != nil || fromCache {
		t.Fatalf("post-Close ServiceNames: fromCache=%v err=%v, want miss without error", fromCache, err)
	}

	if f.closed != 1 {
		t.Fatalf("connection closed %d times, want 1", f.closed)
	}
}

func TestServiceCacheConcurrent(t *testing.T) {
	s, f := newCacheSession(t, serviceReply)
	defer func() { _ = s.Close() }()

	ctx := context.Background()

	const hint = "writer"

	want := []string{cacheWriterService, cacheOfficeService}

	const callers = 16

	var (
		wg   sync.WaitGroup
		errs = make(chan error, callers)
	)

	for range callers {
		wg.Go(func() {
			names, _, err := s.ServiceNames(ctx, freshServiceDoc(s), hint)
			if err != nil {
				errs <- fmt.Errorf("ServiceNames: %w", err)
				return
			}

			if !slices.Equal(names, want) {
				errs <- fmt.Errorf("services = %v, want %v", names, want)
			}
		})
	}

	wg.Wait()
	close(errs)

	for err := range errs {
		t.Error(err)
	}

	// Every caller either hit an existing entry or raced to store the first
	// authoritative answer; no caller saw a corrupt or partial list.
	s.serviceCache.mu.RLock()
	size := len(s.serviceCache.names)
	cached := slices.Clone(s.serviceCache.names[hint])
	s.serviceCache.mu.RUnlock()

	if size != 1 {
		t.Fatalf("cache size = %d, want 1", size)
	}

	if !slices.Equal(cached, want) {
		t.Fatalf("cached services = %v, want %v", cached, want)
	}

	hits, misses := s.ServiceCacheStats()
	if hits+misses != callers {
		t.Fatalf("hits+misses = %d, want %d", hits+misses, callers)
	}

	q := countServiceNamesCalls(f)
	if q < 1 || q > callers {
		t.Fatalf("getSupportedServiceNames calls = %d, want 1..%d", q, callers)
	}
}

func TestServiceNamesNilGuards(t *testing.T) {
	var nilSess *Session
	if _, _, err := nilSess.ServiceNames(context.Background(), nil, "writer"); err == nil {
		t.Fatal("(*Session)(nil).ServiceNames succeeded, want error")
	}

	nilSess.InvalidateServiceCache("writer")
	nilSess.resetServiceCache()

	if hits, misses := nilSess.ServiceCacheStats(); hits != 0 || misses != 0 {
		t.Fatalf("nil stats = (%d, %d), want (0, 0)", hits, misses)
	}

	s, _ := newCacheSession(t, serviceReply)
	defer func() { _ = s.Close() }()

	if _, _, err := s.ServiceNames(context.Background(), nil, "writer"); err == nil {
		t.Fatal("ServiceNames(nil doc) succeeded, want error")
	}
}

func TestServiceNamesResetEpochPreventsABAStaleWrite(t *testing.T) {
	inCall := make(chan struct{})
	proceed := make(chan struct{})

	f := newFakeTransport()

	var queries atomic.Int32

	f.handle = func(c fakeCall) (any, []any, error) {
		if c.method == GetSupportedServiceNames {
			if queries.Add(1) == 1 {
				close(inCall)
				<-proceed
				return []any{"stale.Service"}, nil, nil
			}
			return []any{"fresh.Service"}, nil, nil
		}
		return bootstrapHandle(c)
	}

	s := testSession(t, f)
	defer func() { _ = s.Close() }()

	type res struct {
		names []string
		err   error
	}

	ch := make(chan res, 1)

	go func() {
		names, _, err := s.ServiceNames(context.Background(), freshServiceDoc(s), "writer")
		ch <- res{names, err}
	}()

	<-inCall
	s.resetServiceCache()
	close(proceed)

	first := <-ch
	if first.err != nil {
		t.Fatalf("first ServiceNames: %v", first.err)
	}

	if !slices.Equal(first.names, []string{"stale.Service"}) {
		t.Fatalf("first names = %v, want [stale.Service]", first.names)
	}

	// Because epoch incremented during the in-flight query, stale.Service must
	// not have been written back; the next query must miss and observe fresh.Service.
	second, fromCache, err := s.ServiceNames(context.Background(), freshServiceDoc(s), "writer")
	if err != nil {
		t.Fatalf("second ServiceNames: %v", err)
	}

	if fromCache {
		t.Fatal("stale answer from previous epoch polluted cache after reset")
	}

	if !slices.Equal(second, []string{"fresh.Service"}) {
		t.Fatalf("second names = %v, want [fresh.Service]", second)
	}
}

func TestServiceNamesInvalidateEpochPreventsStaleWrite(t *testing.T) {
	inCall := make(chan struct{})
	proceed := make(chan struct{})

	f := newFakeTransport()

	var queries atomic.Int32

	f.handle = func(c fakeCall) (any, []any, error) {
		if c.method == GetSupportedServiceNames {
			if queries.Add(1) == 1 {
				close(inCall)
				<-proceed
				return []any{"stale.Service"}, nil, nil
			}
			return []any{"fresh.Service"}, nil, nil
		}
		return bootstrapHandle(c)
	}

	s := testSession(t, f)
	defer func() { _ = s.Close() }()

	type result struct {
		names []string
		err   error
	}

	ch := make(chan result, 1)

	go func() {
		names, _, err := s.ServiceNames(context.Background(), freshServiceDoc(s), "writer")
		ch <- result{names: names, err: err}
	}()

	<-inCall
	s.InvalidateServiceCache("writer")
	close(proceed)

	first := <-ch
	if first.err != nil {
		t.Fatalf("first ServiceNames: %v", first.err)
	}

	if !slices.Equal(first.names, []string{"stale.Service"}) {
		t.Fatalf("first names = %v, want [stale.Service]", first.names)
	}

	second, fromCache, err := s.ServiceNames(context.Background(), freshServiceDoc(s), "writer")
	if err != nil {
		t.Fatalf("second ServiceNames: %v", err)
	}

	if fromCache {
		t.Fatal("stale answer from before invalidation polluted the cache")
	}

	if !slices.Equal(second, []string{"fresh.Service"}) {
		t.Fatalf("second names = %v, want [fresh.Service]", second)
	}
}

// BenchmarkServiceNamesCache quantifies the C7 connection-scoped service-name
// cache with a scripted peer, so the result is reproducible without a live
// LibreOffice. One authoritative lookup is two UNO calls:
// queryInterface(XServiceInfo) + getSupportedServiceNames.
//
// Scenarios:
//   - bypass: an empty hint (unclassifiable source, or a request with custom
//     MediaDescriptor LoadOptions) — every iteration pays both calls;
//   - hit: one fixed hint, warmed before the timed loop — zero calls.
//
// RTTs model loopback (200us) and an SSH tunnel (1ms); 0 isolates framework
// overhead. "uno-calls/op" is the deterministic proxy: 2 for bypass, 0 for hit.
// The duration figures are the cost of the two calls the cache removes; they
// are not a full Convert measurement.
func BenchmarkServiceNamesCache(b *testing.B) {
	for _, rtt := range []time.Duration{0, 200 * time.Microsecond, time.Millisecond} {
		b.Run(fmt.Sprintf("rtt=%s", rtt), func(b *testing.B) {
			benchServiceNames(b, "bypass", rtt, "")
			benchServiceNames(b, "hit", rtt, "odf:text")
		})
	}
}

// newCacheSession builds a session whose getSupportedServiceNames replies with
// a scripted value. reply is the seam tests use to inject errors or change the
// authoritative answer between calls.
func newCacheSession(t *testing.T, reply func() (any, []any, error)) (*Session, *fakeTransport) {
	t.Helper()

	f := newFakeTransport()
	f.handle = serviceHandle(reply)
	return testSession(t, f), f
}

// freshServiceDoc mirrors the engine: every task gets a new Object, so only the
// connection-scoped cache can dedupe authoritative queries across calls.
func freshServiceDoc(s *Session) *Object {
	return &Object{session: s, oid: "doc-1", iface: XComponent}
}

func serviceReply() (any, []any, error) {
	return []any{cacheWriterService, cacheOfficeService}, nil, nil
}

// countServiceNamesCalls counts authoritative getSupportedServiceNames
// roundtrips recorded by the fake transport.
func countServiceNamesCalls(f *fakeTransport) int {
	n := 0

	for _, c := range f.recorded() {
		if c.method == GetSupportedServiceNames {
			n++
		}
	}
	return n
}

// countServiceInfoQueries counts the queryInterface calls that ask for
// XServiceInfo; bootstrap only asks for XInterface and XComponentContext, so
// every one of these comes from an authoritative service-name lookup.
func countServiceInfoQueries(f *fakeTransport) int {
	n := 0

	for _, c := range f.recorded() {
		if c.method == unotype.MethodQueryInterface && len(c.args) == 1 && c.args[0] == XServiceInfo {
			n++
		}
	}
	return n
}

func assertServiceQueries(t *testing.T, f *fakeTransport, want int, label string) {
	t.Helper()

	if got := countServiceNamesCalls(f); got != want {
		t.Errorf("%s: getSupportedServiceNames calls = %d, want %d", label, got, want)
	}

	if got := countServiceInfoQueries(f); got != want {
		t.Errorf("%s: XServiceInfo queryInterface calls = %d, want %d", label, got, want)
	}
}

func benchServiceNames(b *testing.B, name string, rtt time.Duration, hint string) {
	b.Helper()

	b.Run(name, func(b *testing.B) {
		ctx := context.Background()
		f := newFakeTransport()

		var calls atomic.Int64

		// Delay only the two calls of an authoritative service-name lookup;
		// bootstrap calls are left alone so they do not pollute the result.
		f.handle = func(c fakeCall) (any, []any, error) {
			if isServiceQueryCall(c) {
				if rtt > 0 {
					time.Sleep(rtt)
				}

				calls.Add(1)
			}
			return serviceHandle(serviceReply)(c)
		}

		s, err := NewSessionWithTransport(ctx, f, initialObjectName, discardLogger())
		if err != nil {
			b.Fatalf("NewSessionWithTransport: %v", err)
		}

		b.Cleanup(func() { _ = s.Close() })

		if hint != "" {
			// Prime the connection-scoped cache before the timed loop.
			if _, _, err := s.ServiceNames(ctx, &Object{session: s, oid: "warm", iface: XComponent}, hint); err != nil {
				b.Fatalf("prime cache: %v", err)
			}
		}

		calls.Store(0)

		var iterations int

		b.ReportAllocs()

		for b.Loop() {
			iterations++

			// The engine creates a fresh Object per task; per-object caches
			// were removed, so only the session cache can dedupe these calls.
			doc := &Object{session: s, oid: "doc", iface: XComponent}
			if _, _, err := s.ServiceNames(ctx, doc, hint); err != nil {
				b.Fatalf("ServiceNames: %v", err)
			}
		}

		b.ReportMetric(float64(calls.Load())/float64(iterations), "uno-calls/op")
	})
}

func isServiceQueryCall(c fakeCall) bool {
	return (c.method == unotype.MethodQueryInterface && len(c.args) == 1 && c.args[0] == XServiceInfo) ||
		c.method == GetSupportedServiceNames
}
