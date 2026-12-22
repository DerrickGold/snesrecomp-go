package ir

// WRAMGuard describes the variable part of a low mirror or physical WRAM
// address. The limit includes the width of the access. The index delta is
// applied with the guest index width, then address addition is checked wide.
type WRAMGuard struct {
	Index  Reg
	Delta  int
	Direct bool
	Limit  uint32
}

// WRAMBlock describes a guard that can be evaluated at block entry. No
// speculative read of memory is needed. In particular, after the first store
// there can be no remaining reason to restart this block.
type WRAMBlock struct {
	Guards               []WRAMGuard
	CheckDB, Binary      bool
	FullBank             bool // a high absolute access requires DB $7e or $7f
	Reads, Writes, Steps int
	Body                 int // number of instructions before the optional control transfer
	Terminal             EdgeKind
}

type WRAMRegion struct {
	Commit                      []ContinuationCommit
	Nodes                       []int
	Blocks                      []WRAMBlock
	Instructions, Reads, Writes int
	Cycle                       bool
}

func (b *WRAMBlock) include(seg SegRef, width int, delta map[Reg]int, unknown map[Reg]bool) bool {
	size := uint32(0x2000)
	switch seg.Kind {
	case WorkRAM:
		size = 0x20000
	case AbsoluteBank:
		b.CheckDB = true
		if seg.Offset > size-uint32(width) {
			b.FullBank = true
			size = 0x10000
			if seg.Offset > size-uint32(width) {
				return false
			}
		}
	case Direct:
	default:
		return false
	}
	// decisionInstruction has already proved width, base offset and index.
	check := WRAMGuard{Direct: seg.Kind == Direct, Limit: size - uint32(width) - seg.Offset}
	if seg.Index != nil {
		check.Index = *seg.Index
		if unknown[check.Index] {
			return false
		}
		check.Delta = delta[check.Index]
	} else if !check.Direct {
		return true
	}
	b.Guards = mergeWRAMGuard(b.Guards, check)
	return true
}

func mergeWRAMGuard(guards []WRAMGuard, check WRAMGuard) []WRAMGuard {
	for i, g := range guards {
		if g.Index == check.Index && g.Delta == check.Delta && g.Direct == check.Direct {
			guards[i].Limit = min(g.Limit, check.Limit)
			return guards
		}
	}
	return append(guards, check)
}

func (f RoutineFlow) wramBlock(i int) (WRAMBlock, bool) {
	bb := f.Blocks[i]
	exit := bb.Exit
	n := len(bb.Instructions)
	var b WRAMBlock
	if bb.M > 1 || bb.X > 1 || n == 0 || n > 20 || exit.Frame != NoFrame || exit.Opaque || exit.Call != nil || exit.Return != nil {
		return b, false
	}
	for _, e := range exit.Edges {
		if e.Target < 0 || e.Target >= len(f.Blocks) || e.M != bb.M || e.X != bb.X {
			return b, false
		}
		dst := f.Blocks[e.Target]
		if dst.PC != e.PC || dst.M != bb.M || dst.X != bb.X {
			return b, false
		}
	}
	last := bb.Instructions[n-1]
	b.Body = n
	switch {
	case len(exit.Edges) == 2 && exit.Edges[0].Kind == FlowNext && exit.Edges[1].Kind == FlowTaken && len(last) == 1:
		branch, ok := last[0].(CondBranch)
		if !ok || !decisionFlag(branch.Flag) || (branch.TakeIf != 0 && branch.TakeIf != 1) {
			return b, false
		}
		b.Body--
		b.Terminal = FlowTaken
	case len(exit.Edges) == 1 && exit.Edges[0].Kind == FlowJump && len(last) == 1:
		if _, ok := last[0].(Goto); !ok {
			return b, false
		}
		b.Body--
		b.Terminal = FlowJump
	case len(exit.Edges) == 1 && exit.Edges[0].Kind == FlowNext:
		b.Terminal = FlowNext
	default:
		return b, false
	}
	var cursor wramCursor
	for _, ops := range bb.Instructions[:b.Body] {
		reads, ok := f.scalarInstruction(ops, true)
		if !ok || !cursor.append(&b, ops, reads) {
			return b, false
		}
	}
	return b, true
}

