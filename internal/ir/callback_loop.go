package ir

import (
	"sort"

	"github.com/DerrickGold/snesrecomp-go/internal/graph"
)

// CallbackLoop is a slice of a larger routine. Each pass through Nodes ends
// either at an ordinary continuation or at a JSR (abs,X). The latter is a full
// state barrier. A normal return at the entry widths may try the slice again.
// All other transfers keep the original guest landings.
type CallbackLoop struct {
	Root           int
	M, X           uint8
	Members, Exits []int
	Nodes          []CallbackNode
	State          *RegionState
	Binary         bool
	Forwarded      int
}

type CallbackNode struct {
	PC        uint32
	Body      [][]Op
	Memory    WRAMBlock
	Preflight bool
	Branch    *CondBranch
	Next      []int // nonnegative node, or -(exit index+1)
	Call      *Call
	Resume    [4]int // zero retries from the root, otherwise -(exit index+1)
}

// Split on live widths before computing components. A decoder can have up
// to four different resumes at a single return PC. Keep all those edges in
// the original flow, but only follow the same-width one inside this copy.
func (f RoutineFlow) CallbackLoops() []CallbackLoop {
	if f.callProofs {
		return nil
	} // callback bodies require the original execution order
	has := false
	for _, b := range f.Blocks {
		if b.Exit.Call != nil && b.Exit.Call.Indirect {
			has = true
			break
		}
	}
	if !has {
		return nil
	}
	adj := make([][]int, len(f.Blocks))
	for i, b := range f.Blocks {
		for _, e := range b.Exit.Edges {
			if e.Target >= 0 && e.Target < len(adj) && e.M == b.M && e.X == b.X {
				adj[i] = append(adj[i], e.Target)
			}
		}
	}
	var out []CallbackLoop
	for _, part := range graph.Components(adj) {
		if len(part) < 2 || len(part) > 16 {
			continue
		}
		sort.Ints(part)
		if p := f.callbackComponent(part); p != nil {
			out = append(out, *p)
		}
	}
	return out
}

