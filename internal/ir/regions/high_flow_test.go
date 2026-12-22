package regions

import (
	"math/rand"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// wordMachine runs the few 16-bit operations of the graphs below.
type wordMachine struct {
	reg     map[ir.Reg]uint16
	n, z, c bool
	loaded  func(instruction int, x uint16)
	random  func() uint16
}

func (w *wordMachine) run(i int, ins []ir.Op) {
	nz := func(v uint16) { w.n, w.z = v >= 0x8000, v == 0 }
	switch op := ins[0].(type) {
	case ir.SetFlag:
		w.c = op.Value == 1
	case ir.IncReg:
		w.reg[op.Reg] += uint16(op.Delta)
		nz(w.reg[op.Reg])
	case ir.Transfer:
		w.reg[op.Destination] = w.reg[op.Source]
		nz(w.reg[op.Destination])
	case ir.ShiftRun:
		w.c = w.reg[ir.A]>>(op.Count-1)&1 == 1
		w.reg[ir.A] >>= op.Count
		nz(w.reg[ir.A])
	case ir.Read:
		w.loaded(i, w.reg[ir.X])
		w.reg[ir.A] = w.random()
		nz(w.reg[ir.A])
	case ir.ConstI:
		f, ok := ir.ImmediateFacts(ins)
		if !ok {
			w.reg[ins[1].(ir.WriteReg).Reg] = uint16(op.Value)
			nz(uint16(op.Value))
			return
		}
		a, b, carry := uint32(w.reg[f.Reg.Reg]), f.Literal.Value, uint32(0)
		if w.c {
			carry = 1
		}
		switch f.ALU.Kind {
		case ir.And:
			a &= b
		case ir.Xor:
			a ^= b
		case ir.Compare:
			w.c = a >= b
			nz(uint16(a - b))
			return
		case ir.Sub:
			b = ^b & 0xffff
			fallthrough
		case ir.Add:
			a += b + carry
			w.c = a > 0xffff
		}
		w.reg[f.Reg.Reg] = uint16(a)
		nz(uint16(a))
	}
}

// Diamonds, loops and jumps into the middle of either, against execution. A
// bound must hold for every index the machine really gets to a load with.
func TestIndexBoundsAgainstExecution(t *testing.T) {
	r := rand.New(rand.NewSource(21))
	literals := []uint32{0, 1, 2, 7, 0xff, 0x100, 0x1ff, 0x7fff, 0x8000, 0xfffe, 0xffff}
	regs := []ir.Reg{ir.A, ir.X, ir.X, ir.Y}
	bounded, reached := 0, 0
	for range 1500 {
		n := 2 + r.Intn(4)
		var blocks []Block
		for i := range n {
			b := block(0x8000 + uint32(i)*0x40)
			b.Body = nil
			for range 1 + r.Intn(4) {
				c, reg := literals[r.Intn(len(literals))], regs[r.Intn(len(regs))]
				var ins []ir.Op
				switch r.Intn(9) {
				case 0, 1:
					ins = highLoad()
				case 2:
					ins = highALU([]ir.AluKind{ir.And, ir.And, ir.Xor}[r.Intn(3)], c)
				case 3:
					ins = highALU([]ir.AluKind{ir.Add, ir.Sub}[r.Intn(2)], c)
				case 4:
					ins = []ir.Op{ir.SetFlag{Flag: ir.C, Value: r.Intn(2)}}
				case 5:
					ins = []ir.Op{ir.IncReg{Reg: reg, Delta: 1 - 2*r.Intn(2)}}
				case 6:
					ins = []ir.Op{ir.ShiftRun{Kind: ir.LSR, Width: 2, Count: 1 + r.Intn(9)}}
				case 7:
					ins = []ir.Op{ir.ConstI{Value: c, Width: 2, Out: ir.Value{ID: 1}}, ir.WriteReg{Reg: reg, Src: ir.Value{ID: 1}}, ir.SetNZ{Src: ir.Value{ID: 1}, Width: 2}}
				default:
					ins = []ir.Op{ir.Transfer{Source: ir.A, Destination: ir.X}}
				}
				b.Body = append(b.Body, ins)
			}
			if r.Intn(2) == 0 {
				b.Body = append(b.Body, highCompare(regs[r.Intn(len(regs))], literals[r.Intn(len(literals))], 2))
			}
			b.Body = append(b.Body, []ir.Op{ir.CondBranch{Flag: []ir.Reg{ir.C, ir.C, ir.ZF, ir.N}[r.Intn(4)], TakeIf: r.Intn(2)}})
			b.PCs = make([]uint32, len(b.Body))
			for j := range b.PCs {
				b.PCs[j] = b.Start.Address + uint32(j)
			}
			blocks = append(blocks, b)
		}
		u := unit(append(blocks, ret(0x9000, false))...)
		for i := range n {
			link(u, i, i+1, ir.FlowNext)
			link(u, i, r.Intn(n+1), ir.FlowTaken)
		}
		g := discover(t, u)
		p := g.Lift()
		bounds := p.IndexBounds(p.Functions[0].Members, 0)
		bounded += len(bounds)
		for range 12 {
			at := 0
			m := wordMachine{reg: map[ir.Reg]uint16{}, c: r.Intn(2) == 1}
			m.random = func() uint16 {
				return uint16(literals[r.Intn(len(literals))]) + uint16(r.Intn(3))
			}
			for _, reg := range regs {
				m.reg[reg] = m.random()
			}
			m.loaded = func(i int, x uint16) {
				if limit, ok := bounds[[2]int{at, i}]; ok {
					reached++
					if uint32(x) > limit {
						t.Fatalf("X=%04x above %04x at %d:%d of %+v", x, limit, at, i, u.Blocks)
					}
				}
			}
			for range 60 {
				node := &g.Nodes[at]
				b, ok := node.localBranch()
				if !ok {
					break
				}
				for i, ins := range node.Body[:len(node.Body)-1] {
					m.run(i, ins)
				}
				edge := 0
				if b.FlagOn(true) == map[ir.Reg]bool{ir.C: m.c, ir.ZF: m.z, ir.N: m.n}[b.Flag] {
					edge = 1
				}
				at = node.Next[edge]
			}
		}
	}
	if bounded == 0 || reached == 0 {
		t.Fatal("no bound was ever put to the test")
	}
}

// Both arms of a diamond and every trip around a loop add their bits.
func TestLookupProofJoinsPaths(t *testing.T) {
	y := ir.Y
	set := func(v uint32) [][]ir.Op {
		return [][]ir.Op{{ir.ConstI{Value: v, Width: 2, Out: ir.Value{ID: 1}}, ir.WriteReg{Reg: y, Src: ir.Value{ID: 1}}}}
	}
	read := [][]ir.Op{{ir.Read{Seg: ir.SegRef{Kind: ir.DPIndirect, Offset: 4, Index: &y}, Width: 2, Out: ir.Value{ID: 1}}, ir.WriteReg{Reg: ir.A, Src: ir.Value{ID: 1}}}}
	step := append(append([][]ir.Op{}, read...), []ir.Op{ir.IncReg{Reg: y, Delta: 1}})
	unknown := [][]ir.Op{{ir.Transfer{Source: ir.A, Destination: y}}}
	for _, c := range []struct {
		name        string
		left, right [][]ir.Op
		tail        [][]ir.Op
		loop        int
		want        bool
	}{
		{"both arms fit", set(0x1000), set(0x0fff), read, -1, true},
		{"one arm is too far", set(0x1000), set(0x2000), read, -1, false},
		{"one arm is unknown", set(0x1000), unknown, read, -1, false},
		{"the loop keeps its index", set(1), set(2), read, 3, true},
		{"the loop moves its index", set(1), set(2), step, 3, false},
	} {
		p := &LookupPlan{LookupChain: LookupChain{Bank: 0x7f, DPBytes: 16}, Blocks: []LookupBlock{
			{Next: 1, Taken: 2}, {Body: c.left, Next: 3, Taken: -1}, {Body: c.right, Next: 3, Taken: -1}, {Body: c.tail, Next: -1, Taken: c.loop}}}
		if got := p.prove(); got != c.want {
			t.Errorf("%s: %v", c.name, got)
		}
	}
}

// A scatter value has no carry, so ADC and SBC must be modular.
func TestScatterArithmeticNeedsItsCarry(t *testing.T) {
	for _, kind := range []ir.AluKind{ir.Add, ir.Sub} {
		plain, _ := ir.ModularCarry(kind)
		for _, carry := range []int{0, 1} {
			u := scatterFixture()
			b := &u.Blocks[2]
			b.Body = append([][]ir.Op{b.Body[0], {ir.SetFlag{Flag: ir.C, Value: carry}}, highALU(kind, 5)}, b.Body[1:]...)
			b.PCs = make([]uint32, len(b.Body))
			if s := discover(t, u).Lift().Scatter(0); (s != nil) != (carry == plain) {
				t.Errorf("%s with carry %d: %+v", kind, carry, s)
			}
		}
	}
	// One arm of the diamond leaves nothing known in A, the other a record.
	u := scatterFixture()
	u.Blocks[1].Body = append(u.Blocks[1].Body, []ir.Op{ir.ExchangeAccumulatorBytes{}})
	if s := discover(t, u).Lift().Scatter(0); s != nil {
		t.Errorf("translated an unknown operand: %+v", s)
	}
}
