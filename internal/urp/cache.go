// Copyright (c) 2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package urp

// Cache constants from binaryurp/source/cache.hxx:35.
const (
	cacheSize   = 256
	cacheIgnore = 0xFFFF
	invalidSlot = -1
)

// lruCache is the writer-side cache (binaryurp/source/cache.hxx:39-91).
//
// A hit moves the entry to the front and reuses its index. A miss takes index
// len(entries); when the cache is full the least recently used entry is evicted
// and its index is reused. Indices are therefore stable for cached entries and
// must be reproduced exactly, because the peer resolves them positionally.
//
// Entries are stored in a pre-allocated slot slice with int16 intrusive links so
// steady-state lookups and transactional undo recording perform zero heap
// allocations.
type lruCache[K comparable] struct {
	size    int
	entries map[K]int16
	nodes   []lruNode[K]
	head    int16
	tail    int16
}

type lruNode[K comparable] struct {
	key  K
	prev int16
	next int16
}

type undoKind uint8

const (
	undoMoveToFront undoKind = iota
	undoInsert
	undoEvict
)

// cacheUndo records one mutation on an lruCache so a failed message encoding
// can restore the exact pre-message state in O(1) per operation without cloning
// the entire cache.
type cacheUndo[K comparable] struct {
	target  *lruCache[K]
	kind    undoKind
	slot    int16
	oldKey  K
	oldPrev int16
	oldNext int16
}

func newLRUCache[K comparable](size int) *lruCache[K] {
	if size < 0 {
		size = 0
	}

	return &lruCache[K]{
		size:    size,
		entries: make(map[K]int16, size),
		nodes:   make([]lruNode[K], 0, size),
		head:    invalidSlot,
		tail:    invalidSlot,
	}
}

func (c *lruCache[K]) add(key K) (uint16, bool) {
	return c.addUndo(key, nil)
}

func (c *lruCache[K]) addUndo(key K, log *[]cacheUndo[K]) (uint16, bool) {
	if c.size == 0 {
		return cacheIgnore, false
	}

	if slot, ok := c.entries[key]; ok {
		if slot != c.head {
			if log != nil {
				*log = append(*log, cacheUndo[K]{
					target:  c,
					kind:    undoMoveToFront,
					slot:    slot,
					oldPrev: c.nodes[slot].prev,
					oldNext: c.nodes[slot].next,
				})
			}

			c.detach(slot)
			c.pushFront(slot)
		}
		return uint16(slot), true
	}

	if len(c.nodes) < c.size {
		slot := int16(len(c.nodes))
		c.nodes = append(c.nodes, lruNode[K]{key: key})
		c.pushFront(slot)
		c.entries[key] = slot

		if log != nil {
			*log = append(*log, cacheUndo[K]{
				target: c,
				kind:   undoInsert,
				slot:   slot,
			})
		}
		return uint16(slot), false
	}

	slot := c.tail
	oldKey := c.nodes[slot].key
	oldPrev := c.nodes[slot].prev

	delete(c.entries, oldKey)
	c.detach(slot)
	c.nodes[slot].key = key
	c.pushFront(slot)
	c.entries[key] = slot

	if log != nil {
		*log = append(*log, cacheUndo[K]{
			target:  c,
			kind:    undoEvict,
			slot:    slot,
			oldKey:  oldKey,
			oldPrev: oldPrev,
		})
	}
	return uint16(slot), false
}

func (c *lruCache[K]) applyUndo(u cacheUndo[K]) {
	switch u.kind {
	case undoMoveToFront:
		c.detach(u.slot)
		c.insertBetween(u.slot, u.oldPrev, u.oldNext)
	case undoInsert:
		delete(c.entries, c.nodes[u.slot].key)
		c.detach(u.slot)

		var zero K

		c.nodes[u.slot] = lruNode[K]{key: zero}
		c.nodes = c.nodes[:u.slot]
	case undoEvict:
		delete(c.entries, c.nodes[u.slot].key)
		c.detach(u.slot)
		c.nodes[u.slot].key = u.oldKey
		c.entries[u.oldKey] = u.slot
		c.insertBetween(u.slot, u.oldPrev, invalidSlot)
	}
}

func (c *lruCache[K]) detach(slot int16) {
	p := c.nodes[slot].prev
	n := c.nodes[slot].next

	if p != invalidSlot {
		c.nodes[p].next = n
	} else {
		c.head = n
	}

	if n != invalidSlot {
		c.nodes[n].prev = p
	} else {
		c.tail = p
	}
}

func (c *lruCache[K]) pushFront(slot int16) {
	c.nodes[slot].prev = invalidSlot
	c.nodes[slot].next = c.head

	if c.head != invalidSlot {
		c.nodes[c.head].prev = slot
	} else {
		c.tail = slot
	}

	c.head = slot
}

func (c *lruCache[K]) insertBetween(slot, prev, next int16) {
	c.nodes[slot].prev = prev
	c.nodes[slot].next = next

	if prev != invalidSlot {
		c.nodes[prev].next = slot
	} else {
		c.head = slot
	}

	if next != invalidSlot {
		c.nodes[next].prev = slot
	} else {
		c.tail = slot
	}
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
