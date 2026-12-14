// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package urp

import (
	"bytes"
	"fmt"
	"slices"
	"testing"

	"github.com/chaunsin/go-libreoffice-convert/internal/unotype"
)

// TestLRUNothingLost ports binaryurp/qa/test-cache.cxx (core commit
// 34554daa75201720d66f503661ab6a6ea558eb73): for every sequence of up to seven
// keys drawn from four values, a size-4 cache must still hand out the indices
// 0..3 exactly once to four fresh keys.
func TestLRUNothingLost(t *testing.T) {
	var a [8]int
	for i := range a {
		for j := range i {
			a[j] = 0
		}

		for {
			c := newLRUCache[int](4)
			for k := range i {
				c.add(a[k])
			}

			sum := 0

			for _, key := range []int{-1, -2, -3, -4} {
				idx, found := c.add(key)
				if found {
					t.Fatalf("key %d reported as cached", key)
				}

				sum += int(idx)
			}

			if sum != 6 {
				t.Fatalf("prefix %v: index sum %d, want 6", a[:i], sum)
			}

			j := i
			for j != 0 && a[j-1] == 3 {
				j--
			}

			if j == 0 {
				break
			}

			a[j-1]++
			for k := j; k < i; k++ {
				a[k] = 0
			}
		}
	}
}

func TestLRUHitReusesIndex(t *testing.T) {
	c := newLRUCache[string](cacheSize)

	first, found := c.add("a")
	if found || first != 0 {
		t.Fatalf("first add = (%d, %v), want (0, false)", first, found)
	}

	if idx, found := c.add("b"); found || idx != 1 {
		t.Fatalf("second add = (%d, %v), want (1, false)", idx, found)
	}

	if idx, found := c.add("a"); !found || idx != 0 {
		t.Fatalf("hit = (%d, %v), want (0, true)", idx, found)
	}
}

func TestLRUEvictsLeastRecentlyUsed(t *testing.T) {
	c := newLRUCache[int](2)
	c.add(1)
	c.add(2)
	c.add(1) // 2 becomes the least recently used

	idx, found := c.add(3)
	if found || idx != 1 {
		t.Fatalf("evicting add = (%d, %v), want (1, false)", idx, found)
	}

	if _, found := c.add(2); found {
		t.Fatal("evicted key 2 still cached")
	}
	// Re-adding 2 evicted 1, which was now the least recently used.
	if idx, found := c.add(3); !found || idx != 1 {
		t.Fatalf("surviving key = (%d, %v), want (1, true)", idx, found)
	}
}

func TestIndexCache(t *testing.T) {
	var c indexCache[string]
	if got := c.get(7); got != "" {
		t.Fatalf("unset slot = %q, want empty", got)
	}

	c.set(7, "oid")

	if got := c.get(7); got != "oid" {
		t.Fatalf("slot 7 = %q, want oid", got)
	}

	c.set(cacheSize-1, "last")

	if got := c.get(cacheSize - 1); got != "last" {
		t.Fatalf("last slot = %q, want last", got)
	}
}

func TestIndexCacheBounds(t *testing.T) {
	var c indexCache[string]
	// Setting and getting out of range indices should not panic
	c.set(cacheIgnore, "ignored")
	c.set(cacheSize, "outOfRange")
	c.set(cacheSize+10, "outOfRange2")

	if got := c.get(cacheIgnore); got != "" {
		t.Fatalf("get(cacheIgnore) = %q, want empty", got)
	}

	if got := c.get(cacheSize); got != "" {
		t.Fatalf("get(cacheSize) = %q, want empty", got)
	}

	if got := c.get(cacheSize + 10); got != "" {
		t.Fatalf("get(cacheSize+10) = %q, want empty", got)
	}
}

// M4: a message whose encoding fails must leave the writer caches exactly as
// they were, because the peer never sees it and resolves indices positionally.

