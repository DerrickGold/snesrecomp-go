package ir

// DecisionGraph is a small read-only region of local conditional blocks.
// An edge to an earlier node, a side-effect boundary or a block outside
// the budget is an ordinary guest continuation. No loop is consumed.
type DecisionGraph struct {
	Nodes               []int
	Reads, Instructions int
	InLoop              bool
}

func decisionReg(r Reg) bool  { return r == A || r == X || r == Y }
func decisionFlag(r Reg) bool { return r == N || r == ZF || r == C || r == V }
func decisionRead(r Read) bool {
	s := r.Seg
	if r.SitePC != 0 || r.SiteParameter != nil || s.Bank != nil || s.AddressParameter != nil ||
		(r.Width != 1 && r.Width != 2) || s.Index != nil && *s.Index != X && *s.Index != Y {
		return false
	}
	switch s.Kind {
	case WorkRAM:
		return s.Offset <= 0x20000-uint32(r.Width)
	case Direct:
		return s.Offset <= 255
	case AbsoluteBank:
		return s.Offset <= 0x2000-uint32(r.Width)
	}
	return false
}

// Values have instruction-local scope even after tuning. Validate their
// definitions and reject every effect the scalar backend cannot represent.
func decisionInstruction(ops []Op, memory bool) (reads int, ok bool) {
	return (RoutineFlow{}).scalarInstruction(ops, memory)
}

// Keep the old selection policy for callers that rely on the previous
// generated layout. Both policies use the same SSA and effect checks.
func (f RoutineFlow) scalarInstruction(ops []Op, memory bool) (int, bool) {
	if !f.ComposedScalars {
		for _, raw := range ops {
			switch op := raw.(type) {
			case ShiftRun:
				return 0, false
			case IncReg:
				if !memory && op.Delta != 1 && op.Delta != -1 {
					return 0, false
				}
			}
		}
	}
	if f.callProofs {
		return checkScalarInstruction(ops, memory, callRead)
	}
	return checkScalarInstruction(ops, memory, decisionRead)
}

func checkScalarInstruction(ops []Op, memory bool, address func(Read) bool) (reads int, ok bool) {
	if len(ops) == 0 || len(ops) > 8 {
		return 0, false
	}
	var def [8]Value
	n := 0
	uses := func(v Value) bool {
		for _, x := range def[:n] {
			if v == x {
				return true
			}
		}
		return false
	}
	define := func(v Value) bool {
		if v.ID < 0 || uses(v) {
			return false
		}
		def[n] = v
		n++
		return true
	}
	width := func(w int) bool { return w == 1 || w == 2 }
	for _, raw := range ops {
		valid := false
		switch op := raw.(type) {
		case Read:
			valid = address(op) && define(op.Out)
			reads++
		case Write:
			valid = memory && uses(op.Src) && address(Read{Seg: op.Seg, Width: op.Width})
		case IncMem:
			valid = memory && (op.Delta == 1 || op.Delta == -1) && op.Seg.Kind != WorkRAM &&
				decisionRead(Read{Seg: op.Seg, Width: op.Width})
			reads++
		case ReadReg:
			valid = decisionReg(op.Reg) && define(op.Out)
		case ConstI:
			valid = width(op.Width) && define(op.Out)
		case Alu:
			if !op.ValidOmissions() || !width(op.Width) || !uses(op.LHS) || !uses(op.RHS) {
				return 0, false
			}
			switch op.Kind {
			case Compare:
				valid = op.Out == nil
			case Add, Sub:
				valid = memory && op.Out != nil && define(*op.Out)
			case And, Or, Xor:
				valid = op.Out != nil && define(*op.Out)
			}
		case Shift:
			_, supported := LocalRegisterEffect(op)
			valid = supported && uses(op.Src) && define(op.Out)
		case WriteReg:
			valid = decisionReg(op.Reg) && (op.Width == 0 || width(op.Width)) && uses(op.Src)
		case SetNZ:
			valid = width(op.Width) && uses(op.Src)
		case BitTest:
			valid = width(op.Width) && uses(op.Operand)
		case Transfer:
			_, valid = LocalRegisterEffect(op)
		case IncReg:
			// Accept composed increments with both scalar backends. Their
			// final NZ update is significant even for a net delta of zero.
			_, valid = LocalRegisterEffect(op)
		case ShiftRun:
			_, valid = LocalRegisterEffect(op)
			valid = valid && len(ops) == 1
		case SetFlag:
			valid = decisionFlag(op.Flag) && (op.Value == 0 || op.Value == 1)
		}
		if !valid {
			return 0, false
		}
	}
	return reads, true
}

