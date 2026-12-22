package regions

import (
	"slices"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
	"github.com/DerrickGold/snesrecomp-go/internal/ir/value"
)

// LookupPlan retains the exact control flow and operand order. In contrast
// to the structural inventory, it proves the bounds on every iteration,
// including the rollover path and partial direct-page writes.
type LookupPlan struct {
	Selection *LookupSelection
	LookupChain
	Guards  []uint32 // byte offsets whose top three bits must be clear
	Blocks  []LookupBlock
	Return  ir.Return
	FinalPC uint32
}
type LookupBlock struct {
	Body        [][]ir.Op
	M, X        byte
	Next, Taken int
	Branch      *ir.CondBranch
}

// LookupSelection identifies a proven variant separately from structural
// matches. Only emitted entries receive a helper name. Several variants
// can share a single helper.
type LookupSelection struct {
	Owner  int
	Guards []uint32 `json:",omitempty"`
	Helper string   `json:",omitempty"`
}

func (g *Graph) LookupPlans() map[ir.HandlerKey]*LookupPlan {
	g.LoweredLookups = nil
	out := map[ir.HandlerKey]*LookupPlan{}
	for id, n := range g.Nodes {
		if n.Owner != id || n.PDepth != 0 || n.PStack != 0 || len(n.Body) == 0 || !savedStatus(n.Body[0]) {
			continue
		}
		p := g.lookupChain(id)
		if p == nil {
			continue
		}
		if _, ok := ir.FullWorkRAMBank(p.Bank); !ok {
			continue
		}
		if plan := g.lowerLookup(p); plan != nil {
			plan.Selection = &LookupSelection{Owner: id, Guards: plan.Guards}
			g.LoweredLookups = append(g.LoweredLookups, plan.Selection)
			out[n.Start] = plan
		}
	}
	return out
}

func (g *Graph) lowerLookup(chain *LookupChain) *LookupPlan {
	p := &LookupPlan{LookupChain: *chain}
	for i, id := range p.Members {
		n := &g.Nodes[id]
		b := LookupBlock{Body: n.Body, M: n.Start.M, X: n.Start.X, Next: -1, Taken: -1}
		// The recognizer checked the saved-status and data-bank idiom. Move
		// only that prologue and epilogue into the shared helper.
		if i == len(p.Members)-1 {
			p.Return, _ = single[ir.Return](b.Body[len(b.Body)-1])
			if p.Return.Long || p.Return.Interrupt || p.Return.OwnFrameWord || n.Return != "rts" || len(n.Next) != 0 {
				return nil
			}
			p.FinalPC = n.Start.Address
			b.Body = b.Body[:len(b.Body)-3]
		} else {
			if len(n.Next) == 0 || len(n.Next) > 2 {
				return nil
			}
			b.Next = slices.Index(p.Members, n.Next[0])
			if b.Next <= 0 {
				return nil
			}
			if len(n.Next) == 2 {
				branch, ok := n.localBranch()
				if !ok || branch.Flag != ir.ZF {
					return nil
				}
				b.Taken = slices.Index(p.Members, n.Next[1])
				if b.Taken <= 0 {
					return nil
				}
				b.Branch = &branch
				b.Body = b.Body[:len(b.Body)-1]
			} else if _, ok := single[ir.Goto](b.Body[len(b.Body)-1]); ok {
				b.Body = b.Body[:len(b.Body)-1]
			}
		}
		if i == 0 {
			j := 1
			for ; j < len(b.Body); j++ {
				if _, ok := single[ir.PushEffectiveAddress](b.Body[j]); ok {
					break
				}
			}
			if j+2 > len(b.Body) {
				return nil
			}
			b.Body = append(slices.Clone(b.Body[1:j]), b.Body[j+2:]...)
		}
		for _, ins := range b.Body {
			if !ir.LookupInstruction(ins) {
				return nil
			}
		}
		p.Blocks = append(p.Blocks, b)
	}
	if p.prove() {
		return p
	}
	if p.Loop == nil {
		return nil
	}
	// Retry the proof with a bounded initial cell index. These guards
	// apply only to live inputs before the first indirect fetch. The loop
	// itself must maintain the bounds on every subsequent iteration.
	for _, ops := range g.Nodes[p.InputNode].Body {
		for _, op := range ops {
			if r, ok := op.(ir.Read); ok {
				if r.Seg.Kind == ir.DPIndirect {
					if len(p.Guards) > 0 && p.prove() {
						return p
					}
					return nil
				}
				if r.Seg.Kind == ir.Direct && r.Width == 2 && !slices.Contains(p.Guards, r.Seg.Offset+1) {
					p.Guards = append(p.Guards, r.Seg.Offset+1)
				}
			}
		}
	}
	return nil
}

// A bit is set if any incoming path may set it. Direct page is tracked
// per byte, so neither overlapping scratch words nor rollover stores can
// silently preserve a stale bound.
const (
	maskA = 257
	maskX = 258
	maskY = 259
)

type lookupMasks [260]value.Possible

