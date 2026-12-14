package ir

// InterruptRoot describes how control reaches a handler. A vector may
// enter a bank-local routine directly, call a long routine and resume at
// RTI, or transfer the entire hardware frame to another bank.
type InterruptRoot uint8

const maxInterruptOps = 12

const (
	NoInterrupt InterruptRoot = iota
	HardwareVector
	CalledHandler
	JumpedHandler
)

// InterruptRun is local to one block. Pushes and pulls use the live
// guest stack independently. Never rely on a callee leaving a saved byte
// untouched or even on it returning to the expected stack.
type InterruptRun struct {
	Start   int
	Stack   []RegisterStack
	Bytes   int
	Restore bool
	RTI     bool
}

type InterruptPlan struct {
	Saves    InterruptRun
	Restores map[int]InterruptRun
	// Paired describes the shape on every local normal-return path.
	// It is not a proof that a call cannot unwind or change the frame.
	Paired  bool
	Wrapper bool
}

// InterruptCall requires an ordinary direct long call whose only local
// continuation is the hardware return. No computed calls or inline tables.
func (f RoutineFlow) InterruptCall() (uint32, bool) {
	if len(f.Blocks) != 2 || f.Entry < 0 || f.Entry >= 2 {
		return 0, false
	}
	a := f.Blocks[f.Entry]
	if a.Exit.Opaque || len(a.Instructions) != 1 || len(a.Instructions[0]) != 1 ||
		len(a.Exit.Edges) != 1 || a.Exit.Frame != CalleeFrame {
		return 0, false
	}
	call, ok := a.Instructions[0][0].(Call)
	edge := a.Exit.Edges[0]
	if !ok || call.Indirect || !call.Long || call.Target == nil || call.TableBase != nil ||
		call.SourcePC == nil || *call.SourcePC != a.PC || edge.Kind != FlowResume || edge.Target != 1-f.Entry ||
		a.Exit.Call == nil || !a.Exit.Call.Long || a.Exit.Call.Indirect || a.Exit.Call.TableBase != nil ||
		a.Exit.Call.Target == nil || *a.Exit.Call.Target != *call.Target ||
		a.Exit.Call.SourcePC == nil || *a.Exit.Call.SourcePC != a.PC {
		return 0, false
	}
	b := f.Blocks[edge.Target]
	if b.PC != a.PC+4 || edge.PC != b.PC || len(b.Instructions) != 1 ||
		b.Exit.Frame != InterruptFrame || !interruptReturn(b, true) {
		return 0, false
	}
	return *call.Target, true
}

func interruptReturn(b FlowBlock, rti bool) bool {
	if len(b.Exit.Edges) != 0 || b.Exit.Return == nil || len(b.Instructions) == 0 {
		return false
	}
	ins := b.Instructions[len(b.Instructions)-1]
	if len(ins) != 1 {
		return false
	}
	r, ok := ins[0].(Return)
	exit := b.Exit.Return
	return ok && r.Interrupt == rti && r.Long && !r.OwnFrameWord &&
		exit.Interrupt == rti && exit.Long && !exit.OwnFrameWord &&
		((rti && b.Exit.Frame == InterruptFrame) || (!rti && b.Exit.Frame == CallerFrame && !b.Exit.Opaque))
}

func interruptStack(ins []Op) (RegisterStack, bool) {
	if p, ok := CallStackOp(ins); ok {
		return p, true
	}
	if len(ins) != 1 {
		return RegisterStack{}, false
	}
	var p RegisterStack
	switch op := ins[0].(type) {
	case PushReg:
		p.Reg = op.Reg
	case PullReg:
		p.Reg, p.Pull = op.Reg, true
	default:
		return p, false
	}
	switch p.Reg {
	case P, DB:
		p.Width = 1
	case D:
		p.Width = 2
	case PB:
		if p.Pull {
			return p, false
		}
		p.Width = 1
	default:
		return p, false
	}
	return p, true
}

