// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package uno

import (
	"context"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chaunsin/go-libreoffice-convert/internal/unotype"
)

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

		s, err := newSession(ctx, f, initialObjectName, discardLogger())
		if err != nil {
			b.Fatalf("newSession: %v", err)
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
