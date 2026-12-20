package ir

// WaitKind describes the effect of one loop iteration. Even a register-only
// countdown can be an intentional delay. The report makes no timing promise.
type WaitKind string

const (
	RegisterCountdown WaitKind = "register-countdown"
	ReadPoll          WaitKind = "read-poll"
	InterruptWait     WaitKind = "interrupt-wait"
	IdleSpin          WaitKind = "idle-spin"
	BeamCounterPoll   WaitKind = "beam-counter-poll"
)

// Wait describes a wait candidate identified in lowered instructions. The
// countdown uses one of A, X or Y at its live guest width. A read poll keeps
// the original bus address expression so callers can separate RAM and MMIO.
type Wait struct {
	Kind    WaitKind  `json:"kind"`
	Counter Reg       `json:"counter,omitempty"`
	Delta   int       `json:"delta,omitempty"`
	Read    *SegRef   `json:"read,omitempty"`
	Width   int       `json:"read_width,omitempty"`
	Beam    *BeamWait `json:"beam,omitempty"`
}

// ClassifyWait recognizes waits using their typed instructions and local
// edges, including a simple cycle inside a larger strongly connected region.
// Conditional waits are reported at the block that tests the condition.
func ClassifyWait(flow RoutineFlow, index int) (Wait, bool) {
	block := flow.Blocks[index]
	for _, instruction := range block.Instructions {
		for _, op := range instruction {
			if stop, ok := op.(Stop); ok && stop.Wait {
				return Wait{Kind: InterruptWait}, true
			}
		}
	}
	if block.Exit.Opaque || block.Exit.Call != nil || block.Exit.Return != nil || len(block.Instructions) == 0 {
		return Wait{}, false
	}
	last := block.Instructions[len(block.Instructions)-1]
	if len(last) != 1 {
		return Wait{}, false
	}
	switch branch := last[0].(type) {
	case Goto:
		if len(block.Exit.Edges) != 1 || block.Exit.Edges[0].Kind != FlowJump || block.Exit.Edges[0].Target != index {
			return Wait{}, false
		}
		for _, instruction := range block.Instructions[:len(block.Instructions)-1] {
			if len(instruction) != 1 {
				return Wait{}, false
			}
			if _, ok := instruction[0].(Nop); !ok {
				return Wait{}, false
			}
		}
		return Wait{Kind: IdleSpin}, true
	case CondBranch:
		if (branch.Flag != ZF && branch.Flag != N) || len(block.Exit.Edges) != 2 ||
			block.Exit.Edges[0].Kind != FlowNext || block.Exit.Edges[0].Target == index ||
			block.Exit.Edges[1].Kind != FlowTaken {
			return Wait{}, false
		}
		prefix, ok := waitBackedge(flow, index, block.Exit.Edges[1].Target)
		if !ok {
			return Wait{}, false
		}
		body := append(prefix, block.Instructions[:len(block.Instructions)-1]...)
		if branch.Flag == ZF && branch.TakeIf == 0 {
			if w, ok := beamCounterWait(flow, index, body); ok {
				return w, true
			}
			if inc, ok := countdownBody(body); ok {
				return Wait{Kind: RegisterCountdown, Counter: inc.Reg, Delta: inc.Delta}, true
			}
		}
		if read, ok := pollBody(body); ok {
			return Wait{Kind: ReadPoll, Read: &read.Seg, Width: read.Width}, true
		}
	}
	return Wait{}, false
}

// waitBackedge walks from the taken destination back to the conditional
// branch. It accepts only a straight path with no mode changes and separates
// unconditional jumps from the instructions that can affect the wait.
func waitBackedge(flow RoutineFlow, latch, target int) ([][]Op, bool) {
	var body [][]Op
	branch := flow.Blocks[latch]
	for steps := 0; target != latch; steps++ {
		if target < 0 || target >= len(flow.Blocks) || target == branch.Exit.Edges[0].Target || steps == len(flow.Blocks) {
			return nil, false
		}
		block := flow.Blocks[target]
		if block.M != branch.M || block.X != branch.X || block.Exit.Opaque ||
			block.Exit.Call != nil || block.Exit.Return != nil || len(block.Exit.Edges) != 1 {
			return nil, false
		}
		edge := block.Exit.Edges[0]
		instructions := block.Instructions
		switch edge.Kind {
		case FlowNext:
		case FlowJump:
			if len(instructions) == 0 || len(instructions[len(instructions)-1]) != 1 {
				return nil, false
			}
			if _, ok := instructions[len(instructions)-1][0].(Goto); !ok {
				return nil, false
			}
			instructions = instructions[:len(instructions)-1]
		default:
			return nil, false
		}
		body = append(body, instructions...)
		target = edge.Target
	}
	return body, true
}

func countdownBody(body [][]Op) (IncReg, bool) {
	var counter IncReg
	for _, instruction := range body {
		if len(instruction) != 1 {
			return IncReg{}, false
		}
		switch op := instruction[0].(type) {
		case Nop:
		case IncReg:
			if counter.Reg != "" || !IsGeneralRegister(op.Reg) || (op.Delta != 1 && op.Delta != -1) {
				return IncReg{}, false
			}
			counter = op
		default:
			return IncReg{}, false
		}
	}
	return counter, counter.Reg != ""
}

func pollBody(body [][]Op) (Read, bool) {
	var read Read
	for _, instruction := range body {
		for _, operation := range instruction {
			switch op := operation.(type) {
			case Read:
				if read.Width != 0 || (op.Width != 1 && op.Width != 2) {
					return Read{}, false
				}
				read = op
			case ReadReg:
				if !IsGeneralRegister(op.Reg) {
					return Read{}, false
				}
			case WriteReg:
				if !IsGeneralRegister(op.Reg) {
					return Read{}, false
				}
			case Alu, ConstI, SetNZ, BitTest, Nop:
			default:
				return Read{}, false
			}
		}
	}
	return read, read.Width != 0
}
