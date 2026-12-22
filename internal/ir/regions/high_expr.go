package regions

import "github.com/DerrickGold/snesrecomp-go/internal/ir"

// ExpressionBlock is an ordered DAG. References are zero-based indices into
// Values. A store or a load always gets its own node. Registers can forward
// values between instructions, but the guest's temporary IDs cannot. Opaque
// nodes cut every dependency. This describes scalar dataflow given the
// decoded widths, subject to the normal bus and observer checks in lowering.
type ExpressionBlock struct {
	Node   int
	Values []Expression
}

// Width is in bytes. Instruction and Operation address the source within
// Graph.Nodes[Node].Body even if several guest instructions were fused.
// ADC and SBC include carry and decimal-mode inputs after the two operands.
// A flag projection refers to its producing operation, including its width
// and inputs. Store arguments are the value followed by the optional index.
type Expression struct {
	Instruction, Operation int
	Op                     string
	Width                  int
	Reg                    ir.Reg     `json:",omitempty"`
	Immediate              int        `json:",omitempty"`
	Args                   []int      `json:",omitempty"`
	Address                *ir.SegRef `json:",omitempty"`
}

type expressions struct {
	ExpressionBlock
	ins, op int
	m, x    uint8
	reg     map[ir.Reg]int
}

func (b *expressions) add(v Expression) int {
	v.Instruction, v.Operation = b.ins, b.op
	b.Values = append(b.Values, v)
	return len(b.Values) - 1
}

func (b *expressions) input(r ir.Reg) int {
	if id, ok := b.reg[r]; ok {
		return id
	}
	w := 1
	if ir.IsGeneralRegister(r) {
		w = 2
	}
	id := b.add(Expression{Op: "input", Reg: r, Width: w})
	b.reg[r] = id
	return id
}

func (b *expressions) width(r ir.Reg) int { return ir.RegisterWidth(r, b.m, b.x) }

func (b *expressions) assign(r ir.Reg, w, id int) {
	f, ok := ir.WriteFacts(r, w, b.m, b.x)
	if !ok {
		b.add(Expression{Op: "opaque"})
		clear(b.reg)
		return
	}
	// A byte index write zero-extends. A byte accumulator write instead
	// takes the previous high byte as its second operand.
	args := []int{id}
	if f.KeepsHigh {
		args = append(args, b.input(r))
	}
	b.reg[r] = b.add(Expression{Op: "assign", Width: f.Width, Reg: r, Args: args})
}

// flags adds a projection for each arithmetic flag the operation defines.
func (b *expressions) flags(id int, defined ir.FieldSet) {
	for _, r := range []ir.Reg{ir.N, ir.ZF, ir.C, ir.V} {
		if defined&ir.RegisterFields(r, b.m) != 0 {
			b.reg[r] = b.add(Expression{Op: "flag", Reg: r, Width: 1, Args: []int{id}})
		}
	}
}

func (b *expressions) memory(op string, s ir.SegRef, w int, args ...int) int {
	if s.Index != nil {
		args = append(args, b.input(*s.Index))
	}
	return b.add(Expression{Op: op, Address: &s, Width: w, Args: args})
}

// Block materializes one block on demand. A report read back from JSON has
// no instruction bodies and therefore cannot be used as proof input.
func (p *Program) Block(id int) *ExpressionBlock {
	return p.block(id, false)
}

// Only the arithmetic report can follow explicit CLD/SED. Keep the
// original opaque effect for proofs relying on a binary-mode entry guard.
func (p *Program) block(id int, decimalFlags bool) *ExpressionBlock {
	if p.graph == nil || id < 0 || id >= len(p.graph.Nodes) {
		return nil
	}
	n := &p.graph.Nodes[id]
	if n.Body == nil {
		return nil
	}
	b := expressions{ExpressionBlock: ExpressionBlock{Node: id}, m: n.Start.M, x: n.Start.X, reg: make(map[ir.Reg]int)}
	for i, ops := range n.Body {
		b.ins, b.op = i, 0
		if c, ok := single[ir.CondBranch](ops); ok {
			if _, ok := ir.RegionFlagUse(c); ok {
				b.add(Expression{Op: "branch", Reg: c.Flag, Immediate: c.TakeIf, Args: []int{b.input(c.Flag)}})
				continue
			}
		}
		if f, ok := single[ir.SetFlag](ops); decimalFlags && ok && f.Flag == ir.DF && (f.Value == 0 || f.Value == 1) {
			b.instruction(ops)
			continue
		}
		e, ok := ir.MemoryInstruction(ops, b.m, b.x)
		if !ok {
			b.add(Expression{Op: "opaque"})
			clear(b.reg)
			continue
		}
		b.instruction(ops)
		b.m = e.NextM
	}
	return &b.ExpressionBlock
}

