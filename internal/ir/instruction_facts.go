package ir

// These queries check an entire instruction, including its def-use links.
// They do not certify memory placement, observer visibility, M/X or control
// edges. Those are properties of the caller's context. Values from separate
// instructions must never be compared as if they shared an SSA namespace.
type LoadFact struct {
	Read        Read
	Literal     ConstI
	Immediate   bool
	Destination WriteReg
	NZ          bool
}

func LoadFacts(ins []Op) (LoadFact, bool) {
	if len(ins) != 2 && len(ins) != 3 {
		return LoadFact{}, false
	}
	w, ok := ins[1].(WriteReg)
	if !ok || w.Width < 0 || w.Width > 2 {
		return LoadFact{}, false
	}
	f := LoadFact{Destination: w, NZ: len(ins) == 3}
	var width int
	switch src := ins[0].(type) {
	case Read:
		if src.Out != w.Src {
			return LoadFact{}, false
		}
		f.Read, width = src, src.Width
	case ConstI:
		if src.Out != w.Src {
			return LoadFact{}, false
		}
		f.Literal, f.Immediate, width = src, true, src.Width
	default:
		return LoadFact{}, false
	}
	if f.NZ {
		z, ok := ins[2].(SetNZ)
		if !ok || z.Src != w.Src || z.Width != width {
			return LoadFact{}, false
		}
	}
	return f, width == 1 || width == 2
}

type StoreFact struct {
	Write     Write
	Source    ReadReg
	Literal   ConstI
	Immediate bool
}

func StoreFacts(ins []Op) (StoreFact, bool) {
	if len(ins) != 2 {
		return StoreFact{}, false
	}
	w, ok := ins[1].(Write)
	if !ok || w.Width < 1 || w.Width > 2 {
		return StoreFact{}, false
	}
	switch src := ins[0].(type) {
	case ReadReg:
		return StoreFact{Write: w, Source: src}, src.Out == w.Src
	case ConstI:
		return StoreFact{Write: w, Literal: src, Immediate: true}, src.Width == w.Width && src.Out == w.Src
	}
	return StoreFact{}, false
}

// CompareFacts accepts either order of pure operand definitions. The
// subtraction order is always determined by the ALU's LHS and RHS.
type CompareFact struct {
	Reg                      ReadReg
	Literal                  ConstI
	Immediate, RegisterFirst bool
	Read                     Read
	ALU                      Alu
}

func CompareFacts(ins []Op) (CompareFact, bool) {
	if len(ins) != 3 {
		return CompareFact{}, false
	}
	op, ok := ins[2].(Alu)
	if !ok || op.Kind != Compare || op.Out != nil || op.LHS == op.RHS || op.Width < 1 || op.Width > 2 {
		return CompareFact{}, false
	}
	reg, ok := ins[1].(ReadReg)
	f := CompareFact{ALU: op, RegisterFirst: !ok}
	rhs := ins[0]
	if !ok {
		reg, ok = ins[0].(ReadReg)
		rhs = ins[1]
	}
	if !ok || reg.Out != op.LHS {
		return CompareFact{}, false
	}
	f.Reg = reg
	switch v := rhs.(type) {
	case Read:
		f.Read = v
		return f, v.Width == op.Width && v.Out == op.RHS
	case ConstI:
		f.Immediate, f.Literal = true, v
		return f, v.Width == op.Width && v.Out == op.RHS
	}
	return CompareFact{}, false
}

type ImmediateFact struct {
	Literal     ConstI
	Reg         ReadReg
	ALU         Alu
	Destination WriteReg
	NZ          bool
}

func ImmediateFacts(ins []Op) (ImmediateFact, bool) {
	if len(ins) == 3 {
		f, ok := CompareFacts(ins)
		return ImmediateFact{Literal: f.Literal, Reg: f.Reg, ALU: f.ALU}, ok && f.Immediate && !f.RegisterFirst
	}
	if len(ins) != 4 && len(ins) != 5 {
		return ImmediateFact{}, false
	}
	k, a := ins[0].(ConstI)
	r, b := ins[1].(ReadReg)
	op, c := ins[2].(Alu)
	w, d := ins[3].(WriteReg)
	if !a || !b || !c || !d || op.Kind == Compare || op.Out == nil || k.Out == r.Out || *op.Out == k.Out || *op.Out == r.Out ||
		k.Width != op.Width || k.Width < 1 || k.Width > 2 || w.Width < 0 || w.Width > 2 || r.Reg != w.Reg || op.LHS != r.Out || op.RHS != k.Out || w.Src != *op.Out {
		return ImmediateFact{}, false
	}
	if len(ins) == 5 {
		nz, ok := ins[4].(SetNZ)
		if !ok || nz.Src != *op.Out || nz.Width != op.Width {
			return ImmediateFact{}, false
		}
	}
	return ImmediateFact{k, r, op, w, len(ins) == 5}, true
}

