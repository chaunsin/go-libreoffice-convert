// Copyright (c) 2024-2026 chaunsin
// SPDX-License-Identifier: Apache-2.0

package urp

import "testing"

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
