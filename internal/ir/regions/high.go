package regions

import "github.com/DerrickGold/snesrecomp-go/internal/ir"

// Program is a view of the immutable, pre-selection guest graph. Function keys
// are owner node IDs, not guest PCs. Loops have the same indices as Graph.Loops.
// The report contains summaries. Block expressions are built on demand from
// the original operations to avoid duplicating every variant's body in memory.
type Program struct {
	Functions map[int]*Function
	Loops     []StructuredLoop
	// DeviceLoops summarize ordered effects at retry edges without relaxing
	// any node barriers or the ordinary may-effect summaries.
	DeviceLoops []*DeviceLoop `json:",omitempty"`
	Math        *MathSummary  `json:",omitempty"`
	graph       *Graph
}

// Calls lists call-site node IDs, including calls that have no proven resume.
// Local and Effects are the direct and transitive may-effects, respectively.
type Function struct {
	Entry          int
	Members        []int
	Calls          []int `json:",omitempty"`
	Local, Effects FunctionEffects
}

// FunctionEffects is a union over alternatives, never a must-write or
// register-preservation proof. Uses and Defs cover the scalar CPU fields
// tracked by ContinuationState. Stack includes return images. Bus includes
// accesses whose address has not been proved to be physical WRAM. Unknown
// means additional arbitrary effects are possible and forbids elision.
type FunctionEffects struct {
	Uses, Defs                          ir.ContinuationState
	ReadMemory, WriteMemory, Stack, Bus bool `json:",omitempty"`
	Indirect, Decimal, Unknown          bool `json:",omitempty"`
}

func (e *FunctionEffects) merge(x FunctionEffects) {
	e.Uses |= x.Uses
	e.Defs |= x.Defs
	e.ReadMemory = e.ReadMemory || x.ReadMemory
	e.WriteMemory = e.WriteMemory || x.WriteMemory
	e.Stack = e.Stack || x.Stack
	e.Bus = e.Bus || x.Bus
	e.Indirect = e.Indirect || x.Indirect
	e.Decimal = e.Decimal || x.Decimal
	e.Unknown = e.Unknown || x.Unknown
}

// Lift summarizes each decoder context once. Propagate effects along reverse
// call edges to a fixed point, including mutually recursive routines. Callee
// effects never introduce a control edge joining different continuations.
func (g *Graph) Lift() *Program {
	p := &Program{graph: g, Functions: make(map[int]*Function, g.Stats.Units), Loops: make([]StructuredLoop, len(g.Loops))}
	effects := make([]FunctionEffects, len(g.Nodes))
	users := make(map[int][]int)
	var work []int
	for id := range g.Nodes {
		n := &g.Nodes[id]
		f := p.Functions[n.Owner]
		if f == nil {
			f = &Function{Entry: n.Owner}
			p.Functions[n.Owner] = f
			work = append(work, n.Owner)
		}
		f.Members = append(f.Members, id)
		if s := n.Site; s != nil {
			f.Calls = append(f.Calls, id)
			if s.Entry >= 0 {
				users[s.Entry] = append(users[s.Entry], n.Owner)
			}
		}
		effects[id] = nodeEffects(n)
		f.Local.merge(effects[id])
		f.Effects = f.Local
	}
	for len(work) > 0 {
		last := len(work) - 1
		id := work[last]
		work = work[:last]
		for _, owner := range users[id] {
			f := p.Functions[owner]
			old := f.Effects
			f.Effects.merge(p.Functions[id].Effects)
			if old != f.Effects {
				work = append(work, owner)
			}
		}
	}
	for i := range g.Loops {
		p.Loops[i] = p.liftLoop(i, effects)
		if cycle := g.deviceLoop(i); cycle != nil {
			cycle.WordTransfer = cycle.WordProtocol()
			p.DeviceLoops = append(p.DeviceLoops, cycle)
		}
	}
	return p
}

// memoryOperand describes explicit guest operands. Stack effects and the
// implicit pointer read of an indirect store are handled separately.
func memoryOperand(raw ir.Op) (s ir.SegRef, width int, read, write bool) {
	switch v := raw.(type) {
	case ir.Read:
		return v.Seg, v.Width, true, false
	case ir.Write:
		return v.Seg, v.Width, false, true
	case ir.IncMem:
		return v.Seg, v.Width, true, true
	case ir.BitSetMem:
		return v.Seg, v.Width, true, true
	case ir.BitClearMem:
		return v.Seg, v.Width, true, true
	}
	return
}

func nodeEffects(n *Node) FunctionEffects {
	e := FunctionEffects{Unknown: n.StateBarrier || n.Boundary != "" || n.Exit.Opaque || len(n.External) != 0 || len(n.Body) == 0}
	if s := n.Site; s != nil {
		e.Stack, e.WriteMemory = true, true
		e.Indirect = s.Kind == "indexed" || n.Exit.Call != nil && n.Exit.Call.Indirect
		e.Unknown = e.Unknown || s.Entry < 0 || len(s.Resumes) == 0
		for _, r := range s.Resumes {
			e.Unknown = e.Unknown || r.Fragment < 0
		}
	}
	if n.Return != "" {
		e.Stack, e.ReadMemory = true, true
	}
	m, x := n.Start.M, n.Start.X
	for i, ins := range n.Body {
		for _, raw := range ins {
			s, _, read, write := memoryOperand(raw)
			if !read && !write {
				continue
			}
			e.ReadMemory = e.ReadMemory || read
			e.WriteMemory = e.WriteMemory || write
			e.Bus = e.Bus || s.Kind != ir.WorkRAM
			switch s.Kind {
			case ir.WorkRAM, ir.Direct, ir.AbsoluteBank, ir.Long:
			case ir.Stack:
				e.Stack = true
			default:
				e.ReadMemory, e.Indirect = true, true
			}
		}
		if d, ok := ir.MemoryInstruction(ins, m, x); ok {
			m = d.NextM
			e.Uses |= ir.CPUFields(d.Uses)
			e.Defs |= ir.CPUFields(d.Defs)
			e.Decimal = e.Decimal || d.Decimal
			if d.Stack.Width != 0 {
				e.Stack = true
				e.ReadMemory = e.ReadMemory || d.Stack.Pull
				e.WriteMemory = e.WriteMemory || !d.Stack.Pull
			}
			continue
		}
		if len(ins) != 1 {
			e.Unknown = true
			continue
		}
		last := i == len(n.Body)-1
		switch v := ins[0].(type) {
		case ir.CondBranch:
			mask, ok := ir.RegionFlagUse(v)
			e.Uses |= mask
			e.Unknown = e.Unknown || !last || !ok
		case ir.Call:
			e.Unknown = e.Unknown || !last || n.Site == nil
		case ir.Return:
			e.Unknown = e.Unknown || !last || n.Return == ""
		case ir.Goto:
			e.Unknown = e.Unknown || !last
		default:
			e.Unknown = true
		}
	}
	return e
}
