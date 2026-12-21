package ir

// CountedLoop is a single cyclic path with a proven trip count. The
// original path stays callable for any width, observer or bounds failure.
// Accesses remain ordered, including overlapping copies and RMW operations.
type CountedLoop struct {
	allowConstantFirst bool
	Nodes              []int
	Exit               int
	Body               [][]Op
	Memory             WRAMBlock
	State              RegionState
	// Step identifies the final counter update. A trailing compare may
	// supply carry to the next iteration, so it stays in the loop by default.
	Step     int
	Clock    *ClockCounter // A clock-owner reservation is mandatory when set.
	Fill     *LoopFill
	Counter  Reg
	Delta    int
	Limit    uint32
	Negative bool
	Stride   map[Reg]int
	M, X     uint8
}

// Accept an index step followed by BNE or BPL, or CPX/CPY #limit and BNE.
// A BPL countdown in A is restricted to constant fills below.
// The last compare is retained to preserve carry as well as N and Z.
func (p *CountedLoop) induction(br CondBranch) bool {
	if br.TakeIf != 0 || (br.Flag != N && br.Flag != ZF) {
		return false
	}
	p.Negative = br.Flag == N
	end := len(p.Body) - 1
	if end < 1 {
		return false
	}
	last := p.Body[end]
	if p.Negative && len(last) == 1 {
		if step, ok := last[0].(IncReg); ok && step.Reg == A {
			// A fill has one store, one address step and one decrement.
			// Adjacent steps may already be fused. Fold the split form
			// only in this private plan, retaining the original CFG.
			body := p.Body[:1]
			for _, ins := range p.Body[1:] {
				if len(ins) != 1 {
					return false
				}
				if _, ok := ins[0].(IncReg); !ok {
					return false
				}
				if op, ok := composeRegisters(body[len(body)-1], ins); ok {
					body[len(body)-1] = []Op{op}
				} else {
					body = append(body, ins)
				}
			}
			p.Body = body
			end = len(body) - 1
		}
	}
	if len(last) == 3 && !p.Negative {
		a, okA := last[0].(ReadReg)
		b, okB := last[1].(ConstI)
		if !okA && !okB && p.allowConstantFirst {
			a, okA = last[1].(ReadReg)
			b, okB = last[0].(ConstI)
		}
		cmp, okC := last[2].(Alu)
		if !okA || !okB || !okC || cmp.Kind != Compare || cmp.LHS != a.Out || cmp.RHS != b.Out || cmp.Omit.Has(ZF) ||
			cmp.Width != 2-int(p.X) || b.Width != cmp.Width || b.Value >= (1<<(8*b.Width)) {
			return false
		}
		p.Limit = b.Value
		p.Counter = a.Reg
		end--
	}
	if end < 1 || len(p.Body[end]) != 1 {
		return false
	}
	step, ok := p.Body[end][0].(IncReg)
	_, index := boundedIndexDelta(step, step.Reg, 128)
	if !ok || (!index && !(step.Reg == A && p.Negative)) || p.Counter != "" && p.Counter != step.Reg {
		return false
	}
	p.Step, p.Counter, p.Delta = end, step.Reg, step.Delta
	magnitude := step.Delta
	if magnitude < 0 {
		magnitude = -magnitude
	}
	if magnitude <= 0 || magnitude > 128 || magnitude&(magnitude-1) != 0 || p.Negative && step.Delta >= 0 {
		return false
	}
	for _, ins := range p.Body[:end] {
		for _, op := range ins {
			e, ok := scalarEffects(op)
			if !ok || e.write.Has(p.Counter) || e.read.Has(N) || e.read.Has(ZF) {
				return false
			}
		}
	}
	return true
}

// LoopFill is an entire contiguous repetition of a single byte. All
// stores precede the index steps. No read, callback, carry dependency,
// overlapping word, or unrelated effect may be hidden by the fill.
type LoopFill struct {
	Address SegRef
	Width   int
	FromA   bool
	Byte    uint8
}

