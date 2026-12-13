package ir

// The staged status implementation reconstructs P from the mirrors. D
// and I come from the real state and must be unchanged by the whole graph.
// Even a change to M alone can clear high index bytes in 8-bit index mode.
const (
	modeInputs  = ChangedX | ChangedY | ChangedN | ChangedZ | ChangedC | ChangedV
	modeOutputs = modeInputs | ChangedP
)

func isWidthChange(ins []Op) bool {
	if len(ins) != 1 {
		return false
	}
	switch v := ins[0].(type) {
	case RepFlags:
		return v.Mask & ^byte(0x30) == 0
	case SepFlags:
		return v.Mask & ^byte(0x30) == 0
	}
	return false
}

func (f RoutineFlow) needsStaging() bool {
	for _, b := range f.Blocks {
		for _, ins := range b.Instructions {
			if _, stack := CallStackOp(ins); stack || isWidthChange(ins) {
				return true
			}
		}
	}
	return false
}

func advanceWidths(ins []Op, m, x uint8) (uint8, uint8) {
	if !isWidthChange(ins) {
		return m, x
	}
	var mask, bit byte
	switch op := ins[0].(type) {
	case RepFlags:
		mask = op.Mask
	case SepFlags:
		mask, bit = op.Mask, 1
	}
	if mask&0x20 != 0 {
		m = bit
	}
	if mask&0x10 != 0 {
		x = bit
	}
	return m, x
}

func exitWidths(b FlowBlock) (uint8, uint8) {
	m, x := b.M, b.X
	for _, ins := range b.Instructions {
		m, x = advanceWidths(ins, m, x)
	}
	return m, x
}

// CallProofFlow isolates a graph for complete call summaries. The decoder
// may retain several M/X alternatives at one return PC. Only a complete
// child with an exact width-preserving return can justify following one.
// AnalyzeNested checks each such proof before exposing any summary. This
// never changes dispatch, decode roots, fallback code or sibling variants.
func (f RoutineFlow) CallProofFlow() RoutineFlow {
	if f.Entry < 0 || f.Entry >= len(f.Blocks) || len(f.Blocks) > 4*maxLeafBlocks {
		return f
	}
	root := f.Blocks[f.Entry]
	if root.M > 1 || root.X > 1 {
		return f
	}
	ids := map[int]int{f.Entry: 0}
	queue := []int{f.Entry}
	out := RoutineFlow{ComposedScalars: f.ComposedScalars, callProofs: true}
	for head := 0; head < len(queue); head++ {
		if len(queue) > maxLeafBlocks {
			return f
		}
		b := f.Blocks[queue[head]]
		if b.Exit.Opaque {
			return f
		}
		m, x := b.M, b.X
		b.Instructions = append([][]Op(nil), b.Instructions...)
		for j, ins := range b.Instructions {
			if isWidthChange(ins) {
				m, x = advanceWidths(ins, m, x)
				continue
			}
			cloned := false
			for k, raw := range ins {
				switch op := raw.(type) {
				case PushReg, PullReg:
					p, ok := CallStackOp(ins)
					width := 2 - int(x)
					if p.Reg == A {
						width = 2 - int(m)
					}
					if !ok || p.Width != width {
						return f
					}
				case RepFlags, SepFlags, ExchangeCarryEmulation:
					return f
				case WriteReg:
					if !decisionReg(op.Reg) {
						return f
					}
					if op.Width == 0 {
						if !cloned {
							b.Instructions[j] = append([]Op(nil), ins...)
							cloned = true
						}
						op.Width = 2 - int(x)
						if op.Reg == A {
							op.Width = 2 - int(m)
						}
						b.Instructions[j][k] = op
					}
				}
			}
		}
		if b.Exit.Return != nil && (m != root.M || x != root.X) {
			return f
		}
		if c := b.Exit.Call; c != nil && (c.EntryM != m || c.EntryX != x) {
			return f
		}
		edges := append([]FlowEdge(nil), b.Exit.Edges...)
		for j, e := range edges {
			if e.M != m || e.X != x {
				if b.Exit.Call == nil {
					return f
				}
				edges[j].Target = -1
				continue
			}
			if e.Target < 0 || e.Target >= len(f.Blocks) {
				return f
			}
			dst := f.Blocks[e.Target]
			if dst.PC != e.PC || dst.M != m || dst.X != x {
				return f
			}
			if _, ok := ids[e.Target]; !ok {
				ids[e.Target] = len(queue)
				queue = append(queue, e.Target)
			}
			edges[j].Target = ids[e.Target]
		}
		b.Exit.Edges = edges
		out.Blocks = append(out.Blocks, b)
	}
	return out
}

