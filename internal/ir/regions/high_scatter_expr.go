package regions

import "github.com/DerrickGold/snesrecomp-go/internal/ir"

func (b *scatterBuilder) intern(v ScatterValue) int {
	if id := b.ids[v]; id != 0 {
		return id
	}
	id := len(b.Values)
	b.Values = append(b.Values, v)
	b.ids[v] = id
	return id
}

func (b *scatterBuilder) literal(n uint32) int {
	return b.intern(ScatterValue{Op: "const", Immediate: n & 65535})
}

func (b *scatterBuilder) not(a int) int {
	if v := b.Values[a]; v.Op == "not" {
		return v.A
	}
	return b.intern(ScatterValue{Op: "not", A: a})
}

func (b *scatterBuilder) and(a, c int) int {
	if a == b.one {
		return c
	}
	return b.intern(ScatterValue{Op: "both", A: a, B: c})
}

func (b *scatterBuilder) merge(s, t scatterState) scatterState {
	join := func(a, c int) int {
		if a == c {
			return a
		}
		if a == 0 || c == 0 {
			return 0
		}
		return b.intern(ScatterValue{Op: "select", A: s.path, B: a, C: c})
	}
	for _, r := range []ir.Reg{ir.A, ir.X, ir.C, ir.ZF} {
		s.reg[r] = join(s.reg[r], t.reg[r])
	}
	for _, off := range b.fields {
		s.page[off] = join(s.page[off], t.page[off])
	}
	if b.Values[s.path].Op == "not" && b.Values[s.path].A == t.path || b.Values[t.path].Op == "not" && b.Values[t.path].A == s.path {
		s.path = b.one
	} else {
		s.path = b.intern(ScatterValue{Op: "either", A: s.path, B: t.path})
	}
	return s
}

// Only positive, constant cursor advances are allowed. A read through
// the temporary counter cannot masquerade as an output cursor update.
func (b *scatterBuilder) index(id int) (uint32, bool) {
	var delta uint32
	for id != b.x {
		v := b.Values[id]
		if v.Op != "add" || b.Values[v.B].Op != "const" {
			return 0, false
		}
		delta += b.Values[v.B].Immediate
		if delta >= 0x2000 {
			return 0, false
		}
		id = v.A
	}
	return delta, true
}

func (b *scatterBuilder) store(s *scatterState, a ir.SegRef, value, index int, final bool) bool {
	w := ScatterWrite{Value: value, Guard: s.path, Offset: a.Offset}
	switch {
	case a.Kind == ir.Direct && a.Index == nil:
		w.Base = "direct"
		s.page[a.Offset] = value
	case a.Kind == ir.AbsoluteBank && a.Index == nil && a.Offset == b.Slot && final && !b.counterUpdated:
		if b.Values[value] != (ScatterValue{Op: "add", A: b.slot, B: b.one}) {
			return false
		}
		w.Base = "counter"
		b.counterUpdated = true
	case a.Kind == ir.AbsoluteBank && a.Index != nil && *a.Index == ir.X:
		if index == b.slot {
			w.Base = "slot"
			b.firstSlot = min(b.firstSlot, w.Offset)
			b.endSlot = max(b.endSlot, w.Offset+2)
		} else {
			delta, ok := b.index(index)
			if !ok {
				return false
			}
			w.Base = "x"
			w.Offset += delta
			b.firstX = min(b.firstX, w.Offset)
			b.endX = max(b.endX, w.Offset+2)
		}
	default:
		return false
	}
	b.Writes = append(b.Writes, w)
	return true
}

// Translate the lifted, instruction-local DAG into iteration-wide values.
// Unknown producers stop the proof if consumed, including after a join.
// PHX/PLX can forward only a balanced, nonaliased word in the same block.
func (b *scatterBuilder) translate(s *scatterState, n *Node, block *ExpressionBlock, cut int, final bool) bool {
	val := make([]int, len(block.Values))
	saved := 0
	for i, e := range block.Values {
		if e.Instruction >= cut {
			break
		}
		var a, c int
		if len(e.Args) > 0 {
			a = val[e.Args[0]]
		}
		if len(e.Args) > 1 {
			c = val[e.Args[1]]
		}
		if e.Width != 2 && e.Op != "opaque" && e.Op != "flag" && !(e.Width == 1 && (e.Op == "input" || e.Op == "const" && e.Reg == ir.C)) {
			return false
		}
		switch e.Op {
		case "opaque":
			op, ok := ir.CallStackOp(n.Body[e.Instruction])
			if !ok || op.Reg != ir.X || op.Width != 2 {
				return false
			}
			if op.Pull {
				if saved == 0 {
					return false
				}
				s.reg[ir.X], saved = saved, 0
				s.reg[ir.ZF] = 0
			} else {
				if saved != 0 || s.reg[ir.X] == 0 {
					return false
				}
				saved = s.reg[ir.X]
				b.Writes = append(b.Writes, ScatterWrite{Base: "stack", Value: saved, Guard: s.path})
			}
			continue
		case "input":
			switch e.Reg {
			case ir.DF:
				val[i] = b.zero
			case ir.Y:
				val[i] = b.intern(ScatterValue{Op: "y"})
			default:
				val[i] = s.reg[e.Reg]
			}
		case "const":
			val[i] = b.literal(uint32(e.Immediate))
			if e.Reg != "" {
				s.reg[e.Reg] = val[i]
			}
		case "assign":
			if e.Reg != ir.A && e.Reg != ir.X {
				return false
			}
			s.reg[e.Reg], val[i] = a, a
		case "flag":
			source := block.Values[e.Args[0]]
			switch e.Reg {
			case ir.C:
				if source.Op == "cmp" {
					val[i] = a
				}
			case ir.ZF:
				if source.Op != "cmp" && a != 0 {
					val[i] = b.intern(ScatterValue{Op: "not", A: a})
				}
			}
			s.reg[e.Reg] = val[i]
			continue
		case "load":
			addr := e.Address
			switch {
			case addr.Kind == ir.Direct && addr.Index == nil:
				val[i] = s.page[addr.Offset]
			case addr.Kind == ir.AbsoluteBank && addr.Index == nil && addr.Offset == b.Slot && !b.counterUpdated:
				val[i] = b.slot
			case addr.Kind == ir.AbsoluteBank && addr.Index != nil && *addr.Index == ir.Y:
				val[i] = b.intern(ScatterValue{Op: "record", Immediate: addr.Offset})
			default:
				return false
			}
		case "store":
			if a == 0 || !b.store(s, *e.Address, a, c, final) {
				return false
			}
			continue
		case "nz":
			val[i] = a
		case "increment":
			val[i] = b.intern(ScatterValue{Op: "add", A: a, B: b.literal(uint32(e.Immediate))})
		case "lsr", "asl":
			val[i] = b.intern(ScatterValue{Op: e.Op, A: a, B: b.literal(uint32(e.Immediate))})
		case "add", "sub", "cmp", "and", "or", "xor":
			if a == 0 || c == 0 {
				return false
			}
			fx, ok := ir.ALUFacts(ir.AluKind(e.Op))
			if !ok {
				return false
			}
			if fx.CarryIn {
				// A scatter value has no carry operand.
				plain, ok := ir.ModularCarry(ir.AluKind(e.Op))
				if !ok || len(e.Args) != 4 || val[e.Args[2]] != b.literal(uint32(plain)) || val[e.Args[3]] != b.zero {
					return false
				}
			}
			val[i] = b.intern(ScatterValue{Op: e.Op, A: a, B: c})
		default:
			return false
		}
		if val[i] == 0 {
			return false
		}
	}
	return saved == 0
}
