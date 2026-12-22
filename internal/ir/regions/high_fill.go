package regions

import (
	"github.com/DerrickGold/snesrecomp-go/internal/ir"
	"github.com/DerrickGold/snesrecomp-go/internal/ir/value"
)

// FillPlan contracts one invariant store followed by a counted index step.
// The traversal owns the full address and induction proofs. A positive step
// ends in a compare, a negative step tests the final decrement directly.
type FillPlan struct {
	Kind                 ir.SegKind
	Index, Flag          ir.Reg
	Source               ir.Reg `json:",omitempty"`
	Value, Offset, Limit uint32
	Step, Width          int
}

// Fill requires a complete memory plan for the same single-entry loop.
// Use the original expression graph since liveness can erase flag updates
// or shorten the terminal comparison before the final window is computed.
func (g *Program) Fill(p *StatePlan) *FillPlan {
	if g == nil || g.graph == nil || p == nil || p.Kind != "loop" || p.Memory == nil ||
		p.Memory.Stores != 1 || p.Memory.Reads != 0 || p.Memory.Counter != nil || p.Memory.Countdown != nil || len(p.Memory.Pointers) != 0 ||
		p.Traversal == nil || p.Traversal.Index == nil || len(p.Traversal.Entry) != 1 || len(p.Traversal.Iteration) != 0 ||
		p.Addresses == nil || !p.Addresses.NoRetry || len(p.Blocks) != 1 || len(p.Exits) != 1 ||
		p.StackBytes != 0 || p.Calls != 0 || p.Binary {
		return nil
	}
	b := &p.Blocks[0]
	if b.Node != p.Header || b.Branch == nil || b.Branch.TakeIf != 0 || b.Next != Leave || b.Taken != 0 ||
		p.Header < 0 || p.Header >= len(g.graph.Nodes) {
		return nil
	}
	n := &g.graph.Nodes[p.Header]
	if n.Start != p.Root || n.Owner != p.Owner || n.Last != (ir.HandlerKey{Address: b.Last, M: p.Root.M, X: p.Root.X}) ||
		len(n.Next) != 2 || n.Next[0] != p.Exit || n.Next[1] != p.Header || len(n.Body) < 3 {
		return nil
	}
	for i := range g.Loops {
		l := &g.Loops[i]
		if l.Header != p.Header || l.Latch != l.Header || len(l.Members) != 1 || len(l.Views) != 1 ||
			l.Induction == nil || *l.Induction != *p.Traversal.Index || l.Effects.Unknown || l.Effects.Stack || l.Effects.ReadMemory {
			continue
		}
		return g.fillLoop(n, l, p)
	}
	return nil
}

func (g *Program) fillLoop(n *Node, l *StructuredLoop, p *StatePlan) *FillPlan {
	v, w := l.Views[0], p.Traversal.Entry[0]
	if !w.Write || w.High || len(v.Fields) != 1 || v.Index != l.Index || v.Stride != l.Step ||
		v.Fields[0].Writes != 1 || v.Fields[0].Reads != 0 || len(n.Body[0]) != 2 {
		return nil
	}
	f := &FillPlan{Index: l.Index, Step: l.Step, Flag: p.Blocks[0].Branch.Flag, Width: v.Fields[0].Width, Kind: w.Kind, Offset: w.First}
	// WorkRAM windows include the bank offset for explicit long stores.
	switch w.Kind {
	case ir.Direct, ir.WorkRAM:
	case ir.AbsoluteBank:
		if !p.CheckDB {
			return nil
		}
	default:
		return nil
	}
	exprs := g.Block(l.Header)
	if exprs == nil {
		return nil
	}
	// The first instruction must store an unchanged input or a literal.
	// A store of the cursor itself is a ramp rather than a fill.
	for _, e := range exprs.Values {
		if e.Op != "store" {
			continue
		}
		if e.Instruction != 0 || len(e.Args) != 2 || e.Width != f.Width {
			return nil
		}
		src, index := exprs.Values[e.Args[0]], exprs.Values[e.Args[1]]
		if index.Op != "input" || index.Reg != f.Index {
			return nil
		}
		switch src.Op {
		case "input":
			if src.Reg == f.Index || !ir.IsGeneralRegister(src.Reg) {
				return nil
			}
			f.Source = src.Reg
		case "const":
			// ConstI narrows to its own type before a possibly wider store.
			f.Value = uint32(src.Immediate) & value.Mask(src.Width)
		default:
			return nil
		}
		return f.proveLatch(n, l, w)
	}
	return nil
}

func (f *FillPlan) proveLatch(n *Node, l *StructuredLoop, w TraversalWindow) *FillPlan {
	end := len(n.Body) - 1
	if f.Step > 0 {
		limit, reg, ok := immediateALU(n.Body[end-1], ir.Compare)
		if !ok || reg != f.Index || (f.Flag != ir.C && f.Flag != ir.ZF) ||
			w.Index != "" || w.End != w.First+uint32(f.Width)+l.Induction.Max {
			return nil
		}
		f.Limit = limit
		end--
	} else if f.Step >= 0 || (f.Flag != ir.N && f.Flag != ir.ZF) ||
		w.Index != f.Index || w.End != w.First+uint32(f.Width) {
		return nil
	}
	// The induction proof permits unrelated computation before the latch.
	// Here every remaining operation must belong to that cursor update.
	for _, ins := range n.Body[1:end] {
		op, ok := single[ir.IncReg](ins)
		if !ok || op.Reg != f.Index {
			return nil
		}
	}
	return f
}
