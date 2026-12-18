package regen

import (
	"maps"
	"slices"
)

// clockVectors maps each PC to a byte tag, and each expanded vector index
// to its original four-width class. Zero is reserved for missing entries.
type clockVectors struct {
	tags    []uint8
	ids     []int
	buckets []uint8
}

func clockVectorGroup(pc uint32) uint8 {
	return uint8((pc >> 11) ^ (pc >> 15))
}

// packClockVectors uses tags 1..127 as direct indices for common classes.
// For tags 128..255 the index is tag + 128*buckets[clockVectorGroup(pc)].
// A class may appear in multiple buckets, but its full M/X vector (including
// missing widths) stays intact. The caller compares sizes with its ordinary
// representation and can discard this layout even if it fits.
func packClockVectors(pcs []uint32, modes []int) *clockVectors {
	if len(pcs) == 0 || len(pcs) != len(modes) {
		return nil
	}
	var ids []int
	freq := make(map[int]int)
	for i, id := range modes {
		if id <= 0 || pcs[i] > 0xffffff || i > 0 && pcs[i] <= pcs[i-1] {
			return nil
		}
		if freq[id] == 0 {
			if len(ids) == 127+31*128 {
				return nil
			}
			ids = append(ids, id)
		}
		freq[id]++
	}
	// Each PC counts once. Break frequency ties by first PC.
	slices.SortStableFunc(ids, func(a, b int) int { return freq[b] - freq[a] })
	common := append([]int{0}, ids[:min(127, len(ids))]...)
	global := make(map[int]uint8)
	for tag, id := range common {
		global[id] = uint8(tag)
	}
	out := &clockVectors{make([]uint8, len(pcs)), common, make([]uint8, 256)}
	var groups [256]map[int]bool
	for i, id := range modes {
		if tag := global[id]; tag != 0 {
			out.tags[i] = tag
			continue
		}
		g := clockVectorGroup(pcs[i])
		if groups[g] == nil {
			groups[g] = make(map[int]bool)
		}
		groups[g][id] = true
		if len(groups[g]) > 128 {
			return nil
		}
	}
	if len(ids) <= 127 {
		return out
	}

	// Keep each group together. Place the largest distinct tails first,
	// breaking ties by group number. Start at the capacity lower bound.
	var order []int
	for g, group := range groups {
		if len(group) != 0 {
			order = append(order, g)
		}
	}
	slices.SortStableFunc(order, func(a, b int) int { return len(groups[b]) - len(groups[a]) })
	for n := len(ids) / 128; n <= min(31, len(order)); n++ {
		local := make([]map[int]uint8, n)
		for i := range local {
			local[i] = make(map[int]uint8)
		}
		if !placeClockGroups(groups[:], order, out.buckets, local) {
			continue
		}
		out.ids = make([]int, (n+1)*128)
		copy(out.ids, common)
		for b, bucket := range local {
			for j, id := range slices.Sorted(maps.Keys(bucket)) {
				bucket[id] = uint8(128 + j)
				out.ids[128*b+128+j] = id
			}
		}
		for i, id := range modes {
			if out.tags[i] == 0 {
				out.tags[i] = local[out.buckets[clockVectorGroup(pcs[i])]][id]
			}
		}
		return out
	}
	return nil
}

// Choose the smallest resulting union, preferring the lower bucket on ties.
// This bounded greedy search can decline a layout that an exact solver could fit.
func placeClockGroups(groups []map[int]bool, order []int, buckets []uint8, local []map[int]uint8) bool {
	for _, g := range order {
		group := groups[g]
		best, size := -1, 129
		for b, bucket := range local {
			n := len(bucket)
			if n >= size {
				continue
			}
			for id := range group {
				if _, ok := bucket[id]; !ok {
					n++
					if n >= size {
						break
					}
				}
			}
			if n < size {
				best, size = b, n
				if n == len(group) {
					break
				}
			}
		}
		if best == -1 {
			return false
		}
		buckets[g] = uint8(best)
		for id := range group {
			local[best][id] = 0
		}
	}
	return true
}
