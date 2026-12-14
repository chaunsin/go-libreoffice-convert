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
)

// maxServiceCacheEntries bounds the connection-scoped service cache. LibreOffice
// exposes only a handful of document classes, so 16 is far above any realistic
// hint count; the cap exists solely to keep a misbehaving caller from growing
// the map without bound.
const maxServiceCacheEntries = 16

// serviceCache is the connection-scoped XServiceInfo cache owned by a Session.
// It is keyed by a coarse content-class hint supplied by the caller. The zero
// value is ready to use: names is created lazily on the first store, so
// hand-built Session literals in tests need no special setup.
type serviceCache struct {
	mu    sync.RWMutex
	epoch uint64
	names map[string][]string // hint → first authoritative service-name list

	hits   atomic.Uint64
	misses atomic.Uint64
}

// ServiceNames returns the remote object's XServiceInfo service names, using
// the connection-scoped cache when hint is non-empty.
//
// LibreOffice's service-name lists are class-static in the core: every document
// of a given class reports the same 3–4 strings (a Writer text document, for
// example, always reports com.sun.star.text.TextDocument and
// com.sun.star.document.OfficeDocument). A document's class never changes over
// its lifetime, so the first authoritative answer for a class stays valid for
// every later document of that class on the same connection. Caching by class
// on the long-lived connection is therefore semantically safe, even though the
// engine creates a fresh Object for each task.
//
// The hint is ONLY a cache key. It is never used to select filters or to infer
// service names; the authoritative source is always the remote object's
// getSupportedServiceNames. An empty hint disables caching entirely.
//
// On a cache hit the authoritative query is skipped. On a miss the result is
// stored under hint for later callers. Returned slices are copies, so a caller
// cannot mutate cached state. Errors from the authoritative query are never
// swallowed or cached: a later call with a fresh context can retry.
func (s *Session) ServiceNames(ctx context.Context, doc *Object, hint string) ([]string, bool, error) {
	if s == nil {
		return nil, false, errors.New("uno: nil session")
	}

	if doc == nil {
		return nil, false, errors.New("uno: nil document")
	}

	var readEpoch uint64

	if hint != "" {
		s.serviceCache.mu.RLock()
		readEpoch = s.serviceCache.epoch
		cached, ok := s.serviceCache.names[hint]
		s.serviceCache.mu.RUnlock()

		if ok {
			s.serviceCache.hits.Add(1)
			return slices.Clone(cached), true, nil
		}
	}

	names, err := doc.SupportedServiceNames(ctx)
	if err != nil {
		return nil, false, fmt.Errorf("uno: service names: %w", err)
	}

	if hint != "" {
		// Only cacheable calls count as misses. An empty hint bypasses the
		// cache by design, so counting it here would misreport the hit rate.
		s.serviceCache.misses.Add(1)

		s.serviceCache.mu.Lock()
		if s.serviceCache.epoch == readEpoch {
			if s.serviceCache.names == nil {
				s.serviceCache.names = make(map[string][]string)
			}
			// First authoritative answer for a hint wins; concurrent callers that
			// missed together cannot overwrite it. The cap keeps unrelated hints
			// from growing the map without bound.
			if _, exists := s.serviceCache.names[hint]; !exists && len(s.serviceCache.names) < maxServiceCacheEntries {
				s.serviceCache.names[hint] = slices.Clone(names)
			}
		}
		s.serviceCache.mu.Unlock()
	}

	return names, false, nil
}

// InvalidateServiceCache drops the cached service-name list for hint. Later
// ServiceNames calls with that hint issue a fresh authoritative query. hint is
// the same coarse class key used with ServiceNames; an empty hint is a no-op
// because empty hints are never cached.
func (s *Session) InvalidateServiceCache(hint string) {
	if s == nil || hint == "" {
		return
	}

	s.serviceCache.mu.Lock()
	// Advance the epoch so an authoritative query that started before this
	// invalidation cannot write its stale result back into the cache.
	s.serviceCache.epoch++
	delete(s.serviceCache.names, hint)
	s.serviceCache.mu.Unlock()
}

// ServiceCacheStats reports cumulative hit and miss counts for this session's
// connection-scoped service cache. Only calls with a non-empty (cacheable)
// hint are counted; empty-hint bypasses are excluded. It is intended for
// diagnostics and tests.
//
//nolint:nonamedreturns // named results document the hit/miss order in the contract.
func (s *Session) ServiceCacheStats() (hits, misses uint64) {
	if s == nil {
		return 0, 0
	}
	return s.serviceCache.hits.Load(), s.serviceCache.misses.Load()
}

// resetServiceCache clears every cached service-name list. It runs when the
// capability epoch changes (DiscoverCapabilities) and on Close, so no stale
// class-to-services mapping survives either event.
func (s *Session) resetServiceCache() {
	if s == nil {
		return
	}

	s.serviceCache.mu.Lock()
	s.serviceCache.epoch++
	clear(s.serviceCache.names)
	s.serviceCache.mu.Unlock()
}
