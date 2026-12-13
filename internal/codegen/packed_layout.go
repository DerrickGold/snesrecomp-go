package codegen

import "sort"

// compactHandlerOrder changes only the physical order of generated labels.
// The frequency-ranked keys still determine short IDs, tables and records.
// Count transitions within one straight-line run. A call or control-flow
// boundary ends the evidence for adjacency.
func compactHandlerOrder(keys, names []string, runs map[string]compactRun) []string {
	index := make(map[string]int, len(keys))
	links := make([]map[int]int, len(keys))
	for i, key := range keys {
		index[key] = i
		links[i] = make(map[int]int)
	}
	for _, name := range names {
		ops := runs[name].ops
		for i := 1; i < len(ops); i++ {
			a, b := index[ops[i-1].key], index[ops[i].key]
			if a != b {
				links[a][b]++
				links[b][a]++
			}
		}
	}

	// Walk the strongest unused neighbor within each frequency band. A
	// bounded band prevents a single chain from scattering the common cases.
	// Use the original rank as a stable tie-breaker and restart point.
	const band = 64
	seen := make([]bool, len(keys))
	order := make([]string, 0, len(keys))
	for start := 0; start < len(keys); start += band {
		end := min(start+band, len(keys))
		for seed := start; seed < end; seed++ {
			if seen[seed] {
				continue
			}
			for at := seed; at != -1; {
				seen[at] = true
				order = append(order, keys[at])
				next, best := -1, 0
				for other, count := range links[at] {
					if other < start || other >= end || seen[other] {
						continue
					}
					if count > best || (count == best && other < next) {
						next, best = other, count
					}
				}
				at = next
			}
		}
	}
	return order
}

// compactPoolByPC moves whole maximal records in an already shared pool.
// Grouping by the lowest known guest PC keeps neighboring code's operand
// streams close. All aliases of a suffix stay inside the original owner,
// including suffixes that start at an operand byte.
func compactPoolByPC(records map[string]string, runs map[string]compactRun, data []byte, offsets map[string]int, lineBytes int) []byte {
	type root struct {
		start, end int
		pc         uint32
		aliases    []string
	}
	ordered := make([]string, 0, len(offsets))
	for record := range offsets {
		ordered = append(ordered, record)
	}
	sort.Slice(ordered, func(i, j int) bool { return offsets[ordered[i]] < offsets[ordered[j]] })
	const unanchored = ^uint32(0)
	roots := make([]root, 0, len(ordered))
	owner := make(map[string]int, len(ordered))
	// A suffix has the same end offset as its owner. Each owner's
	// records form one contiguous interval in the original pool.
	for i := 0; i < len(ordered); {
		start := offsets[ordered[i]]
		end := start + len(ordered[i])
		owner[ordered[i]] = len(roots)
		j := i + 1
		for j < len(ordered) && offsets[ordered[j]] < end {
			owner[ordered[j]] = len(roots)
			j++
		}
		roots = append(roots, root{start: start, end: end, pc: unanchored, aliases: ordered[i:j]})
		i = j
	}
	for name, record := range records {
		if pc := runs[name].pc; pc != nil {
			i := owner[record]
			roots[i].pc = min(roots[i].pc, *pc&0xffffff)
		}
	}
	sort.Slice(roots, func(i, j int) bool {
		if roots[i].pc != roots[j].pc {
			return roots[i].pc < roots[j].pc
		}
		return roots[i].start < roots[j].start
	})
	result := make([]byte, 0, len(data))
	for i := range roots {
		// Preserve PC order until a record would spill into another line.
		// Fill that gap with a nearby owner, keeping all its suffixes.
		// A bounded lookahead and stable ties keep neighbors close.
		if lineBytes > 0 {
			room := lineBytes - len(result)%lineBytes
			if room < lineBytes && roots[i].end-roots[i].start > room {
				best, length := i, 0
				for j := i + 1; j < min(i+16, len(roots)); j++ {
					n := roots[j].end - roots[j].start
					if n <= room && n > length {
						best, length = j, n
						if n == room {
							break
						}
					}
				}
				if best != i {
					next := roots[best]
					copy(roots[i+1:best+1], roots[i:best])
					roots[i] = next
				}
			}
		}
		r := roots[i]
		delta := len(result) - r.start
		for _, record := range r.aliases {
			offsets[record] += delta
		}
		result = append(result, data[r.start:r.end]...)
	}
	return result
}