func (p *CountedLoop) fill() *LoopFill {
	if p.Step != len(p.Body)-1 || len(p.Body) > 3 || len(p.Body[0]) != 2 {
		return nil
	}
	store, ok := p.Body[0][1].(Write)
	if !ok || store.Seg.Index == nil {
		return nil
	}
	r := *store.Seg.Index
	if p.Stride[r] != store.Width && p.Stride[r] != -store.Width {
		return nil
	}
	if p.Step == 2 {
		if len(p.Body[1]) != 1 {
			return nil
		}
		step, ok := p.Body[1][0].(IncReg)
		if !ok || step.Reg != r || step.Reg == p.Counter {
			return nil
		}
	} else if r != p.Counter {
		return nil
	}
	fill := &LoopFill{Address: store.Seg, Width: store.Width}
	switch value := p.Body[0][0].(type) {
	case ReadReg:
		if value.Reg != A || value.Out != store.Src || store.Width != 1 {
			return nil
		}
		fill.FromA = true
	case ConstI:
		if value.Width != store.Width || value.Out != store.Src || store.Width == 2 && uint8(value.Value) != uint8(value.Value>>8) {
			return nil
		}
		fill.Byte = uint8(value.Value)
	default:
		return nil
	}
	return fill
}

func (f RoutineFlow) CountedLoopAt(root int) *CountedLoop {
	return f.countedLoopAt(root, false)
}

// Both proofs require the same local path, exit and width invariants.
// The clock-only recognizer validates every operand as a complete loop
// instead of using the WRAM cursor to prove individual accesses.
func (f RoutineFlow) countedLoopAt(root int, clockOnly bool) *CountedLoop {
	if root < 0 || root >= len(f.Blocks) {
		return nil
	}
	start := f.Blocks[root]
	p := &CountedLoop{M: start.M, X: start.X, allowConstantFirst: f.callProofs}
	var cursor wramCursor
	i := root
	for {
		if len(p.Nodes) >= 8 {
			return nil
		}
		for _, id := range p.Nodes {
			if id == i {
				return nil
			}
		}
		n, ok := f.PackedBody(i)
		if !ok || len(p.Body)+n > 24 {
			return nil
		}
		b := f.Blocks[i]
		p.Nodes = append(p.Nodes, i)
		if clockOnly && b.Exit.Indexed != nil {
			return nil
		}
		for _, ins := range b.Instructions[:n] {
			p.Body = append(p.Body, ins)
			if clockOnly {
				continue
			}
			reads, valid := f.scalarInstruction(ins, true)
			if !valid || !cursor.append(&p.Memory, ins, reads) {
				return nil
			}
			for _, op := range ins {
				if step, ok := op.(IncReg); ok && (step.Delta < -128 || step.Delta > 128) {
					return nil
				}
			}
		}
		if len(b.Exit.Edges) == 1 {
			i = b.Exit.Edges[0].Target
			continue
		}
		p.Exit = b.Exit.Edges[0].Target
		if b.Exit.Edges[1].Target != root {
			return nil
		}
		for _, id := range p.Nodes {
			if p.Exit == id {
				return nil
			}
		}
		br := b.Instructions[n][0].(CondBranch)
		if clockOnly {
			return p.clockCounter(br)
		}
		if !p.induction(br) {
			return nil
		}
		break
	}
	// Do not accelerate a pure register delay. Poll hooks are excluded independently.
	if p.Memory.Reads+p.Memory.Writes == 0 {
		return nil
	}
	for _, g := range p.Memory.Guards {
		if g.Index != "" && cursor.unknown[g.Index] {
			return nil
		}
	}
	p.Stride = cursor.delta
	p.Memory.Body = len(p.Body)
	plan := PlanRegionState([]StateBlock{{Body: p.Body, Next: []int{0}}}, false)
	if plan == nil {
		return nil
	}
	p.State = *plan
	p.Fill = p.fill()
	// A changes on every trip. A store from A itself would need a
	// different byte per iteration, and cannot be replaced by memset.
	if p.Counter == A && (p.Fill == nil || p.Fill.FromA || p.Fill.Width != 2-int(p.M)) {
		return nil
	}
	return p
}