func lookupSlot(r ir.Reg) int {
	switch r {
	case ir.X:
		return maskX
	case ir.Y:
		return maskY
	}
	return maskA
}
func (p *LookupPlan) prove() bool {
	if len(p.Blocks) == 0 || p.DPBytes > 257 {
		return false
	}
	ins := make([]lookupMasks, len(p.Blocks))
	seen := make([]bool, len(p.Blocks))
	seen[0] = true
	for i := 0; i < maskA; i++ {
		ins[0][i] = 0xff
	}
	for _, i := range p.Guards {
		if i >= p.DPBytes {
			return false
		}
		ins[0][i] = 0x1f
	}
	ins[0][maskA], ins[0][maskX], ins[0][maskY] = 0xffff, 0xffff, 0xffff
	for changed := true; changed; {
		changed = false
		for i, b := range p.Blocks {
			if !seen[i] {
				continue
			}
			out := ins[i]
			m, x := b.M, b.X
			for _, ops := range b.Body {
				if !out.transfer(ops, p, &m, &x) {
					return false
				}
			}
			for _, to := range []int{b.Next, b.Taken} {
				if to < 0 {
					continue
				}
				if p.Blocks[to].M != m || p.Blocks[to].X != x {
					return false
				}
				if !seen[to] {
					seen[to] = true
					changed = true
				}
				for j, v := range out {
					if both := ins[to][j].Join(v); both != ins[to][j] {
						ins[to][j] = both
						changed = true
					}
				}
			}
		}
	}
	return !slices.Contains(seen, false)
}

func (s *lookupMasks) transfer(ops []ir.Op, p *LookupPlan, m, x *byte) bool {
	values := map[ir.Value]value.Possible{}
	// The shared write rule on possible bits. The high byte of an index
	// is cleared by a narrow write, and that of A is kept.
	assign := func(f ir.RegisterWrite, v value.Possible) {
		v &= value.AnyBits(f.Width)
		if f.KeepsHigh {
			v |= s[lookupSlot(f.Reg)] & 0xff00
		}
		s[lookupSlot(f.Reg)] = v
	}
	write := func(r ir.Reg, w int, v value.Possible) bool {
		f, ok := ir.WriteFacts(r, w, *m, *x)
		if ok && ir.IsGeneralRegister(r) {
			assign(f, v)
			return true
		}
		return false
	}
	// Absolute indexed accesses must stay in the original bank. A carry
	// out of $7f by (dp),Y is safe only through the low $80 mirror.
	fits := func(seg ir.SegRef, w int) bool {
		if w < 1 || w > 2 || seg.Index != nil && *seg.Index != ir.X && *seg.Index != ir.Y {
			return false
		}
		switch seg.Kind {
		case ir.Direct:
			return seg.Index == nil && (value.Bounds{}).Fits(seg.Offset, w, p.DPBytes)
		case ir.AbsoluteBank:
			return seg.Index != nil && s[lookupSlot(*seg.Index)].Bounds().Fits(seg.Offset, w, 0x10000)
		case ir.DPIndirect:
			return seg.Index != nil && (value.Bounds{}).Fits(seg.Offset, 2, p.DPBytes) && (p.Bank == 0x7e || uint32(s[lookupSlot(*seg.Index)])+uint32(w) <= 0x2001)
		}
		return false
	}
	for _, v := range ops {
		switch op := v.(type) {
		case ir.RepFlags, ir.SepFlags:
			status, _ := ir.StatusFacts(op)
			if status.Mask&^0x31 != 0 {
				return false
			}
			*m, *x = status.Widths(*m, *x)
			if status.NarrowsIndex() {
				s[maskX], s[maskY] = s[maskX].Low(), s[maskY].Low()
			}
		case ir.Read:
			if !fits(op.Seg, op.Width) {
				return false
			}
			v := value.AnyBits(op.Width)
			if op.Seg.Kind == ir.Direct {
				i := op.Seg.Offset
				v = s[i]
				if op.Width == 2 {
					v |= s[i+1] << 8
				}
			}
			values[op.Out] = v
		case ir.Write:
			if !fits(op.Seg, op.Width) {
				return false
			}
			switch op.Seg.Kind {
			case ir.Direct:
				i := op.Seg.Offset
				s[i] = values[op.Src].Low()
				if op.Width == 2 {
					s[i+1] = values[op.Src].High()
				}
			case ir.AbsoluteBank:
				if p.Bank == 0x7e && op.Seg.Offset < 0x2000 {
					return false
				}
			default:
				return false
			}
		case ir.IncMem:
			if op.Seg.Kind != ir.Direct || op.Seg.Bank != nil || op.Seg.AddressParameter != nil || !fits(op.Seg, op.Width) {
				return false
			}
			for j := 0; j < op.Width; j++ {
				s[op.Seg.Offset+uint32(j)] = 255
			}
		case ir.ConstI:
			values[op.Out] = value.Possible(op.Value)
		case ir.ReadReg:
			values[op.Out] = s[lookupSlot(op.Reg)]
		case ir.WriteReg:
			if !write(op.Reg, op.Width, values[op.Src]) {
				return false
			}
		case ir.Transfer:
			f, ok := ir.TransferFacts(op, *m, *x)
			if !ok || !ir.IsGeneralRegister(op.Source) || !ir.IsGeneralRegister(op.Destination) {
				return false
			}
			assign(f.RegisterWrite, s[lookupSlot(op.Source)])
		case ir.IncReg:
			if !write(op.Reg, 0, 65535) {
				return false
			}
		case ir.ExchangeAccumulatorBytes:
			s[maskA] = s[maskA].Swap()
		case ir.Alu:
			switch op.Kind {
			case ir.And, ir.Or, ir.Add:
			default:
				return false
			}
			// The helper is only entered in binary mode.
			values[*op.Out] = ir.PossibleBits(op.Kind, op.Width, values[op.LHS], values[op.RHS], false)
		case ir.Shift:
			if op.Kind != ir.LSR {
				return false
			}
			values[op.Out] = ir.PossibleShift(op.Kind, op.Width, 1, values[op.Src])
		case ir.ShiftRun:
			if op.Kind != ir.LSR || op.Count < 1 {
				return false
			}
			if !write(ir.A, op.WriteWidth, ir.PossibleShift(op.Kind, op.Width, op.Count, s[maskA])) {
				return false
			}
		case ir.Nop, ir.SetNZ, ir.SetFlag:
		default:
			return false
		}
	}
	return true
}