func TestFailedRequestDoesNotPolluteCaches(t *testing.T) {
	cases := []struct {
		name  string
		bad   *Request
		third *Request
	}{
		{
			name: "tid",
			bad: &Request{
				TID: "tid-2", OID: "oid-1", Iface: unotype.TypeXInterface,
				Method: badArgMethod(), Args: []any{"not a long"},
			},
			third: queryRequest("tid-2"),
		},
		{
			name: "oid",
			bad: &Request{
				TID: "tid-1", OID: "oid-2", Iface: unotype.TypeXInterface,
				Method: badArgMethod(), Args: []any{"not a long"},
			},
			third: &Request{
				TID: "tid-1", OID: "oid-2", Iface: unotype.TypeXInterface,
				Method: unotype.MethodQueryInterface, Args: []any{unotype.TypeXInterface},
			},
		},
		{
			name: "type",
			bad: &Request{
				TID: "tid-1", OID: "oid-1", Iface: TypeXCurrentContext,
				Method: badArgMethod(), Args: []any{"not a long"},
			},
			third: &Request{
				TID: "tid-1", OID: "oid-1", Iface: TypeXCurrentContext,
				Method: unotype.MethodQueryInterface, Args: []any{unotype.TypeXInterface},
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := newWriter()
			first := writeRequestBytes(t, w, queryRequest("tid-1"))

			w.enc.buf = w.enc.buf[:0]
			if err := w.writeRequest(tc.bad); err == nil {
				t.Fatal("bad request accepted, want error")
			}

			third := writeRequestBytes(t, w, tc.third)

			// A peer that only ever received the two successful messages must
			// decode both; a polluted cache would emit a bare index the peer
			// never learned.
			r := newReader(testRegistry())

			r.startBlock(first)

			if _, err := r.readMessage(nil, false); err != nil {
				t.Fatalf("first request: %v", err)
			}

			r.startBlock(third)

			if _, err := r.readMessage(nil, false); err != nil {
				t.Fatalf("request after a failed encode: %v", err)
			}
		})
	}
}

func TestFailedReplyDoesNotPolluteTIDCache(t *testing.T) {
	w := newWriter()
	first := writeReplyBytes(t, w, &Reply{TID: "tid-1", Method: MethodRequestChange, Return: int32(1)})

	w.enc.buf = w.enc.buf[:0]
	if err := w.writeReply(&Reply{TID: "tid-2", Method: MethodRequestChange, Return: "not a long"}); err == nil {
		t.Fatal("bad reply accepted, want error")
	}

	third := writeReplyBytes(t, w, &Reply{TID: "tid-2", Method: MethodRequestChange, Return: int32(2)})

	r := newReader(testRegistry())
	pending := map[string]*Request{
		"tid-1": {TID: "tid-1", Method: MethodRequestChange},
		"tid-2": {TID: "tid-2", Method: MethodRequestChange},
	}

	r.startBlock(first)

	if _, err := r.readMessage(pending, false); err != nil {
		t.Fatalf("first reply: %v", err)
	}

	r.startBlock(third)

	if _, err := r.readMessage(pending, false); err != nil {
		t.Fatalf("reply after a failed encode: %v", err)
	}
}

func TestFailedRequestRollsBackEviction(t *testing.T) {
	w := newWriter()
	for i := range cacheSize {
		writeRequestBytes(t, w, &Request{
			TID: fmt.Sprintf("tid-%d", i), OID: "oid-1", Iface: unotype.TypeXInterface,
			Method: unotype.MethodQueryInterface, Args: []any{unotype.TypeXInterface},
		})
	}

	w.enc.buf = w.enc.buf[:0]

	bad := &Request{
		TID: "tid-new", OID: "oid-1", Iface: unotype.TypeXInterface,
		Method: badArgMethod(), Args: []any{"not a long"},
	}
	if err := w.writeRequest(bad); err == nil {
		t.Fatal("bad request accepted, want error")
	}

	if want := fmt.Sprintf("tid-%d", cacheSize-1); w.lastTID != want {
		t.Fatalf("lastTID = %q after a failed encode, want %q", w.lastTID, want)
	}

	buf := writeRequestBytes(t, w, &Request{
		TID: "tid-new", OID: "oid-1", Iface: unotype.TypeXInterface,
		Method: unotype.MethodQueryInterface, Args: []any{unotype.TypeXInterface},
	})
	// Without rollback the failed encode leaves tid-new cached, so this
	// request would reference an index the peer associates with tid-0.
	if buf[0]&flagNewTID == 0 || !bytes.Contains(buf, []byte("tid-new")) {
		t.Fatalf("TID referenced by bare index after a failed encode: %v", buf)
	}
}