func (f RoutineFlow) callbackComponent(part []int) *CallbackLoop {
	inside := map[int]bool{}
	for _, i := range part {
		inside[i] = true
	}
	first := f.Blocks[part[0]]
	if first.M > 1 || first.X > 1 {
		return nil
	}
	p := &CallbackLoop{Root: -1, Members: part, M: first.M, X: first.X}
	lengths := map[int]int{}
	branches, steps := 0, 0
	for _, i := range part {
		b := f.Blocks[i]
		if b.M != p.M || b.X != p.X || len(b.Instructions) == 0 {
			return nil
		}
		length, ok := f.PackedBody(i)
		if c := b.Exit.Call; c != nil {
			if !c.Indirect || c.Long || c.Target != nil || c.SourcePC == nil || c.TableBase == nil ||
				b.Exit.Frame != CalleeFrame || b.Exit.Return != nil || len(b.Exit.Edges) != 4 {
				return nil
			}
			length = len(b.Instructions) - 1
			end := b.Instructions[length]
			if len(end) != 1 {
				return nil
			}
			if op, ok := end[0].(Call); !ok || op != *c {
				return nil
			}
			var seen [4]bool
			resume := -1
			for _, e := range b.Exit.Edges {
				if e.Target < 0 || e.Target >= len(f.Blocks) || e.M > 1 || e.X > 1 ||
					(e.Kind != FlowResume && e.Kind != FlowDispatch) ||
					e.PC != (*c.SourcePC&0xff0000)|uint32(uint16(*c.SourcePC+3)) {
					return nil
				}
				dest := f.Blocks[e.Target]
				mode := 2*e.M + e.X
				if dest.M != e.M || dest.X != e.X || dest.PC != e.PC || seen[mode] {
					return nil
				}
				seen[mode] = true
				if e.M == b.M && e.X == b.X {
					resume = e.Target
				}
			}
			if !inside[resume] {
				return nil
			}
			// A pure jump after JSR is a common loop latch. The emitter
			// verifies its transfer and the absence of polling hooks.
			if n, ok := f.PackedBody(resume); ok && n == 0 && len(f.Blocks[resume].Exit.Edges) == 1 {
				resume = f.Blocks[resume].Exit.Edges[0].Target
			}
			if !inside[resume] || (p.Root >= 0 && p.Root != resume) {
				return nil
			}
			p.Root = resume
		} else if !ok {
			return nil
		} else if len(b.Exit.Edges) == 2 {
			branches++
		}
		lengths[i] = length
		steps += len(b.Instructions)
		for _, ins := range b.Instructions[:length] {
			if _, ok := f.scalarInstruction(ins, true); !ok {
				return nil
			}
			for _, op := range ins {
				switch v := op.(type) {
				case Alu:
					p.Binary = p.Binary || v.Kind == Add || v.Kind == Sub
				case IncMem:
					return nil // read-modify-write needs an indivisible preflight
				}
			}
		}
	}
	if p.Root < 0 || branches == 0 || steps < 5 || steps > 56 {
		return nil
	}
	point := map[int]int{}
	pending := map[int]bool{}
	exit := func(id int) int {
		for j, v := range p.Exits {
			if v == id {
				return -1 - j
			}
		}
		p.Exits = append(p.Exits, id)
		return -len(p.Exits)
	}
	// Contract straight continuations, including the memory suffix of
	// the callback. Reject any cycle surviving the cut at the calls.
	var build func(int) (int, bool)
	total, leaves := 0, 0
	build = func(id int) (int, bool) {
		if !inside[id] {
			leaves++
			return exit(id), true
		}
		if pending[id] {
			return 0, false
		}
		if j, ok := point[id]; ok {
			return j, true
		}
		pending[id] = true
		j := len(p.Nodes)
		point[id] = j
		p.Nodes = append(p.Nodes, CallbackNode{})
		var n CallbackNode
		for k, hops := id, 0; ; hops++ {
			if hops >= len(part) {
				return 0, false
			}
			b := f.Blocks[k]
			n.PC = b.PC
			n.Body = append(n.Body, b.Instructions[:lengths[k]]...)
			total += lengths[k]
			if total > 64 {
				return 0, false
			}
			if c := b.Exit.Call; c != nil {
				n.Call = c
				for _, e := range b.Exit.Edges {
					if e.M != p.M || e.X != p.X {
						n.Resume[2*e.M+e.X] = exit(e.Target)
					}
				}
				break
			}
			if len(b.Exit.Edges) == 1 && inside[b.Exit.Edges[0].Target] {
				k = b.Exit.Edges[0].Target
				continue
			}
			if len(b.Exit.Edges) == 2 {
				v := b.Instructions[lengths[k]][0].(CondBranch)
				n.Branch = &v
			}
			for _, e := range b.Exit.Edges {
				to, ok := build(e.Target)
				if !ok {
					return 0, false
				}
				n.Next = append(n.Next, to)
			}
			break
		}
		// No decline can follow a committed store. Only the final linear
		// path can write, and all its addresses must be known up front.
		hasWrite := false
		for _, ins := range n.Body {
			for _, o := range ins {
				if _, ok := o.(Write); ok {
					hasWrite = true
				}
			}
		}
		if hasWrite && n.Call == nil {
			return 0, false
		}
		n.Memory, n.Preflight = callbackBounds(n.Body, p.M, p.X)
		if hasWrite && !n.Preflight {
			return 0, false
		}
		if n.Preflight {
			var joined [][]Op
			for len(n.Body) > 0 {
				ops, used := forwardWRAM(n.Body, true, true)
				if used == 0 {
					ops, used = n.Body[0], 1
				} else {
					p.Forwarded++
				}
				joined = append(joined, ops)
				n.Body = n.Body[used:]
			}
			n.Body = joined
		}
		p.Nodes[j] = n
		delete(pending, id)
		return j, true
	}
	if _, ok := build(p.Root); !ok || leaves == 0 {
		return nil
	}
	blocks := make([]StateBlock, len(p.Nodes))
	for i, n := range p.Nodes {
		s := &blocks[i]
		s.Body = n.Body
		if n.Preflight {
			s.Guards = n.Memory.Guards
		}
		if n.Branch != nil {
			s.Flag = n.Branch.Flag
		}
		for _, to := range n.Next {
			if to >= 0 {
				s.Next = append(s.Next, to)
			}
		}
	}
	p.State = PlanRegionState(blocks, false)
	if p.State == nil {
		return nil
	}
	return p
}

// Map each index expression to its value at the entry of this linear
// segment. Wide transfers are exact copies. A load, narrow transfer or
// arithmetic result kills the mapping. All checks use the original stream.
func callbackBounds(body [][]Op, m, x uint8) (WRAMBlock, bool) {
	from := map[Reg]Reg{A: A, X: X, Y: Y}
	var b WRAMBlock
	for _, ins := range body {
		for _, raw := range ins {
			var seg SegRef
			var width int
			switch op := raw.(type) {
			case Read:
				seg, width = op.Seg, op.Width
				b.Reads++
			case Write:
				seg, width = op.Seg, op.Width
				b.Writes++
			case Transfer:
				source := from[op.Source]
				wide := op.Destination == A && m == 0 || op.Destination != A && x == 0
				if !wide {
					source = ""
				}
				from[op.Destination] = source
				continue
			}
			if width != 0 {
				if seg.Index != nil {
					r := from[*seg.Index]
					if r == "" {
						return WRAMBlock{}, false
					}
					seg.Index = &r
				}
				if !b.include(seg, width, nil, nil) {
					return WRAMBlock{}, false
				}
			}
			effects, ok := scalarEffects(raw)
			if !ok {
				return WRAMBlock{}, false
			}
			for _, r := range []Reg{A, X, Y} {
				if effects.write.Has(r) {
					from[r] = ""
				}
			}
		}
	}
	return b, true
}
