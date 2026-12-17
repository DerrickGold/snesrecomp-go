package ir

// ProjectionResult is a straight-line consumer of one or more DSP data
// words. All ordinary memory is checked at entry. Nothing after the first
// device read can roll back, retry the read or suppress a store.
type ProjectionResult struct {
	PC      uint32
	Body    [][]Op
	Memory  WRAMBlock
	CheckDB bool
}

func (f RoutineFlow) ProjectionResult(i int) *ProjectionResult {
	b := f.Blocks[i]
	if b.M != 0 || b.X != 0 || b.Exit.Indexed != nil || f.callProofs {
		return nil
	}
	n, ok := f.PackedBody(i)
	if !ok || n < 2 || n > 24 {
		return nil
	}
	p := &ProjectionResult{PC: b.PC, Body: b.Instructions[:n]}
	proof := make([][]Op, n)
	ports := 0
	for j, ins := range p.Body {
		proof[j] = ins
		for k, raw := range ins {
			switch op := raw.(type) {
			case DSP1ProjectionRead:
				if !IsDSP1ProjectionRead(op.Read) || op.Seg.Offset != 0x6000 || op.Width != 2 {
					return nil
				}
				ports++
				p.CheckDB = p.CheckDB || op.Seg.Kind == AbsoluteBank
				// Only the value definition participates in scalar validity
				// and address bounds. Emission uses the original operation.
				proof[j] = append([]Op(nil), proof[j]...)
				proof[j][k] = ConstI{Width: op.Width, Out: op.Out}
			case WriteReg:
				if op.Reg != A {
					return nil
				}
			case SetFlag:
				if op.Flag != C {
					return nil
				}
			case Read, Write, ConstI, ReadReg, Alu, SetNZ, Shift, ShiftRun:
			default:
				return nil
			}
		}
		if _, ok := f.scalarInstruction(proof[j], true); !ok {
			return nil
		}
	}
	if ports == 0 {
		return nil
	}
	p.Memory, ok = callbackBounds(proof, 0, 0)
	if !ok || p.Memory.FullBank || p.Memory.Writes < 2 {
		return nil
	}
	return p
}