func (b *expressions) instruction(ops []ir.Op) {
	val := make(map[ir.Value]int)
	for i, raw := range ops {
		b.op = i
		// Which flags it reads and defines is the same for every consumer.
		fx, known := ir.FieldEffects(raw, b.m, b.x)
		switch v := raw.(type) {
		case ir.ConstI:
			val[v.Out] = b.add(Expression{Op: "const", Width: v.Width, Immediate: int(v.Value)})
		case ir.ReadReg:
			val[v.Out] = b.input(v.Reg)
		case ir.WriteReg:
			b.assign(v.Reg, v.Width, val[v.Src])
		case ir.Read:
			val[v.Out] = b.memory("load", v.Seg, v.Width)
		case ir.Write:
			b.memory("store", v.Seg, v.Width, val[v.Src])
		case ir.IncMem:
			old := b.memory("load", v.Seg, v.Width)
			result := b.add(Expression{Op: "increment", Width: v.Width, Immediate: v.Delta, Args: []int{old}})
			b.memory("store", v.Seg, v.Width, result)
			b.flags(result, fx.Def)
		case ir.IncReg:
			result := b.add(Expression{Op: "increment", Width: b.width(v.Reg), Immediate: v.Delta, Args: []int{b.input(v.Reg)}})
			b.assign(v.Reg, 0, result)
			b.flags(result, fx.Def)
		case ir.Transfer:
			t, ok := ir.TransferFacts(v, b.m, b.x)
			if !ok {
				b.add(Expression{Op: "opaque"})
				clear(b.reg)
				return
			}
			result := b.add(Expression{Op: "transfer", Width: t.Width, Args: []int{b.input(v.Source)}})
			b.assign(v.Destination, t.Width, result)
			b.flags(result, fx.Def)
		case ir.Alu:
			args := []int{val[v.LHS], val[v.RHS]}
			alu, ok := ir.ALUFacts(v.Kind)
			if !ok || !known {
				b.add(Expression{Op: "opaque"})
				clear(b.reg)
				return
			}
			if alu.CarryIn {
				args = append(args, b.input(ir.C))
			}
			if alu.Decimal {
				args = append(args, b.input(ir.DF))
			}
			result := b.add(Expression{Op: string(v.Kind), Width: v.Width, Args: args})
			if v.Out != nil {
				val[*v.Out] = result
			}
			b.flags(result, fx.Def)
		case ir.Shift:
			args := []int{val[v.Src]}
			if fx.Use&ir.FieldC != 0 {
				args = append(args, b.input(ir.C))
			}
			val[v.Out] = b.add(Expression{Op: string(v.Kind), Width: v.Width, Immediate: 1, Args: args})
			b.flags(val[v.Out], fx.Def)
		case ir.ShiftRun:
			result := b.add(Expression{Op: string(v.Kind), Width: v.Width, Immediate: v.Count, Args: []int{b.input(ir.A)}})
			b.assign(ir.A, v.WriteWidth, result)
			b.flags(result, fx.Def)
		case ir.SetFlag:
			b.reg[v.Flag] = b.add(Expression{Op: "const", Width: 1, Reg: v.Flag, Immediate: v.Value})
		case ir.SetNZ:
			result := b.add(Expression{Op: "nz", Width: v.Width, Args: []int{val[v.Src]}})
			b.flags(result, fx.Def)
		case ir.BitTest:
			result := b.add(Expression{Op: "bit", Width: v.Width, Args: []int{b.input(ir.A), val[v.Operand]}})
			b.flags(result, fx.Def)
		case ir.ExchangeAccumulatorBytes:
			result := b.add(Expression{Op: "swap", Width: 2, Args: []int{b.input(ir.A)}})
			b.assign(ir.A, 2, result)
			b.flags(b.add(Expression{Op: "nz", Width: 1, Args: []int{result}}), fx.Def)
		case ir.Nop:
		default:
			b.add(Expression{Op: "opaque"})
			clear(b.reg)
		}
	}
}