// A high absolute address may name ROM or a device. It is eligible only
// with a full physical WRAM bank guard before the first guest effect.
func callRead(r Read) bool {
	if r.Seg.Kind == AbsoluteBank {
		if r.Seg.Offset > 0x10000-uint32(r.Width) {
			return false
		}
		r.Seg.Kind = WorkRAM
	}
	return decisionRead(r)
}

// Track only exact constants. A reload, transfer or width change
// loses that fact. Original operations still execute in guest order.
func (c *wramCursor) forgetIndices() {
	clear(c.known)
	if c.delta == nil {
		c.delta = map[Reg]int{}
		c.unknown = map[Reg]bool{}
	}
	c.unknown[X], c.unknown[Y] = true, true
}

func indexLiteral(ins []Op) (Reg, uint32, bool) {
	if len(ins) < 2 || len(ins) > 3 {
		return "", 0, false
	}
	a, ok := ins[0].(ConstI)
	b, ok2 := ins[1].(WriteReg)
	if !ok || !ok2 || a.Out != b.Src || b.Reg != X && b.Reg != Y || b.Width < 1 || b.Width > 2 || a.Width < 1 || a.Width > 2 || a.Value >= 1<<uint(8*min(b.Width, a.Width)) {
		return "", 0, false
	}
	if len(ins) == 3 {
		if _, ok := ins[2].(SetNZ); !ok {
			return "", 0, false
		}
	}
	return b.Reg, a.Value, true
}

func (c *wramCursor) proveAccess(b *WRAMBlock, ins []Op, reads int) bool {
	// A constant index is used only for preflight. Do not fold the
	// effective address in the executing body or truncate bank carries.
	checked := ins
	for i, raw := range ins {
		var seg SegRef
		var width int
		switch op := raw.(type) {
		case Read:
			seg, width = op.Seg, op.Width
		case Write:
			seg, width = op.Seg, op.Width
		case IncMem:
			seg, width = op.Seg, op.Width
		case IncReg:
			if v, ok := c.known[op.Reg]; ok {
				c.known[op.Reg] = uint32(int(v)+op.Delta) & (0xffff >> uint(c.indexMode*8))
			}
		case Transfer, WriteReg:
			eff, _ := scalarEffects(raw)
			for _, r := range []Reg{X, Y} {
				if eff.write.Has(r) {
					delete(c.known, r)
				}
			}
		}
		if seg.Index == nil {
			continue
		}
		index, ok := c.known[*seg.Index]
		if !ok {
			continue
		}
		limit := uint32(0x2000)
		if seg.Kind == AbsoluteBank {
			limit = 0x10000
		} else if seg.Kind == WorkRAM {
			limit = 0x20000
		}
		if seg.Offset+index > limit-uint32(width) {
			return false
		}
		seg.Offset += index
		seg.Index = nil
		if &checked[0] == &ins[0] {
			checked = append([]Op(nil), ins...)
		}
		switch op := raw.(type) {
		case Read:
			op.Seg = seg
			checked[i] = op
		case Write:
			op.Seg = seg
			checked[i] = op
		case IncMem:
			op.Seg = seg
			checked[i] = op
		}
	}
	if !c.append(b, checked, reads) {
		return false
	}
	if r, k, ok := indexLiteral(ins); ok {
		if c.known == nil {
			c.known = map[Reg]uint32{}
		}
		c.known[r] = k
	}
	return true
}

// UsesRMW counts a selected guest site once, even across multiple paths.
func (s *LeafSummary) UsesRMW() bool {
	contains := func(body [][]Op) bool {
		for _, ins := range body {
			for _, v := range ins {
				if _, ok := v.(IncMem); ok {
					return true
				}
			}
		}
		return false
	}
	if s.Graph == nil {
		return contains(s.Body)
	}
	for _, n := range s.Graph.Nodes {
		if contains(n.Body) {
			return true
		}
	}
	return false
}
