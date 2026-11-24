// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package urp

import "container/list"

// Cache constants from binaryurp/source/cache.hxx:35.
const (
	cacheSize   = 256
	cacheIgnore = 0xFFFF
)

// lruCache is the writer-side cache (binaryurp/source/cache.hxx:39-91).
//
// A hit moves the entry to the front and reuses its index. A miss takes index
// len(entries); when the cache is full the least recently used entry is evicted
// and its index is reused. Indices are therefore stable for cached entries and
// must be reproduced exactly, because the peer resolves them positionally.
type lruCache[K comparable] struct {
	size    int
	entries map[K]*list.Element
	order   *list.List // front = most recently used
}

type lruEntry[K comparable] struct {
	key K
	idx uint16
}

func newLRUCache[K comparable](size int) *lruCache[K] {
	return &lruCache[K]{size: size, entries: make(map[K]*list.Element), order: list.New()}
}

func (c *lruCache[K]) add(key K) (uint16, bool) {
	if e, ok := c.entries[key]; ok {
		c.order.MoveToFront(e)
		return e.Value.(*lruEntry[K]).idx, true //nolint:errcheck,forcetypeassert // the list only ever holds *lruEntry[K]
	}

	idx := uint16(len(c.entries))
	if len(c.entries) >= c.size {
		back := c.order.Back()
		evicted := back.Value.(*lruEntry[K]) //nolint:errcheck,forcetypeassert // the list only ever holds *lruEntry[K]
		idx = evicted.idx

		c.order.Remove(back)
		delete(c.entries, evicted.key)
	}

	e := c.order.PushFront(&lruEntry[K]{key: key, idx: idx})
	c.entries[key] = e
	return idx, false
}

// clone copies the cache so a message whose encoding fails can roll back to
// the exact pre-message state: the peer resolves indices positionally, so
// state advanced by a message that was never sent would desynchronize it.
func (c *lruCache[K]) clone() *lruCache[K] {
	n := newLRUCache[K](c.size)
	for e := c.order.Front(); e != nil; e = e.Next() {
		ent := e.Value.(*lruEntry[K]) //nolint:errcheck,forcetypeassert // the list only ever holds *lruEntry[K]
		n.entries[ent.key] = n.order.PushBack(&lruEntry[K]{key: ent.key, idx: ent.idx})
	}
	return n
}

// indexCache is the reader-side cache: a fixed array addressed by the index the
// peer sent (binaryurp/source/readerstate.hxx:38-40). The reader never evicts.
type indexCache[V any] struct {
	entries [cacheSize]V
}

func (c *indexCache[V]) set(idx uint16, v V) {
	if int(idx) >= len(c.entries) {
		return
	}

	c.entries[idx] = v
}

func (c *indexCache[V]) get(idx uint16) V {
	if int(idx) >= len(c.entries) {
		var zero V
		return zero
	}
	return c.entries[idx]
}