func ShiftFacts(ins []Op) (Shift, WriteReg, bool) {
	if len(ins) != 3 {
		return Shift{}, WriteReg{}, false
	}
	src, a := ins[0].(ReadReg)
	shift, b := ins[1].(Shift)
	dst, c := ins[2].(WriteReg)
	return shift, dst, a && b && c && src.Reg == dst.Reg && shift.Src == src.Out && shift.Out == dst.Src && shift.Out != shift.Src && shift.Width >= 1 && shift.Width <= 2 && dst.Width >= 0 && dst.Width <= 2
}
func BitFacts(ins []Op) (BitTest, bool) {
	if len(ins) != 2 {
		return BitTest{}, false
	}
	b, ok := ins[1].(BitTest)
	if !ok || b.Width < 1 || b.Width > 2 {
		return BitTest{}, false
	}
	switch src := ins[0].(type) {
	case Read:
		return b, !b.ZOnly && src.Width == b.Width && src.Out == b.Operand
	case ConstI:
		return b, b.ZOnly && src.Width == b.Width && src.Out == b.Operand
	}
	return BitTest{}, false
}
func BranchFacts(ins []Op) (CondBranch, bool) {
	if len(ins) != 1 {
		return CondBranch{}, false
	}
	b, ok := ins[0].(CondBranch)
	return b, ok && (b.TakeIf == 0 || b.TakeIf == 1)
}

// ReturnWordRegister proves the data dependency of a stack relocation.
// The caller must still witness the incoming frame and check intervening
// stores at runtime. Restrict S to a different, full-width source.
func ReturnWordRegister(pull, reset, push, exit []Op) (Reg, bool) {
	if len(reset) != 1 || len(exit) != 1 {
		return "", false
	}
	a, ok := CallStackOp(pull)
	b, valid := CallStackOp(push)
	tr, t := reset[0].(Transfer)
	ret, r := exit[0].(Return)
	if !ok || !valid || !a.Pull || b.Pull || a.Width != 2 || b.Width != 2 || a.Reg != b.Reg ||
		!t || tr.Destination != S || !r || ret.Long || ret.Interrupt {
		return "", false
	}
	return a.Reg, a.Reg == A && tr.Source == X || (a.Reg == X || a.Reg == Y) && tr.Source == A
}

// FixedZeroStore describes a statically addressed zero store. Its physical
// mapping and aliases still depend on the caller's live D and DB registers.
func FixedZeroStore(ins []Op) (Write, bool) {
	f, ok := StoreFacts(ins)
	s := f.Write.Seg
	return f.Write, ok && f.Immediate && f.Literal.Value == 0 && s.Bank == nil && s.Index == nil && s.AddressParameter == nil &&
		(s.Kind == Direct && s.Offset <= 255 || s.Kind == AbsoluteBank && s.Offset <= 65535)
}

// StoredValue is a direct store, or a load forwarded into a store. A
// two-instruction sequence connects through the register, never the local
// SSA IDs. A fused sequence must use exactly the loaded value.
type StoredValue struct {
	Write     Write
	Reg       Reg
	Literal   ConstI
	Immediate bool
	Load      LoadFact
	Loaded    bool
	Count     int
}

func StoredValueFacts(code [][]Op) (StoredValue, bool) {
	if len(code) == 0 || len(code[0]) < 2 {
		return StoredValue{}, false
	}
	ops := code[0]
	if f, ok := StoreFacts(ops); ok {
		return StoredValue{Write: f.Write, Reg: f.Source.Reg, Literal: f.Literal, Immediate: f.Immediate, Count: 1}, f.Immediate || IsGeneralRegister(f.Source.Reg)
	}
	var w Write
	count := 1
	if last, fused := ops[len(ops)-1].(Write); fused {
		w = last
		ops = ops[:len(ops)-1]
	} else {
		count = 2
	}
	load, ok := LoadFacts(ops)
	dst := load.Destination
	if !ok || !IsGeneralRegister(dst.Reg) {
		return StoredValue{}, false
	}
	if count == 2 {
		if len(code) < 2 {
			return StoredValue{}, false
		}
		store, ok := StoreFacts(code[1])
		if !ok || store.Immediate || store.Source.Reg != dst.Reg {
			return StoredValue{}, false
		}
		w = store.Write
	} else if w.Src != dst.Src {
		return StoredValue{}, false
	}
	width := load.Read.Width
	if load.Immediate {
		width = load.Literal.Width
	}
	if width != w.Width || dst.Width != 0 && dst.Width != width {
		return StoredValue{}, false
	}
	return StoredValue{Write: w, Reg: dst.Reg, Literal: load.Literal, Immediate: load.Immediate, Load: load, Loaded: true, Count: count}, true
}