func (f RoutineFlow) decisionBlock(i int) (int, bool) {
	b := f.Blocks[i]
	if b.M > 1 || b.X > 1 || b.Exit.Opaque || b.Exit.Frame != NoFrame || b.Exit.Call != nil || b.Exit.Return != nil ||
		len(b.Exit.Edges) != 2 || b.Exit.Edges[0].Kind != FlowNext || b.Exit.Edges[1].Kind != FlowTaken ||
		len(b.Instructions) < 2 {
		return 0, false
	}
	for _, e := range b.Exit.Edges {
		if e.Target < 0 || e.Target >= len(f.Blocks) || e.M != b.M || e.X != b.X {
			return 0, false
		}
		target := f.Blocks[e.Target]
		if e.PC != target.PC || e.M != target.M || e.X != target.X {
			return 0, false
		}
	}
	end := len(b.Instructions) - 1
	last := b.Instructions[end]
	if len(last) != 1 {
		return 0, false
	}
	br, ok := last[0].(CondBranch)
	if !ok || !decisionFlag(br.Flag) || (br.TakeIf != 0 && br.TakeIf != 1) {
		return 0, false
	}
	n := 0
	for _, ops := range b.Instructions[:end] {
		reads, ok := f.scalarInstruction(ops, false)
		if !ok {
			return 0, false
		}
		n += reads
	}
	return n, true
}

// DecisionGraphs discovers roots from typed effects, independently of host
// labels or physical layout. The caller rechecks availability after sharing.
func (f RoutineFlow) DecisionGraphs() []DecisionGraph {
	const maxNodes, maxInstructions = 6, 16
	eligible := make(map[int]int)
	for i := range f.Blocks {
		if reads, ok := f.decisionBlock(i); ok {
			eligible[i] = reads
		}
	}
	if len(eligible) < 2 {
		return nil
	}
	var graphs []DecisionGraph
	for i := range f.Blocks {
		reads, ok := eligible[i]
		if !ok {
			continue
		}
		g := DecisionGraph{Nodes: []int{i}, Reads: reads, Instructions: len(f.Blocks[i].Instructions)}
		for k := 0; k < len(g.Nodes) && len(g.Nodes) < maxNodes; k++ {
		next:
			for _, e := range f.Blocks[g.Nodes[k]].Exit.Edges {
				count, ok := eligible[e.Target]
				if !ok || len(g.Nodes) >= maxNodes {
					continue
				}
				for _, other := range g.Nodes {
					if other == e.Target {
						continue next
					}
				}
				cost := len(f.Blocks[e.Target].Instructions)
				if g.Instructions+cost > maxInstructions {
					continue
				}
				g.Nodes = append(g.Nodes, e.Target)
				g.Reads += count
				g.Instructions += cost
			}
		}
		if len(g.Nodes) >= 2 && g.Instructions >= 5 && g.Reads > 0 {
			graphs = append(graphs, g)
		}
	}
	if len(graphs) > 0 {
		loops := make(map[int]bool)
		for _, loop := range FindLoops(f) {
			for _, i := range loop.Blocks {
				loops[i] = true
			}
		}
		for i, g := range graphs {
			graphs[i].InLoop = loops[g.Nodes[0]]
		}
	}
	return graphs
}
