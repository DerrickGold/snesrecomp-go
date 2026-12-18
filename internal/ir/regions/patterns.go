package regions

import (
	"slices"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// DescribePatterns annotates the guest graph only when writing a report.
// These are structural candidates, never permission to replace an execution
// or to assume that a call, stack slot, or memory access is unobservable.
func (g *Graph) DescribePatterns() {
	g.Lookups, g.IndexedLoops = nil, nil
	if g.Algorithms != nil && g.Algorithms.graph == g {
		g.Algorithms.Math = g.Algorithms.describeMath()
	}
	for id := range g.Nodes {
		n := &g.Nodes[id]
		if n.Owner == id && len(n.Body) != 0 && savedStatus(n.Body[0]) {
			if p := g.lookupChain(id); p != nil {
				g.Lookups = append(g.Lookups, *p)
			}
		}
	}
	for i := range g.Loops {
		if p := g.indexedLoop(i); p != nil {
			g.IndexedLoops = append(g.IndexedLoops, *p)
		}
	}
}

func single[T any](ins []ir.Op) (T, bool) {
	var zero T
	if len(ins) != 1 {
		return zero, false
	}
	op, ok := ins[0].(T)
	return op, ok
}

func savedStatus(ins []ir.Op) bool {
	push, ok := single[ir.PushReg](ins)
	return ok && push.Reg == ir.P
}

func (n *Node) localBranch() (ir.CondBranch, bool) {
	if len(n.Body) == 0 || len(n.Next) != 2 || len(n.Exit.Edges) != 2 ||
		n.Exit.Edges[0].Kind != ir.FlowNext || n.Exit.Edges[1].Kind != ir.FlowTaken {
		return ir.CondBranch{}, false
	}
	return single[ir.CondBranch](n.Body[len(n.Body)-1])
}

// LookupChain follows the data dependency from an indexed indirect read
// through an indexed word table, then through one or more DP pointer spills.
// With a Loop, Members lists the first traversal, rollover and return nodes.
// Without one, the final read supplies A.
type LookupChain struct {
	Owner                   int
	Members                 []int
	Bank, ExitDB            byte
	InputNode, TableNode    int
	InputDP, Table, DPBytes uint32
	TableIndex              LookupIndex
	Pointers                []uint32
	Loop                    *LookupLoop `json:",omitempty"`
}

// Offsets in Stores are in execution order, relative to source index zero and the
// destination index at the beginning of the inner iteration.
type LookupLoop struct {
	Outer, Inner          int
	CounterDP, Seed, Mask uint32
	Width, Step           int
	Index                 ir.Reg
	Stores                []LookupStore
}

type LookupStore struct {
	Source, Destination uint32
	Width               int
}

// Take the unique path to a return or a conditional. Stop at the first
// already visited node on a backedge. Never merge contexts by guest PC.
func (g *Graph) lookupPath(p *LookupChain, id int) int {
	for !slices.Contains(p.Members, id) {
		n := &g.Nodes[id]
		if n.Owner != p.Owner || n.StateBarrier || n.Boundary != "" || n.Site != nil ||
			n.Tail || len(n.External) > 0 || n.Exit.Opaque || len(n.Body) == 0 ||
			len(n.Next) != len(n.Exit.Edges) {
			return -1
		}
		p.Members = append(p.Members, id)
		if len(n.Next) != 1 {
			return id
		}
		id = n.Next[0]
	}
	return id
}

// Recognize a nested countdown with a masked index backedge. The inner
// backedge reuses a prefix of the pointer chain. The outer one refreshes it.
func (g *Graph) lookupLoop(p *LookupChain, end int) *LookupLoop {
	n := &g.Nodes[end]
	exit, ok := n.localBranch()
	if !ok || exit.Flag != ir.ZF || exit.TakeIf != 1 || len(n.Body) < 2 {
		return nil
	}
	dec, ok := single[ir.IncMem](n.Body[len(n.Body)-2])
	if !ok || dec.Seg.Kind != ir.Direct || dec.Seg.Index != nil || dec.Delta != -1 ||
		dec.Seg.Bank != nil || dec.Seg.AddressParameter != nil || dec.Width < 1 || dec.Width > 2 {
		return nil
	}
	first := p.Members
	latch := g.lookupPath(p, n.Next[0])
	if latch < 0 || slices.Contains(first, latch) {
		return nil
	}
	b := &g.Nodes[latch]
	repeat, ok := b.localBranch()
	if !ok || repeat.Flag != ir.ZF || repeat.TakeIf != 0 || len(b.Body) < 3 {
		return nil
	}
	tx, ok := single[ir.Transfer](b.Body[len(b.Body)-3])
	mask, reg, okMask := immediateALU(b.Body[len(b.Body)-2], ir.And)
	if !ok || tx.Destination != ir.A || (tx.Source != ir.X && tx.Source != ir.Y) ||
		!okMask || reg != ir.A || mask == 0 {
		return nil
	}
	inner := slices.Index(first, b.Next[1])
	outer := slices.Index(first, g.lookupPath(p, b.Next[0]))
	if outer <= 0 || inner <= outer || slices.Contains(p.Members, n.Next[1]) {
		return nil
	}
	last := g.lookupPath(p, n.Next[1])
	if last < 0 || g.Nodes[last].Return == "" {
		return nil
	}
	return &LookupLoop{Outer: first[outer], Inner: first[inner], Index: tx.Source, Mask: mask, CounterDP: dec.Seg.Offset, Width: dec.Width}
}

// Both an immediately compared index and a masked accumulator must
// consume the specified literal and the actual register read.
func immediateALU(ins []ir.Op, kind ir.AluKind) (uint32, ir.Reg, bool) {
	if len(ins) < 3 {
		return 0, "", false
	}
	c, cOK := ins[0].(ir.ConstI)
	r, rOK := ins[1].(ir.ReadReg)
	a, aOK := ins[2].(ir.Alu)
	if !cOK || !rOK || !aOK || a.Kind != kind || a.LHS != r.Out || a.RHS != c.Out || a.Width != c.Width {
		return 0, "", false
	}
	if kind == ir.Compare {
		return c.Value, r.Reg, len(ins) == 3 && a.Out == nil
	}
	if len(ins) < 4 || a.Out == nil {
		return 0, "", false
	}
	w, ok := ins[3].(ir.WriteReg)
	if len(ins) == 5 {
		z, valid := ins[4].(ir.SetNZ)
		if !valid || z.Src != *a.Out {
			return 0, "", false
		}
	} else if len(ins) != 4 {
		return 0, "", false
	}
	return c.Value, r.Reg, ok && w.Reg == r.Reg && w.Src == *a.Out
}

func (g *Graph) lookupChain(id int) *LookupChain {
	p := &LookupChain{Owner: id}
	end := g.lookupPath(p, id)
	if end < 0 {
		return nil
	}
	front := len(p.Members)
	if g.Nodes[end].Return == "" {
		p.Loop = g.lookupLoop(p, end)
		if p.Loop == nil {
			return nil
		}
	}
	first := g.Nodes[id].Body
	last := g.Nodes[p.Members[len(p.Members)-1]].Body
	// PHP, optional width changes, PEA, PLB ... PLB, PLP, return.
	// The second PLB consumes the *high* byte of PEA.
	start := 1
	for start < len(first) {
		if len(first[start]) != 1 {
			return nil
		}
		switch first[start][0].(type) {
		case ir.RepFlags, ir.SepFlags:
			start++
			continue
		}
		break
	}
	if start+2 > len(first) || len(last) < 3 {
		return nil
	}
	pea, ok := single[ir.PushEffectiveAddress](first[start])
	load, okLoad := single[ir.PullReg](first[start+1])
	db, okDB := single[ir.PullReg](last[len(last)-3])
	status, okP := single[ir.PullReg](last[len(last)-2])
	_, okRet := single[ir.Return](last[len(last)-1])
	if !ok || pea.Seg.Kind != ir.AbsoluteBank || pea.Seg.Bank != nil || pea.Seg.Offset > 0xffff || pea.Seg.Index != nil || pea.Seg.AddressParameter != nil ||
		!okLoad || load.Reg != ir.DB || !okDB || db.Reg != ir.DB || !okP || status.Reg != ir.P || !okRet {
		return nil
	}
	p.Bank, p.ExitDB = byte(pea.Seg.Offset), byte(pea.Seg.Offset>>8)
	t := lookupTrace{p: p, dp: map[uint32]lookupValue{}, regs: map[ir.Reg]lookupValue{}}
	for pos, node := range p.Members {
		t.node = node
		t.narrow = g.Nodes[node].Start.M<<5 | g.Nodes[node].Start.X<<4
		body := g.Nodes[node].Body
		if pos == len(p.Members)-1 {
			body = body[:len(body)-3]
		}
		if pos == 0 {
			if len(body) < start+2 {
				return nil
			}
			for _, op := range body[1:start] {
				if !t.instruction(op) {
					return nil
				}
			}
			body = body[start+2:]
		}
		if l := p.Loop; l != nil {
			if node == l.Outer {
				t.outer = true
			}
			t.inner = pos < front && (t.inner || node == l.Inner)
		}
		for _, ins := range body {
			if !t.instruction(ins) {
				return nil
			}
		}
	}
	if len(p.Pointers) == 0 || !t.haveTable {
		return nil
	}
	if l := p.Loop; l != nil {
		if !t.counted || len(l.Stores) < 2 || l.Step == 0 || t.pending {
			return nil
		}
	} else if !t.pending || t.regs[ir.A].load != t.serial {
		return nil
	}
	return p
}
