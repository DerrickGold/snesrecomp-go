package ir

import (
	"sort"

	"github.com/DerrickGold/snesrecomp-go/internal/graph"
)

// Selection limits bound duplication of the ordinary clocked fallback.
// Small, branch-heavy cycles can amortize a region guard as well.
const (
	ClockRegionMinNodes        = 8
	ClockRegionMinBranches     = 4
	ClockRegionMaxNodes        = 96
	ClockRegionMaxInstructions = 512
)

// ClockRegion names a cyclic set of original, individually clocked blocks.
// Nodes[0] is the preferred entry. Other entries, side exits, and the
// original block clocks must remain available to the backend.
type ClockRegion struct {
	Nodes []int
}

// ClockBody validates a block for lowering with a per-block address guard.
// The returned instructions exclude the transfer and retain their original
// operands. The caller must still guard decimal mode, memory mapping, observers,
// and clock boundaries before executing the first operation of a block.
func ClockBody(b FlowBlock) (body [][]Op, branch *CondBranch, ok bool) {
	e := b.Exit
	n := len(b.Instructions)
	if n == 0 || b.M > 1 || b.X > 1 || e.Opaque || e.Indexed != nil ||
		e.Frame != NoFrame || e.Call != nil || e.Return != nil {
		return nil, nil, false
	}
	last := b.Instructions[n-1]
	switch len(e.Edges) {
	case 1:
		switch e.Edges[0].Kind {
		case FlowJump:
			if len(last) != 1 {
				return nil, nil, false
			}
			if _, jump := last[0].(Goto); !jump {
				return nil, nil, false
			}
			n--
		case FlowNext:
		default:
			return nil, nil, false
		}
	case 2:
		if len(last) != 1 || e.Edges[0].Kind != FlowNext || e.Edges[1].Kind != FlowTaken {
			return nil, nil, false
		}
		br, cond := last[0].(CondBranch)
		if _, valid := RegionFlagUse(br); !cond || !valid {
			return nil, nil, false
		}
		branch = &br
		n--
	default:
		return nil, nil, false
	}

	end, _, valid := clockBounds(b.Instructions[:n], b.M, b.X)
	if !valid {
		return nil, nil, false
	}
	for _, edge := range e.Edges {
		if edge.Target < 0 || edge.M != end || edge.X != b.X {
			return nil, nil, false
		}
	}
	return b.Instructions[:n:n], branch, true
}

// ClockDirectBounds returns the exclusive direct-page ends to check before a
// block executes. For each nonzero end check D + entry register + end <= 0x2000
// in unsigned arithmetic. The empty register means zero. Use the full incoming
// A even when M=1, since a subsequent transfer may use both bytes. The emitted
// access itself still uses the live index, never the conservative upper bound.
func ClockDirectBounds(body [][]Op, m, x uint8) (map[Reg]uint32, bool) {
	_, bounds, ok := clockBounds(body, m, x)
	return bounds, ok
}

