package ir

import "github.com/DerrickGold/snesrecomp-go/internal/ir/value"

// FlagSource names the register whose current value the live N, Z and C
// describe. The owner must drop it at the next write of that register or of
// any of these flags, at a join and at a width change. The zero value is
// unknown and proves nothing on either side of a branch.
type FlagSource struct {
	Reg   Reg
	Width int
	// Z says that the register equals Bound. If Compared, C says that it is
	// not below Bound. Any other source leaves C to an older operation.
	Bound    uint32
	Compared bool
	// Before is the largest value the register can have had before it was
	// decremented by one. Zero means that nothing is known about it.
	Before uint32
}

func ResultSource(r Reg, width int) FlagSource { return FlagSource{Reg: r, Width: width} }

func CompareSource(r Reg, width int, bound uint32) FlagSource {
	return FlagSource{Reg: r, Width: width, Bound: bound, Compared: true}
}

// StepSource describes INC and DEC of a register that held one of before.
func StepSource(op IncReg, width int, before value.Bounds) FlagSource {
	s := ResultSource(op.Reg, width)
	if op.Delta == -1 {
		s.Before = before.Max
	}
	return s
}

// FlagSource describes a whole compare instruction with a constant operand.
// A flag that liveness has removed no longer belongs to this comparison.
func (f CompareFact) FlagSource() (FlagSource, bool) {
	if !f.Immediate || f.ALU.Omit != 0 || f.Literal.Value > value.Mask(f.ALU.Width) {
		return FlagSource{}, false
	}
	return CompareSource(f.Reg.Reg, f.ALU.Width, f.Literal.Value), true
}

// Refine narrows what is known about the register at the branch to the
// values that lead to one of its edges. Facts on a dead edge stay well formed
// but mean nothing.
func (s FlagSource) Refine(v value.Bounds, flag Reg, set bool) value.Bounds {
	if s.Reg == "" {
		return v
	}
	switch {
	case flag == ZF || flag == C && s.Compared:
		return CompareBounds(v, s.Width, s.Bound, flag, set)
	case flag == N && !set && s.Before > 0 && s.Before <= value.Mask(s.Width)/2+1:
		// A decrement that wrapped would have been negative.
		return v.Clamp(0, s.Before-1)
	}
	return v
}

// FlagOn is the value of the tested flag on one edge of the branch.
func (b CondBranch) FlagOn(taken bool) bool { return taken == (b.TakeIf == 1) }