// Keep mode changes in their original IR. Include an adjacent PHK / PLB
// in the save run, preserving its stack write, DB and final NZ. The
// transient slot must be overwritten by a later push in the same run.
func interruptSaves(code [][]Op) (InterruptRun, []RegisterStack) {
	// Bound specialization cost. A longer run remains in the ordinary
	// emitter beyond this prefix.
	code = code[:min(len(code), maxInterruptOps)]
	var run InterruptRun
	var saved []RegisterStack
	for i := 0; i < len(code); i++ {
		ins := code[i]
		if len(ins) != 1 {
			break
		}
		switch ins[0].(type) {
		case RepFlags, SepFlags:
			if len(saved) > 2 {
				return run, saved
			}
			run = InterruptRun{Start: i + 1}
			continue
		}
		p, ok := interruptStack(ins)
		if !ok || p.Pull {
			break
		}
		if p.Reg == PB {
			if i+2 >= len(code) {
				break
			}
			plb, ok := interruptStack(code[i+1])
			next, more := interruptStack(code[i+2])
			if !ok || !plb.Pull || plb.Reg != DB || !more || next.Pull || next.Reg == PB {
				break
			}
			run.Stack = append(run.Stack, p, plb)
			i++
			continue
		}
		run.Stack = append(run.Stack, p)
		run.Bytes += p.Width
		saved = append(saved, p)
	}
	return run, saved
}

func interruptRestores(b FlowBlock, rti bool) InterruptRun {
	code := b.Instructions
	start := len(code) - 1
	run := InterruptRun{Restore: true, RTI: rti}
	for start > 0 && len(code)-1-start < maxInterruptOps {
		p, ok := interruptStack(code[start-1])
		if !ok || !p.Pull || p.Reg == P && start != len(code)-1 {
			break
		}
		start--
		run.Bytes += p.Width
	}
	run.Start = start
	for _, ins := range code[start : len(code)-1] {
		p, _ := interruptStack(ins)
		run.Stack = append(run.Stack, p)
	}
	return run
}

func matchingInterruptStack(saved, pulled []RegisterStack) bool {
	if len(saved) < 3 || len(saved) != len(pulled) {
		return false
	}
	for i, p := range pulled {
		p.Pull = false
		if p != saved[len(saved)-1-i] {
			return false
		}
	}
	return true
}

// PlanInterrupt inspects final typed blocks. It follows ordinary call
// continuations only. Indexed callees keep their own RTS and dispatcher.
// An open JMP or missing edge cannot establish a paired handler. Its
// local save or a separately compiled RTI tail can still be optimized.
func (f RoutineFlow) PlanInterrupt(root InterruptRoot) InterruptPlan {
	var plan InterruptPlan
	if f.Entry < 0 || f.Entry >= len(f.Blocks) {
		return plan
	}
	if root == HardwareVector {
		_, plan.Wrapper = f.InterruptCall()
		if plan.Wrapper {
			return plan
		}
	}
	if root == NoInterrupt {
		// RAM-dispatched handlers can be separate public entries.
		// Optimize only the local suffix ending in a real RTI.
		for i, b := range f.Blocks {
			if b.Exit.Frame == InterruptFrame && interruptReturn(b, true) {
				plan.addRestore(i, interruptRestores(b, true), false)
			}
		}
		return plan
	}
	run, saved := interruptSaves(f.Blocks[f.Entry].Instructions)
	if len(run.Stack) >= 3 {
		plan.Saves = run
	}
	rti := root != CalledHandler
	seen := make([]bool, len(f.Blocks))
	work := []int{f.Entry}
	paired := len(plan.Saves.Stack) > 0
	for len(work) > 0 {
		i := work[len(work)-1]
		work = work[:len(work)-1]
		if seen[i] {
			continue
		}
		seen[i] = true
		b := f.Blocks[i]
		if interruptReturn(b, rti) {
			run := interruptRestores(b, rti)
			match := matchingInterruptStack(saved, run.Stack)
			paired = paired && match
			plan.addRestore(i, run, match)
			continue
		}
		linked := false
		for _, e := range b.Exit.Edges {
			if e.Kind == FlowDispatch && b.Exit.Call != nil {
				continue
			}
			if e.Target < 0 || e.Target >= len(f.Blocks) || f.Blocks[e.Target].PC != e.PC || e.Kind == FlowDispatch {
				paired = false
				continue
			}
			linked = true
			work = append(work, e.Target)
		}
		if !linked || b.Exit.Return != nil || b.Exit.Opaque && b.Exit.Call == nil {
			paired = false
		}
	}
	plan.Paired = paired && len(plan.Restores) > 0
	return plan
}

// An RTL needs a known handler and its final PLP to overwrite NZ.
// RTI supplies that last flag write itself, including on a split tail.
func (p *InterruptPlan) addRestore(i int, run InterruptRun, match bool) {
	if len(run.Stack) < 3 || (!run.RTI && (!match || run.Stack[len(run.Stack)-1].Reg != P)) {
		return
	}
	if p.Restores == nil {
		p.Restores = make(map[int]InterruptRun)
	}
	p.Restores[i] = run
}
