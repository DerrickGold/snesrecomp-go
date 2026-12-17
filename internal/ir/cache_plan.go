package ir

import (
	"fmt"
	"slices"
)

// CacheRecord is the total size of packed records anchored at a block PC,
// across all width variants. Only explicitly eligible blocks can be promoted.
type CacheRecord struct {
	PC        uint32 `json:"pc"`
	Bytes     int    `json:"bytes"`
	Candidate bool   `json:"candidate"`
}

// CacheGraph projects the local loops and direct calls in a region inventory.
// Calls include the whole enclosing routine when the source block is unknown.
type CacheGraph struct {
	Loops   [][]uint32
	Calls   map[uint32][]uint32
	Callers map[uint32]int
}

// NativeScale estimates the number of native bytes per packed byte. Budget is
// a separate, global cap in record bytes, compatible with static PC selection.
type CacheLimits struct {
	InstructionBytes int `json:"instruction_bytes"`
	DataBytes        int `json:"data_bytes"`
	LineBytes        int `json:"line_bytes"`
	NativeScale      int `json:"native_scale"`
	Budget           int `json:"record_budget"`
}

type CacheGroup struct {
	PCs              []uint32 `json:"pcs"`
	Loop             bool     `json:"loop"`
	RecordBytes      int      `json:"record_bytes"`
	Callees          int      `json:"direct_callees"`
	InstructionLines int      `json:"estimated_instruction_lines"`
	DataLines        int      `json:"estimated_data_lines"`
	Score            float64  `json:"score"`
	Decision         string   `json:"decision"`
}
type CachePlan struct {
	Limits      CacheLimits  `json:"limits"`
	Selected    []uint32     `json:"selected"`
	RecordBytes int          `json:"record_bytes"`
	Groups      []CacheGroup `json:"groups"`
}

// PlanNativeCache treats candidate blocks sharing a loop as one placement
// decision. Rank saved record traffic and bounded static reuse per fraction
// of the two caches occupied. All estimates are local, never reachability
// proofs. An unselected block uses the normal compact lowering.
func PlanNativeCache(g CacheGraph, records []CacheRecord, l CacheLimits) (CachePlan, error) {
	plan := CachePlan{Limits: l, Selected: []uint32{}}
	if l.LineBytes < 1 || l.LineBytes&(l.LineBytes-1) != 0 || l.InstructionBytes < l.LineBytes || l.DataBytes < l.LineBytes ||
		l.InstructionBytes%l.LineBytes != 0 || l.DataBytes%l.LineBytes != 0 || l.NativeScale < 1 || l.NativeScale > 1024 || l.Budget < 0 {
		return plan, fmt.Errorf("invalid cache geometry, expansion factor or budget")
	}
	sizes := map[uint32]int{}
	parent := map[uint32]uint32{}
	total := 0
	for _, r := range records {
		// Bound even the largest projected native body before rounding.
		if r.PC > 0xffffff || r.Bytes <= 0 || sizes[r.PC] != 0 || r.Bytes > (int(^uint(0)>>1)/l.NativeScale)-total {
			return plan, fmt.Errorf("invalid or duplicate record at %x", r.PC)
		}
		total += r.Bytes
		sizes[r.PC] = r.Bytes
		if r.Candidate {
			parent[r.PC] = r.PC
		}
	}
	if len(parent) == 0 {
		return plan, fmt.Errorf("no candidate records")
	}
	root := func(x uint32) uint32 {
		for x != parent[x] {
			parent[x] = parent[parent[x]]
			x = parent[x]
		}
		return x
	}
	// Merge overlaps across width variants. Non-candidates contribute data
	// traffic but can never pull additional code into the selected set.
	loopData := map[uint32][]uint32{}
	for _, loop := range g.Loops {
		var first uint32
		found := false
		for _, pc := range loop {
			if _, ok := parent[pc]; !ok {
				continue
			}
			if !found {
				first, found = pc, true
				continue
			}
			a, b := root(first), root(pc)
			parent[max(a, b)] = min(a, b)
		}
		if found {
			loopData[first] = append(loopData[first], loop...)
		}
	}
	parts := map[uint32][]uint32{}
	for pc := range parent {
		r := root(pc)
		parts[r] = append(parts[r], pc)
	}
	lines := func(n int) int {
		if n == 0 {
			return 0
		}
		return 1 + (n-1)/l.LineBytes
	}
	iMax, dMax := lines(l.InstructionBytes), lines(l.DataBytes)
	for key, pcs := range parts {
		slices.Sort(pcs)
		group := CacheGroup{PCs: pcs}
		callees := map[uint32]bool{}
		data := map[uint32]bool{}
		reuse := 1
		addCallees := func(pc uint32) {
			for _, q := range g.Calls[pc] {
				if _, candidate := parent[q]; !candidate || root(q) != key {
					callees[q] = true
				}
			}
		}
		for _, pc := range pcs {
			group.RecordBytes += sizes[pc]
			group.InstructionLines += lines(sizes[pc] * l.NativeScale)
			reuse = max(reuse, 1+min(7, g.Callers[pc]))
			if other, ok := loopData[pc]; ok {
				group.Loop = true
				for _, q := range other {
					if _, candidate := parent[q]; !candidate && !data[q] {
						// The packed part of this loop runs in the same cache
						// window. Count its calls without promoting its body.
						addCallees(q)
						data[q] = true
					}
				}
			}
			addCallees(pc)
		}
		if group.Loop {
			reuse *= 4
		}
		// Charge once per distinct external callee, even if several
		// variants call it. Unknown bodies cost at least one line.
		group.Callees = len(callees)
		for q := range callees {
			group.InstructionLines += max(1, lines(sizes[q]*l.NativeScale))
			data[q] = true
		}
		for q := range data {
			group.DataLines += max(1, lines(sizes[q]))
		}
		pressure := float64(group.InstructionLines)/float64(iMax) + float64(group.DataLines)/float64(dMax)
		group.Score = float64(reuse) * float64(group.RecordBytes) / pressure
		plan.Groups = append(plan.Groups, group)
	}
	slices.SortFunc(plan.Groups, func(a, b CacheGroup) int {
		if a.Score > b.Score {
			return -1
		}
		if a.Score < b.Score {
			return 1
		}
		return int(a.PCs[0]) - int(b.PCs[0])
	})
	for i := range plan.Groups {
		p := &plan.Groups[i]
		switch {
		case p.InstructionLines > iMax:
			p.Decision = "instruction_limit"
		case p.DataLines > dMax:
			p.Decision = "data_limit"
		case p.RecordBytes > l.Budget-plan.RecordBytes:
			p.Decision = "record_budget"
		default:
			p.Decision = "native"
			plan.Selected = append(plan.Selected, p.PCs...)
			plan.RecordBytes += p.RecordBytes
		}
	}
	slices.Sort(plan.Selected)
	return plan, nil
}
