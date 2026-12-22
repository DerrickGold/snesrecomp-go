package regions

import (
	"maps"
	"slices"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// ScatterPlan describes one accepted record of a sentinel-terminated
// traversal. X advances through output fields and a second cursor lives in
// WRAM. Y advances through high-bank word records. Rejected records execute
// the original code, starting at Header with no speculative stores.
type ScatterPlan struct {
	Header, Exit                          int
	Members                               []int
	Instructions                          int
	InputStride, OutputStride, InputBytes int
	Slot, MaxX, MaxSlot, MaxD, MinS       uint32
	Sentinel                              uint32
	FinalPC, RepeatPC                     uint32
	Values                                []ScatterValue
	Bail                                  []int
	Writes                                []ScatterWrite
}

// Values index the acyclic expression list, with zero reserved for unknown.
// Operations are unsigned 16-bit, including subtraction and shifts. Conditions
// test for nonzero. "select" takes condition, true and false operands.
type ScatterValue struct {
	Op        string
	A, B, C   int
	Immediate uint32
}

// Writes are ordered. In particular adjacent word stores can overlap.
type ScatterWrite struct {
	Base         string
	Offset       uint32
	Value, Guard int
}

type scatterBuilder struct {
	*ScatterPlan
	ids                                     map[ScatterValue]int
	fields                                  []uint32
	endDP, firstX, endX, firstSlot, endSlot uint32
	x, slot, one, zero                      int
	counterUpdated                          bool
}

type scatterState struct {
	path int
	reg  map[ir.Reg]int
	page map[uint32]int
}

// Scatter builds a predicated expression graph for one complete iteration.
// Only the successful exit and the backedge may commit. The only other
// allowed exits are external conditional edges, handled by retrying the
// current record in the original implementation.
func (p *Program) Scatter(index int) *ScatterPlan {
	if p.graph == nil || index < 0 || index >= len(p.Loops) {
		return nil
	}
	l := &p.Loops[index]
	if l.Header < 0 || l.Latch < 0 || len(l.Calls) != 0 || !l.Effects.Stack || len(l.Members) > 64 || len(p.graph.Loops[index].Guards) != 0 {
		return nil
	}
	b := scatterBuilder{ScatterPlan: &ScatterPlan{Header: l.Header, Exit: -1, Members: l.Members}, ids: map[ScatterValue]int{}, firstX: 0x2000, firstSlot: 0x2000}
	if !b.layout(l.Views) {
		return nil
	}
	g := p.graph
	root, back := &g.Nodes[l.Header], &g.Nodes[l.Latch]
	if len(back.Next) != 1 || back.Next[0] != l.Header || len(back.Body) != 1 || len(back.External) != 0 {
		return nil
	}
	if _, ok := single[ir.Goto](back.Body[0]); !ok {
		return nil
	}
	b.RepeatPC = back.Start.Address
	// Removing one backedge must produce a DAG. Topological processing
	// guarantees both sides of each diamond contribute to every join.
	degree := map[int]int{}
	for _, id := range l.Members {
		degree[id] = 0
	}
	for _, id := range l.Members {
		n := &g.Nodes[id]
		if n.Owner != root.Owner || !sameStatus(root, n, true) || n.Start.M|n.Start.X|n.Last.M|n.Last.X != 0 ||
			n.StateBarrier || n.Boundary != "" || n.Exit.Opaque || n.Exit.Frame != ir.NoFrame || n.Exit.Indexed != nil || n.Site != nil || n.Return != "" || len(n.Body) == 0 {
			return nil
		}
		b.Instructions += len(n.Body)
		if id == l.Latch {
			continue
		}
		for _, to := range n.Next {
			if _, ok := degree[to]; ok {
				degree[to]++
			} else if b.Exit < 0 {
				b.Exit = to
			} else {
				return nil
			}
		}
	}
	if degree[l.Header] != 0 || degree[l.Latch] != 1 || b.Exit < 0 || b.Instructions > 512 {
		return nil
	}
	end := &g.Nodes[b.Exit]
	if end.Owner != root.Owner || !sameStatus(root, end, true) || end.Start.M|end.Start.X != 0 {
		return nil
	}
	b.Values = []ScatterValue{{}}
	b.zero = b.literal(0)
	b.one = b.literal(1)
	b.x = b.intern(ScatterValue{Op: "x"})
	b.slot = b.intern(ScatterValue{Op: "slot"})
	start := scatterState{path: b.one, reg: map[ir.Reg]int{ir.X: b.x}, page: map[uint32]int{}}
	for _, off := range b.fields {
		start.page[off] = b.intern(ScatterValue{Op: "direct", Immediate: off})
	}
	in := map[int]scatterState{l.Header: start}
	work := []int{l.Header}
	for i := 0; i < len(work); i++ {
		id := work[i]
		if id == l.Latch {
			continue
		}
		n := &g.Nodes[id]
		state := in[id]
		cut := len(n.Body)
		var branch ir.CondBranch
		switch {
		case len(n.Exit.Edges) == 2:
			c, ok := ir.BranchFacts(n.Body[cut-1])
			if !ok || (c.Flag != ir.ZF && c.Flag != ir.C) || n.Exit.Edges[0].Kind != ir.FlowNext || n.Exit.Edges[1].Kind != ir.FlowTaken || n.Exit.Edges[0].Target < 0 {
				return nil
			}
			branch = c
			cut--
		case len(n.Next) == 1 && len(n.External) == 0 && len(n.Exit.Edges) == 1:
			if _, ok := single[ir.Goto](n.Body[cut-1]); ok {
				cut--
			}
		default:
			return nil
		}
		last := slices.Contains(n.Next, b.Exit)
		if last {
			if len(n.Next) != 2 || n.Next[0] != l.Latch || n.Next[1] != b.Exit || branch.Flag != ir.ZF || branch.TakeIf != 1 || !b.tail(n.Body[:cut]) {
				return nil
			}
			b.FinalPC = n.Start.Address
			cut -= 6
		} else if slices.Contains(n.Next, l.Latch) {
			return nil
		}
		if !b.translate(&state, n, p.Block(id), cut, last) {
			return nil
		}
		taken := 0
		if last {
			delta, ok := b.index(state.reg[ir.X])
			if !ok || delta == 0 || delta >= 0x2000 || !b.counterUpdated {
				return nil
			}
			b.OutputStride = int(delta)
		} else if branch.Flag != "" {
			taken = state.reg[branch.Flag]
			if taken == 0 {
				return nil
			}
			if branch.TakeIf == 0 {
				taken = b.not(taken)
			}
			if len(n.External) != 0 {
				if len(n.External) != 1 || n.Exit.Edges[1].Target >= 0 || len(n.Next) != 1 {
					return nil
				}
				b.Bail = append(b.Bail, b.and(state.path, taken))
			}
		}
		for edge, to := range n.Next {
			if to == b.Exit {
				continue
			}
			next := state
			if !last && len(n.Next) == 2 {
				test := taken
				if edge == 0 {
					test = b.not(taken)
				}
				next.path = b.and(state.path, test)
				next.reg = maps.Clone(state.reg)
				next.page = maps.Clone(state.page)
			}
			if prev, ok := in[to]; ok {
				next = b.merge(next, prev)
			}
			in[to] = next
			degree[to]--
			if degree[to] == 0 {
				work = append(work, to)
			}
		}
	}
	if len(work) != len(l.Members) || b.endDP > b.firstX || b.endX > b.firstSlot || b.endSlot > b.Slot ||
		b.endDP == 0 || b.endX == 0 || b.endSlot == 0 || b.Slot > 0x1ffc || b.InputBytes == 0 {
		return nil
	}
	// Guard a fixed order of disjoint WRAM windows at runtime. Every
	// output write is checked, not merely the last field in source order.
	b.MaxD = b.firstX - b.endDP
	b.MaxX = b.firstSlot - b.endX
	b.MaxSlot = b.Slot - b.endSlot
	b.MinS = b.Slot + 3
	b.InputBytes = max(b.InputBytes, b.InputStride+2)
	return b.ScatterPlan
}

func (b *scatterBuilder) layout(views []DataView) bool {
	var fixed bool
	for _, v := range views {
		if v.Bank != nil {
			return false
		}
		for _, f := range v.Fields {
			off := v.Base + f.Offset
			if f.Width != 2 || off >= 0x2000 {
				return false
			}
			switch {
			case v.Kind == ir.Direct && v.Index == "":
				if off < b.endDP {
					return false
				} // partial word aliases
				b.endDP = off + 2
				b.fields = append(b.fields, off)
			case v.Kind == ir.AbsoluteBank && v.Index == ir.Y && f.Writes == 0:
				b.InputBytes = max(b.InputBytes, int(off)+2)
			case v.Kind == ir.AbsoluteBank && v.Index == ir.X && f.Reads == 0:
			case v.Kind == ir.AbsoluteBank && v.Index == "" && !fixed && f.Writes == 1:
				b.Slot, fixed = off, true
			default:
				return false
			}
		}
	}
	return fixed
}

// TYA, CLC, ADC #stride, TAY, LDA base,Y, CMP #sentinel. The preflight
// keeps Y in the upper half-bank and excludes unsigned wrap. The positive
// increment then cannot overflow signed 16-bit arithmetic either.
func (b *scatterBuilder) tail(ops [][]ir.Op) bool {
	if len(ops) < 6 {
		return false
	}
	t := ops[len(ops)-6:]
	from, ok := single[ir.Transfer](t[0])
	if !ok || from.Source != ir.Y || from.Destination != ir.A {
		return false
	}
	carry, ok := single[ir.SetFlag](t[1])
	if !ok || carry.Flag != ir.C {
		return false
	}
	add, ok := immediateOp(t[2], ir.Add)
	// Only a clear carry makes the addition a plain step of the literal.
	d, exact := add.Displacement(carry.Value)
	if !ok || !exact || add.Reg.Reg != ir.A || d <= 0 || d >= 0x2000 || uint32(d) != add.Literal.Value ||
		add.ALU.Width != 2 || add.ALU.Omit.Has(ir.V) || add.Destination.Width == 1 {
		return false
	}
	to, ok := single[ir.Transfer](t[3])
	if !ok || to.Source != ir.A || to.Destination != ir.Y || len(t[4]) != 3 {
		return false
	}
	load, ok := ir.LoadFacts(t[4])
	rd, wr := load.Read, load.Destination
	if !ok || load.Immediate || !load.NZ || rd.Width != 2 || rd.Seg.Kind != ir.AbsoluteBank || rd.Seg.Index == nil || *rd.Seg.Index != ir.Y || rd.Seg.Offset != 0 ||
		wr.Reg != ir.A || wr.Width == 1 {
		return false
	}
	cmp, ok := immediateOp(t[5], ir.Compare)
	stop, r := cmp.Literal.Value, cmp.Reg.Reg
	if !ok || r != ir.A || stop > 0xffff || cmp.ALU.Width != 2 || cmp.ALU.Omit != 0 {
		return false
	}
	for _, ins := range t {
		if _, ok := ir.MemoryInstruction(ins, 0, 0); !ok {
			return false
		}
	}
	b.InputStride, b.Sentinel = d, stop
	return true
}
