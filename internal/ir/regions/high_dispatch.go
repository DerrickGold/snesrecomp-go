package regions

import (
	"maps"
	"slices"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// DispatchLoop describes a closed component entered at any of its command
// handlers. Targets are indices in Blocks. Only entries with the component's
// unique exit in their own decoder context get a call site. The same helper
// implements all such entries. No trampoline or original owner is removed.
type DispatchLoop struct {
	Blocks                            []StateNode
	Tables                            map[int]ReturnTable
	Pages                             map[uint32]byte
	Streams, Lookups                  []uint32
	DirectFirst, DirectEnd, MirrorEnd uint32
	End                               ir.HandlerKey
	StackBytes                        int
}
type DispatchPlan struct {
	// MirrorPB is set only when the repository has no independent mirror bank.
	MirrorPB bool `json:",omitempty"`

	Loop  *DispatchLoop
	Entry int
}

type dispatchBuilder struct {
	*DispatchLoop
	p       *Program
	entries map[ir.HandlerKey]int
	tables  map[int]*ReturnTable
	writes  map[uint32]bool
	visited map[int]int
	roots   map[int]bool
	exits   map[int]int
	key     ir.HandlerKey
}

// DispatchPlans augments the existing entry map after ordinary graph-state
// selection. Recognition only uses immutable guest bodies and typed edges.
func (g *Graph) DispatchPlans(plans map[ir.HandlerKey][]*StatePlan) {
	if g.Algorithms == nil {
		g.Algorithms = g.Lift()
	}
	p := g.Algorithms
	entries := map[ir.HandlerKey]int{}
	tables := map[int]*ReturnTable{}
	for id := range p.Functions {
		entries[g.Nodes[id].Start] = id
	}
	for id := range g.Nodes {
		if t := p.PushedTable(id); t != nil {
			tables[id] = t
		}
	}
	used := map[int]bool{}
	for _, id := range slices.Sorted(maps.Keys(tables)) {
		seeds := slices.Sorted(maps.Values(tables[id].Targets))
		if used[id] || !slices.ContainsFunc(seeds, func(n int) bool { return !used[n] }) {
			continue
		}
		z := &dispatchBuilder{
			DispatchLoop: &DispatchLoop{
				Tables: map[int]ReturnTable{}, Pages: map[uint32]byte{},
				StackBytes: 2, DirectFirst: 256,
			},
			p: p, entries: entries, tables: tables, key: g.Nodes[id].Last,
			writes: map[uint32]bool{}, visited: map[int]int{},
			roots: map[int]bool{}, exits: map[int]int{},
		}
		good := true
		for _, entry := range seeds {
			if dest, ok := z.visit(entry, 0); !ok || dest < 0 {
				good = false
				break
			}
		}
		if !good || !z.close() {
			continue
		}
		for _, root := range slices.Sorted(maps.Keys(z.roots)) {
			exit, ok := z.exits[root]
			if !ok || used[root] {
				continue
			}
			n := &g.Nodes[root]
			r := &StatePlan{Kind: "dispatch", Dispatch: &DispatchPlan{Loop: z.DispatchLoop, Entry: z.visited[root]}, Owner: root, Header: root, Root: n.Start, End: z.End, Exit: exit, Binary: true, StackBytes: z.StackBytes}
			plans[n.Start] = append([]*StatePlan{r}, plans[n.Start]...)
			g.State = append(g.State, r)
		}
		for n := range z.visited {
			used[n] = true
		}
	}
}

func (z *dispatchBuilder) close() bool {
	if len(z.exits) == 0 || len(z.Tables) == 0 {
		return false
	}
	// A tail jump to another owner is safe only when every path to a
	// restore block has re-entered a known command. Otherwise the last
	// command PC would identify the wrong frame for recursion tracking.
	for owner := range z.exits {
		if !z.roots[owner] {
			return false
		}
	}
	for k := range z.Pages {
		if z.writes[k] {
			return false
		}
	}
	for _, k := range z.Lookups {
		if z.writes[k+1] || z.writes[k+2] {
			return false
		}
	}
	for _, k := range z.Streams {
		if z.writes[k] || z.writes[k+1] || z.writes[k+2] {
			return false
		}
	}
	// Every accepted node has a path to the shared continuation. Cycles are
	// allowed, including counted inner loops, but no disconnected sinks.
	live := map[int]bool{Leave: true}
	for changed := true; changed; {
		changed = false
		for i, n := range z.Blocks {
			if live[i] {
				continue
			}
			t, dispatch := z.Tables[i]
			hit := !dispatch && (live[n.Next] || n.Branch != nil && live[n.Taken])
			for _, to := range t.Targets {
				hit = hit || live[to]
			}
			if hit {
				live[i] = true
				changed = true
			}
		}
	}
	return len(live) == len(z.Blocks)+1
}

func (z *dispatchBuilder) access(op ir.Op) bool {
	var s ir.SegRef
	var w int
	write := false
	switch v := op.(type) {
	case ir.Read:
		s, w = v.Seg, v.Width
	case ir.Write:
		s, w, write = v.Seg, v.Width, true
	case ir.IncMem:
		s, w, write = v.Seg, v.Width, true
	case ir.BitSetMem, ir.BitClearMem:
		return false
	default:
		return true
	}
	if w < 1 || w > 2 || s.AddressParameter != nil || s.Bank != nil {
		return false
	}
	off := s.Offset
	switch s.Kind {
	case ir.AbsoluteBank:
		// DB=$7f. A carry out of this bank reaches the bank $80 mirror.
		// Bound that prefix and keep it below both stack and direct page.
		if _, inc := op.(ir.IncMem); inc {
			return false
		}
		if off > 0x1ffe || s.Index == nil || (*s.Index != ir.X && *s.Index != ir.Y) {
			return false
		}
		z.MirrorEnd = max(z.MirrorEnd, off+uint32(w)-1)
	case ir.Direct:
		z.DirectFirst = min(z.DirectFirst, off)
		if off > 255 || s.Index != nil {
			return false
		}
		z.DirectEnd = max(z.DirectEnd, off+uint32(w))
		if write {
			for i := uint32(0); i < uint32(w); i++ {
				z.writes[off+i] = true
			}
		}
	case ir.DPIndirectLong:
		z.DirectFirst = min(z.DirectFirst, off)
		if off > 255 || write {
			return false
		}
		z.DirectEnd = max(z.DirectEnd, off+3)
		if s.Index == nil && w == 1 {
			if !slices.Contains(z.Lookups, off) {
				z.Lookups = append(z.Lookups, off)
			}
		} else if s.Index != nil && *s.Index == ir.Y {
			if !slices.Contains(z.Streams, off) {
				z.Streams = append(z.Streams, off)
			}
		} else {
			return false
		}
	default:
		return false
	}
	return true
}

func (z *dispatchBuilder) visit(id, depth int) (int, bool) {
	g := z.p.graph
	if i, ok := z.visited[id]; ok {
		return i, z.Blocks[i].StackIn == depth
	}
	if id < 0 || id >= len(g.Nodes) || len(z.Blocks) >= 512 {
		return 0, false
	}
	n := &g.Nodes[id]
	if n.Start.Address>>16 != z.key.Address>>16 || n.Start.X != z.key.X || n.PDepth != 0 || n.PStack != 0 ||
		n.Boundary != "" || n.StateBarrier || n.Tail || n.Site != nil || n.Exit.Opaque || len(n.Body) == 0 || len(n.PCs) != len(n.Body) {
		return 0, false
	}
	// Leave before the first block which would consume the caller's stack.
	// No part of that block, including any preceding status change, is run.
	if depth == 0 {
		d := 0
		for _, ins := range n.Body {
			if v, ok := ir.CallStackOp(ins); ok {
				if v.Pull {
					d -= v.Width
				} else {
					d += v.Width
				}
				if d < 0 {
					if n.Start.M != z.key.M || len(z.exits) > 0 && n.Start != z.End {
						return 0, false
					}
					z.End = n.Start
					z.exits[n.Owner] = id
					return Leave, true
				}
			}
		}
	}
	i := len(z.Blocks)
	z.visited[id] = i
	z.Blocks = append(z.Blocks, StateNode{StackIn: depth})
	b := StateNode{Node: id, PC: n.Start.Address, Last: n.Last.Address, StackIn: depth, Body: n.Body}
	edges := n.Next
	last := n.Body[len(n.Body)-1]
	table := z.tables[id]
	switch {
	case table != nil:
		if len(n.Body) < 3 {
			return 0, false
		}
		b.Body = b.Body[:len(n.Body)-2]
	case n.Return != "":
		return 0, false
	case len(last) == 1:
		switch op := last[0].(type) {
		case ir.Goto:
			if len(n.External) == 1 && len(edges) == 0 {
				e := n.External[0]
				dest, ok := z.entries[ir.HandlerKey{Address: e.PC, M: e.M, X: e.X}]
				if !ok || e.Kind != ir.FlowJump || e.Target >= 0 {
					return 0, false
				}
				edges = []int{dest}
			}
			if len(edges) != 1 || len(n.Exit.Edges) != 1 || n.Exit.Edges[0].Kind != ir.FlowJump {
				return 0, false
			}
			b.Body = b.Body[:len(b.Body)-1]
		case ir.CondBranch:
			if _, ok := ir.RegionFlagUse(op); !ok || len(edges) != 2 || len(n.Exit.Edges) != 2 || n.Exit.Edges[0].Kind != ir.FlowNext || n.Exit.Edges[1].Kind != ir.FlowTaken {
				return 0, false
			}
			b.Branch = &op
			b.Body = b.Body[:len(b.Body)-1]
		}
	}
	m, x := n.Start.M, n.Start.X
	for _, ins := range b.Body {
		e, ok := ir.MemoryInstruction(ins, m, x)
		if !ok {
			return 0, false
		}
		if e.Stack.Pull {
			depth -= e.Stack.Width
		} else {
			depth += e.Stack.Width
		}
		if depth < 0 || depth > 32 {
			return 0, false
		}
		z.StackBytes = max(z.StackBytes, depth)
		for _, op := range ins {
			if !z.access(op) {
				return 0, false
			}
		}
		b.Widths = append(b.Widths, m)
		b.XWidths = append(b.XWidths, x)
		m = e.NextM
	}
	b.StackOut = depth
	if table != nil {
		if depth != 0 || m != z.key.M || n.Last.M != m || n.Last.X != x {
			return 0, false
		}
		high := table.Slot + 1
		if v, ok := z.Pages[high]; ok && v != table.High {
			return 0, false
		}
		z.Pages[high] = table.High
		z.DirectEnd = max(z.DirectEnd, high+1)
		t := ReturnTable{Slot: table.Slot, High: table.High, Targets: map[byte]int{}}
		for _, low := range slices.Sorted(maps.Keys(table.Targets)) {
			entry := table.Targets[low]
			z.roots[entry] = true
			dest, ok := z.visit(entry, 0)
			if !ok || dest < 0 {
				return 0, false
			}
			t.Targets[low] = dest
		}
		z.Tables[i] = t
	} else {
		if len(edges) != 1 && b.Branch == nil || len(n.Exit.Edges) != len(edges) {
			return 0, false
		}
		for j, to := range edges {
			if to < 0 || to >= len(g.Nodes) {
				return 0, false
			}
			k := g.Nodes[to].Start
			if k.M != m || k.X != x || k.Address != n.Exit.Edges[j].PC {
				return 0, false
			}
			dest, ok := z.visit(to, depth)
			if !ok {
				return 0, false
			}
			if j == 0 {
				b.Next = dest
			} else {
				b.Taken = dest
			}
		}
	}
	z.Blocks[i] = b
	return i, true
}
