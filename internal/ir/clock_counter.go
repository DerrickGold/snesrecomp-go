package ir

// ClockCounter is a deadline-limited loop with a closed form. Even an
// otherwise empty countdown must retire every lap on the guest clock.
// A shift precedes the final counter update, which defines N and Z. A
// video transfer needs a separate permission from the clock owner.
type ClockCounter struct {
	Shift ShiftRun
	VRAM  bool
}

// ClockCounterAt uses the same closed edges as the packed-flow planner.
// Keep all heads, even a jump to the latch, so the scheduler can reserve
// a prefix strictly before its next event. The outer loop of a nested
// countdown is deliberately left intact.
func (f RoutineFlow) ClockCounterAt(root int) *CountedLoop {
	return f.countedLoopAt(root, true)
}

// The complete body must match one of these forms. Any extra operation,
// including another observer, declines the entire shortcut.
func (p *CountedLoop) clockCounter(br CondBranch) *CountedLoop {
	if br.Flag != ZF || br.TakeIf != 0 {
		return nil
	}
	p.Clock = &ClockCounter{}
	p.Step = len(p.Body) - 1
	if p.Step < 0 || len(p.Body[p.Step]) != 1 {
		return nil
	}
	step, ok := p.Body[p.Step][0].(IncReg)
	if !ok || !IsGeneralRegister(step.Reg) || (step.Delta != 1 && step.Delta != -1) {
		return nil
	}
	p.Counter, p.Delta = step.Reg, step.Delta
	if p.Step == 0 {
		return p
	}
	if p.Counter == A {
		return nil
	}
	body := p.Body[:p.Step]
	if len(body) == 2 && vramStore(body[0], 0x2118, 2-int(p.M)) && vramStore(body[1], 0x2119, 2-int(p.M)) {
		p.Clock.VRAM = true
		return p
	}
	// Recognize both individual shifts and runs already fused by tuning.
	for _, ins := range body {
		op, ok := asShiftRun(ins)
		if !ok || op.Width != 2-int(p.M) || op.WriteWidth != 0 && op.WriteWidth != op.Width {
			return nil
		}
		s := &p.Clock.Shift
		if s.Count != 0 && op.Kind != s.Kind {
			return nil
		}
		s.Kind, s.Width = op.Kind, op.Width
		s.Count += op.Count
	}
	return p
}

func vramStore(ops []Op, addr uint32, width int) bool {
	if len(ops) != 2 {
		return false
	}
	r, ok := ops[0].(ReadReg)
	w, store := ops[1].(Write)
	return ok && store && r.Reg == A && r.Out == w.Src && w.Width == width &&
		w.Seg == (SegRef{Kind: AbsoluteBank, Offset: addr})
}