// wramCursor proves each address from the state on entry. An index loaded
// from memory ends the proof when the new value is first used for addressing.
type wramCursor struct {
	indexMode uint8
	known     map[Reg]uint32

	delta   map[Reg]int
	unknown map[Reg]bool
}

func (c *wramCursor) append(b *WRAMBlock, ops []Op, reads int) bool {
	if c.delta == nil {
		c.delta = make(map[Reg]int)
		c.unknown = make(map[Reg]bool)
	}
	delta, unknown := c.delta, c.unknown
	b.Reads += reads
	for _, raw := range ops {
		if seg, width, read, write := MemoryOperand(raw); read || write {
			if !b.include(seg, width, delta, unknown) {
				return false
			}
			if write {
				b.Writes++
			}
			if read && write {
				b.Steps++
			}
			continue
		}
		// An increment keeps the relation to the index on entry.
		if op, ok := raw.(IncReg); ok {
			delta[op.Reg] += op.Delta
			if op.Delta != 0 {
				b.Steps++
			}
			continue
		}
		effect, ok := FieldEffects(raw, unknownMode, unknownMode)
		if !ok {
			return false
		}
		for _, r := range [...]Reg{X, Y} {
			if effect.Maybe&RegisterFields(r, unknownMode) != 0 {
				unknown[r] = true
			}
		}
		if op, ok := raw.(Alu); ok {
			arithmetic, _ := ALUFacts(op.Kind)
			b.Binary = b.Binary || arithmetic.Decimal
		}
	}
	return true
}

// WRAMRegions follows exact local successors in execution order. Only
// forward transfers and returns to this root can stay native. Demand both
// a conditional exit and work other than polling for a native cycle.
func (f RoutineFlow) WRAMRegions() []WRAMRegion {
	return f.wramRegions(storeRegions)
}

type regionPolicy uint8

const (
	storeRegions regionPolicy = iota
	localPaths
	sharedPaths
)

func (f RoutineFlow) wramRegions(policy regionPolicy) []WRAMRegion {
	continuations := policy != storeRegions
	const maxNodes, maxInstructions = 6, 20
	blocks := make(map[int]WRAMBlock)
	for i := range f.Blocks {
		if b, ok := f.wramBlock(i); ok {
			blocks[i] = b
		}
	}
	var regions []WRAMRegion
	for root := range f.Blocks {
		first, ok := blocks[root]
		if !ok || first.Body == 0 {
			continue
		}
		r := WRAMRegion{Nodes: []int{root}, Instructions: len(f.Blocks[root].Instructions)}
		seen := map[int]bool{root: true}
		steps, branches := 0, 0
		for k := 0; k < len(r.Nodes); k++ {
			id := r.Nodes[k]
			b := blocks[id]
			r.Blocks = append(r.Blocks, b)
			r.Reads += b.Reads
			r.Writes += b.Writes
			steps += b.Steps
			if b.Terminal == FlowTaken {
				branches++
			}
			for _, e := range f.Blocks[id].Exit.Edges {
				if e.Target == root {
					r.Cycle = true
				}
				if seen[e.Target] || len(r.Nodes) >= maxNodes {
					continue
				}
				if _, ok := blocks[e.Target]; !ok {
					continue
				}
				n := len(f.Blocks[e.Target].Instructions)
				if r.Instructions+n > maxInstructions {
					continue
				}
				r.Nodes = append(r.Nodes, e.Target)
				seen[e.Target] = true
				r.Instructions += n
			}
		}
		if (branches == 0 && (!continuations || r.Cycle)) || r.Instructions < 3 || r.Reads+r.Writes == 0 {
			continue
		}
		if r.Cycle {
			exit := false
			for _, id := range r.Nodes {
				for _, e := range f.Blocks[id].Exit.Edges {
					if !seen[e.Target] {
						exit = true
					}
				}
			}
			if !exit || steps == 0 {
				continue
			}
		} else if len(r.Nodes) < 2 || (!continuations && (r.Writes == 0 || r.Instructions < 5)) {
			continue
		}
		if continuations && !f.planContinuation(&r, policy == localPaths) {
			continue
		}
		regions = append(regions, r)
	}
	return regions
}
