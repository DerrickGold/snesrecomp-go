package regen

import "slices"

// Every continuation of a valid vector token is the end of a non-stopping
// decoded row in the same bank. Build an exact index on that closed set,
// never on arbitrary incoming PCs. Missing targets occupy a slot too, with
// zero as their tag, so no alias can turn a miss into a successful lookup.
//
// Split addresses into low-ten-bit groups. The folded hash within a group
// is displaced by a single byte, placing the largest groups first. Different
// PCs may share a slot only when the stored tag is identical (each PC still
// selects its own vector bucket). On conflict keep the ordinary PC lookup.
func clockContinuations(rows []clockBlock, tags map[uint32]uint8) (offsets, next []int) {
	var groups [1024]map[int]uint8
	var order []int
	for _, r := range rows {
		q := r.End
		if r.Stop || q>>16 != r.PC>>16 {
			continue
		}
		g, h := int(q&1023), int((q^(q>>8))&4095)
		if groups[g] == nil {
			groups[g] = make(map[int]uint8)
			order = append(order, g)
		}
		if tag, ok := groups[g][h]; ok && tag != tags[q] {
			return nil, nil
		}
		groups[g][h] = tags[q]
	}
	if len(order) == 0 {
		return nil, nil
	}
	slices.SortFunc(order, func(a, b int) int {
		if d := len(groups[b]) - len(groups[a]); d != 0 {
			return d
		}
		return a - b
	})
	offsets, next = make([]int, len(groups)), make([]int, 4096)
	var used [4096]bool
place:
	for _, g := range order {
	try:
		for d := 0; d < 256; d++ {
			for h, tag := range groups[g] {
				if used[h^d] && next[h^d] != int(tag) {
					continue try
				}
			}
			offsets[g] = d
			for h, tag := range groups[g] {
				next[h^d], used[h^d] = int(tag), true
			}
			continue place
		}
		return nil, nil
	}
	return offsets, next
}