func clockBounds(body [][]Op, m, x uint8) (uint8, map[Reg]uint32, bool) {
	if m > 1 || x > 1 {
		return 0, nil, false
	}
	// For each register, retain an incoming value that bounds its current
	// unsigned value. A transfer copies that provenance, not a reference to
	// the source, which may be overwritten before the address is used.
	source := map[Reg]Reg{A: A, X: X, Y: Y}
	var bounds map[Reg]uint32
	address := func(s SegRef, width int) bool {
		if !memoryAddress(Read{Seg: s, Width: width}) {
			return false
		}
		switch s.Kind {
		case Direct:
			var root Reg
			if s.Index != nil {
				root = source[*s.Index]
				if root == "" {
					return false
				}
			}
			if bounds == nil {
				bounds = make(map[Reg]uint32)
			}
			bounds[root] = max(bounds[root], s.Offset+uint32(width))
			return true
		case WorkRAM:
			return s.Index == nil
		case AbsoluteBank:
			// With DB=$7e the full sum including a bank carry fits WRAM:
			// offset + index + width <= $ffff + $ffff + 2 = $20000.
			return true
		}
		return false
	}
	for _, ins := range body {
		// The scalar rollback contract limits IncMem to low memory.
		// A clocked block checks the whole read-modify-write before entry.
		if len(ins) == 1 {
			if inc, isInc := ins[0].(IncMem); isInc {
				if (inc.Delta != -1 && inc.Delta != 1) || !address(inc.Seg, inc.Width) {
					return 0, nil, false
				}
				continue
			}
		}
		effect, valid := MemoryInstruction(ins, m, x)
		if !valid {
			return 0, nil, false
		}
		for _, raw := range ins {
			switch op := raw.(type) {
			case Read:
				if !address(op.Seg, op.Width) {
					return 0, nil, false
				}
			case Write:
				if !address(op.Seg, op.Width) {
					return 0, nil, false
				}
			case PushReg, PullReg, IncMem:
				return 0, nil, false
			case SepFlags:
				if op.Mask != 0x20 {
					return 0, nil, false
				}
			case Transfer:
				// An 8-bit index is zero extended, so the full source
				// still bounds it. A narrow accumulator preserves its
				// old high byte, which can increase the result.
				if t, ok := TransferFacts(op, m, x); !ok || t.KeepsHigh {
					source[op.Destination] = ""
				} else {
					source[op.Destination] = source[op.Source]
				}
				continue
			}
			_, def := regionEffects(raw)
			for _, reg := range [...]Reg{A, X, Y} {
				if def.Has(reg) {
					source[reg] = ""
				}
			}
		}
		m = effect.NextM
	}
	return m, bounds, true
}

// ClockRegions finds maximal cycles after removing barriers, so an unsupported
// side path (e.g. a call or stack operation) does not hide a complete loop.
// Edges out of each component must still resolve to ordinary local labels.
func (f RoutineFlow) ClockRegions(blocked []bool) []ClockRegion {
	n := len(f.Blocks)
	if n < ClockRegionMinBranches || blocked != nil && len(blocked) != n {
		return nil
	}
	next := make([][]int, n)
	for i, block := range f.Blocks {
		if blocked != nil && blocked[i] {
			continue
		}
		if _, _, ok := ClockBody(block); !ok {
			continue
		}
		for _, edge := range block.Exit.Edges {
			if edge.Target >= n {
				next[i] = nil
				break
			}
			dst := f.Blocks[edge.Target]
			if dst.PC != edge.PC || dst.M != edge.M || dst.X != edge.X {
				next[i] = nil
				break
			}
			next[i] = append(next[i], edge.Target)
		}
	}

	components := graph.Components(next)
	owner := make([]int, n)
	for id, nodes := range components {
		for _, node := range nodes {
			owner[node] = id
		}
	}
	// Include incoming edges from barriers when choosing a public head.
	entries, incoming := make([]bool, n), make([]int, n)
	for i, block := range f.Blocks {
		for _, edge := range block.Exit.Edges {
			dst := edge.Target
			if dst >= 0 && dst < n {
				if owner[i] != owner[dst] {
					entries[dst] = true
				} else {
					incoming[dst]++
				}
			}
		}
	}
	var regions []ClockRegion
	for id, nodes := range components {
		if len(nodes) < ClockRegionMinBranches || len(nodes) > ClockRegionMaxNodes {
			continue
		}
		branches, instructions, exits := 0, 0, 0
		for _, node := range nodes {
			instructions += len(f.Blocks[node].Instructions)
			if len(next[node]) == 2 {
				branches++
			}
			for _, dst := range next[node] {
				if owner[dst] != id {
					exits++
				}
			}
		}
		if exits == 0 || instructions > ClockRegionMaxInstructions ||
			len(nodes) < ClockRegionMinNodes && branches < ClockRegionMinBranches {
			continue
		}
		sort.Ints(nodes)
		head := 0
		for i, node := range nodes {
			if node == f.Entry {
				head = i
				break
			}
			best := nodes[head]
			if entries[node] && !entries[best] || entries[node] == entries[best] && incoming[node] > incoming[best] {
				head = i
			}
		}
		nodes[0], nodes[head] = nodes[head], nodes[0]
		regions = append(regions, ClockRegion{Nodes: nodes})
	}
	sort.Slice(regions, func(i, j int) bool {
		a, b := regions[i].Nodes, regions[j].Nodes
		if len(a) != len(b) {
			return len(a) > len(b)
		}
		return a[0] < b[0]
	})
	return regions
}
