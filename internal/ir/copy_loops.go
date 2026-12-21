package ir

// CopyLoop identifies a load/store pattern, never permission to collapse it.
// Segment expressions are unresolved. A later proof must cover all effective
// addresses, iteration counts, aliases, wrap, observers and scheduling points.
type CopyLoop struct {
	Header      uint32 `json:"header"`
	Source      SegRef `json:"source"`
	Destination SegRef `json:"destination"`
	Width       int    `json:"width"`
	StepX       int    `json:"step_x,omitempty"`
	StepY       int    `json:"step_y,omitempty"`
	Shape       string `json:"shape"`
}

// ClassifyCopyLoop looks for one unchanged load/store pair on a straight
// conditional cycle. Reject extra memory ops, calls, waits and changes to M/X.
func ClassifyCopyLoop(flow RoutineFlow, index int) (CopyLoop, bool) {
	block := flow.Blocks[index]
	e := block.Exit
	n := len(block.Instructions)
	if e.Opaque || e.Call != nil || e.Return != nil || n == 0 || len(e.Edges) != 2 ||
		e.Edges[0].Kind != FlowNext || e.Edges[0].Target == index || e.Edges[1].Kind != FlowTaken ||
		len(block.Instructions[n-1]) != 1 {
		return CopyLoop{}, false
	}
	if _, ok := block.Instructions[n-1][0].(CondBranch); !ok {
		return CopyLoop{}, false
	}
	target := e.Edges[1].Target
	if target < 0 || target >= len(flow.Blocks) || target == e.Edges[0].Target {
		return CopyLoop{}, false
	}
	prefix, ok := waitBackedge(flow, index, target)
	if !ok {
		return CopyLoop{}, false
	}
	body := append(prefix, block.Instructions[:n-1]...)
	var result CopyLoop
	result.Header = flow.Blocks[target].PC
	var loaded Reg
	stored := false
	for _, ins := range body {
		if len(ins) == 0 {
			return CopyLoop{}, false
		}
		switch op := ins[0].(type) {
		case Read:
			if loaded != "" || len(ins) < 2 || len(ins) > 3 || (op.Width != 1 && op.Width != 2) {
				return CopyLoop{}, false
			}
			reg, ok := ins[1].(WriteReg)
			if !ok || reg.Src != op.Out || !IsGeneralRegister(reg.Reg) || (reg.Width != 0 && reg.Width != op.Width) {
				return CopyLoop{}, false
			}
			if len(ins) == 3 {
				nz, ok := ins[2].(SetNZ)
				if !ok || nz.Src != op.Out || nz.Width != op.Width {
					return CopyLoop{}, false
				}
			}
			result.Source = op.Seg
			result.Width = op.Width
			loaded = reg.Reg
		case ReadReg:
			if stored || loaded == "" || op.Reg != loaded || len(ins) != 2 {
				return CopyLoop{}, false
			}
			write, ok := ins[1].(Write)
			if !ok || write.Src != op.Out || write.Width != result.Width {
				return CopyLoop{}, false
			}
			result.Destination = write.Seg
			stored = true
		case IncReg:
			// TuneCompactIR can already have combined adjacent INX/DEX
			// or INY/DEY. Count the net byte stride, just as for the
			// original steps. A zero net step still updates N/Z.
			delta, valid := IndexDelta(op, op.Reg)
			if len(ins) != 1 || (op.Reg == loaded && !stored) || !valid {
				return CopyLoop{}, false
			}
			switch op.Reg {
			case X:
				result.StepX += delta
			case Y:
				result.StepY += delta
			default:
				return CopyLoop{}, false
			}
		case ConstI:
			// The lowering of CPX/CPY with an immediate bound.
			if len(ins) != 3 {
				return CopyLoop{}, false
			}
			r, readOK := ins[1].(ReadReg)
			cmp, cmpOK := ins[2].(Alu)
			if !readOK || !cmpOK || (r.Reg != X && r.Reg != Y) || cmp.Kind != Compare || cmp.LHS != r.Out || cmp.RHS != op.Out || cmp.Out != nil {
				return CopyLoop{}, false
			}
		case Nop:
			if len(ins) != 1 {
				return CopyLoop{}, false
			}
		default:
			return CopyLoop{}, false
		}
	}
	if !stored {
		return CopyLoop{}, false
	}
	step := func(seg SegRef) int {
		if seg.Index != nil {
			switch *seg.Index {
			case X:
				return result.StepX
			case Y:
				return result.StepY
			}
		}
		return 0
	}
	src, dst := step(result.Source), step(result.Destination)
	switch {
	case src == 0 || dst == 0:
		result.Shape = "fixed-or-port"
	case src != dst || (src != result.Width && src != -result.Width):
		result.Shape = "strided"
	default:
		result.Shape = "unit-stride"
	}
	return result, true
}