func TestWriterRollbackAfterMultiCacheEvictionAndHit(t *testing.T) {
	w := newWriter()
	reg := testRegistry()

	// Fill TID and OID caches completely, and add a custom type to types cache.
	for i := range cacheSize {
		writeRequestBytes(t, w, &Request{
			TID:    fmt.Sprintf("tid-%d", i),
			OID:    fmt.Sprintf("oid-%d", i),
			Iface:  unotype.TypeXInterface,
			Method: unotype.MethodQueryInterface,
			Args:   []any{unotype.TypeXInterface},
		})
	}

	// Cause a hit (moves tid-0/oid-0 to MRU), an eviction (tid-evict/oid-evict
	// evicts tid-1/oid-1), and a new type insertion (TypeXCurrentContext), then
	// fail argument encoding with any<any>.
	bad := &Request{
		TID:    "tid-evict",
		OID:    "oid-evict",
		Iface:  TypeXCurrentContext,
		Method: unotype.MethodQueryInterface,
		Args:   []any{unotype.TypeXInterface},
	}
	// First succeed with a type hit+move on a different method that takes Any.
	anyMethod := &unotype.Method{
		Name:       "takeTwo",
		FunctionID: 3,
		In:         []*unotype.Type{unotype.TypeXInterface, unotype.TypeAny},
		Return:     unotype.TypeVoid,
	}
	bad.Method = anyMethod
	bad.Args = []any{
		unotype.Interface{OID: "oid-0", Type: unotype.TypeXInterface}, // hit on oid-0
		unotype.Any{Type: unotype.TypeAny, Value: int32(1)},           // fails!
	}

	if err := w.writeRequest(bad); err == nil {
		t.Fatal("writeRequest with any<any> accepted, want error")
	}

	// Verify both tid-1 and oid-1 are still cached at their original slots by
	// issuing a valid request with them and decoding via a clean reader.
	r := newReader(reg)

	for i := range cacheSize {
		buf := writeRequestBytes(t, newWriter(), &Request{
			TID:    fmt.Sprintf("tid-%d", i),
			OID:    fmt.Sprintf("oid-%d", i),
			Iface:  unotype.TypeXInterface,
			Method: unotype.MethodQueryInterface,
			Args:   []any{unotype.TypeXInterface},
		})
		r.startBlock(buf)

		if _, err := r.readMessage(nil, false); err != nil {
			t.Fatalf("seed reader %d: %v", i, err)
		}
	}

	// Now send a request referencing tid-1 and oid-1 on w; because the failed
	// request rolled back the eviction of tid-1/oid-1, w emits cached indices
	// that r already knows, and TypeXCurrentContext must still be sent as new.
	follow := writeRequestBytes(t, w, &Request{
		TID:    "tid-1",
		OID:    "oid-1",
		Iface:  TypeXCurrentContext,
		Method: unotype.MethodQueryInterface,
		Args:   []any{unotype.TypeXInterface},
	})

	if follow[0]&flagNewType == 0 || !bytes.Contains(follow, []byte(TypeXCurrentContext.Name)) {
		t.Fatalf("TypeXCurrentContext remained cached after failed encode")
	}

	// tid-1/oid-1 must be cached hits (zero length byte + index, not full string).
	if bytes.Contains(follow, []byte("tid-1")) || bytes.Contains(follow, []byte("oid-1")) {
		t.Fatalf("tid-1 or oid-1 was evicted despite failed encode rollback: %v", follow)
	}
}

func BenchmarkWriterWriteRequest(b *testing.B) {
	w := newWriter()

	req := &Request{
		TID:    "tid-1",
		OID:    "oid-1",
		Iface:  unotype.TypeXInterface,
		Method: unotype.MethodQueryInterface,
		Args:   []any{unotype.TypeXInterface},
	}
	if err := w.writeRequest(req); err != nil {
		b.Fatal(err)
	}

	b.ReportAllocs()

	for b.Loop() {
		if err := w.writeRequest(req); err != nil {
			b.Fatal(err)
		}
	}
}

func badArgMethod() *unotype.Method {
	return &unotype.Method{Name: "bad", FunctionID: 3, In: []*unotype.Type{unotype.TypeLong}, Return: unotype.TypeVoid}
}

func writeReplyBytes(t *testing.T, w *writer, r *Reply) []byte {
	t.Helper()

	w.enc.buf = w.enc.buf[:0]
	if err := w.writeReply(r); err != nil {
		t.Fatalf("writeReply: %v", err)
	}

	return slices.Clone(w.enc.buf)
}
