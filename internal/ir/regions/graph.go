package regions

import (
	"cmp"
	"fmt"
	"slices"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// Graph keeps guest control flow separate from the host's choice of bodies.
// IDs index Nodes or Fragments. A missing node or fragment is -1.
// The graph borrows the input operations, which must remain immutable.
type Graph struct {
	Profit               []ProfitDecision   `json:",omitempty"`
	Policy               Selection          `json:"-"`
	Algorithms           *Program           `json:",omitempty"`
	LoweredLookups       []*LookupSelection `json:",omitempty"`
	Lookups              []LookupChain      `json:",omitempty"`
	IndexedLoops         []IndexedLoop      `json:",omitempty"`
	Segments             map[string]int     `json:",omitempty"`
	State                []*StatePlan       `json:",omitempty"`
	Version              int
	SemanticSourceSHA256 string `json:",omitempty"`
	Nodes                []Node
	Fragments            []Fragment
	Loops                []Loop
	Stats                Stats
}

type Stats struct {
	Units, Blocks, Direct, Matched, Indexed, Guarded int
	IndexedTails, LinkedTails                        int
	Fragments, Loops, CallingLoops, GuardedLoops     int
	Boundaries                                       map[string]int
}

// Owner is the entry node of this decoder context. Identical PCs in different
// units, width variants or saved status stacks are distinct nodes.
type Node struct {
	State        *ir.StateFacts `json:",omitempty"`
	StateBarrier bool           `json:",omitempty"`
	Owner        int
	Start, Last  ir.HandlerKey
	PStack       uint32 `json:",omitempty"`
	PDepth       uint8  `json:",omitempty"`
	PCs          []uint32
	Body         [][]ir.Op   `json:"-"`
	Exit         ir.FlowExit `json:"-"`
	Next         []int       `json:",omitempty"`
	Site         *Site       `json:",omitempty"`
	Return       string      `json:",omitempty"`
	Boundary     string      `json:",omitempty"`
	// When Tail is true every Next edge needs a live target and width check.
	Tail bool `json:",omitempty"`
	// Original open or excluded destinations. Target is a graph index
	// or -1 if the decoder did not identify a block in this unit.
	External []ir.FlowEdge `json:",omitempty"`
}

type Site struct {
	Kind    string
	Target  *ir.HandlerKey `json:",omitempty"`
	Entry   int
	Resumes []Resume `json:",omitempty"`
}

// A fragment ends with a return of the width and kind expected at To.
// Guarded resumes describe an opaque excursion, never a proven return.
type Resume struct {
	To       int
	Fragment int
	Guarded  bool   `json:",omitempty"`
	Reason   string `json:",omitempty"`
}

// Discover builds a structural graph. A path through it is not a proof of
// branch feasibility, memory safety or that a guest stack entry can be elided.
func Discover(input []*Unit) (*Graph, error) {
	units := slices.Clone(input)
	total := 0
	for _, u := range units {
		if u == nil || u.Entry < 0 || u.Entry >= len(u.Blocks) || u.Blocks[u.Entry].Start != u.Key {
			return nil, fmt.Errorf("invalid loop region entry")
		}
		total += len(u.Blocks)
	}
	slices.SortFunc(units, func(a, b *Unit) int {
		if c := cmp.Compare(a.Key.Address, b.Key.Address); c != 0 {
			return c
		}
		if c := cmp.Compare(a.Key.M, b.Key.M); c != 0 {
			return c
		}
		return cmp.Compare(a.Key.X, b.Key.X)
	})
	g := &Graph{Version: 1, Nodes: make([]Node, 0, total), Stats: Stats{Units: len(units), Blocks: total, Boundaries: map[string]int{}}}
	entries := make(map[ir.HandlerKey]int, len(units))
	for _, u := range units {
		offset := len(g.Nodes)
		entry := offset + u.Entry
		if _, ok := entries[u.Key]; ok {
			return nil, fmt.Errorf("duplicate loop region entry %+v", u.Key)
		}
		entries[u.Key] = entry
		for i, b := range u.Blocks {
			n := Node{State: b.State, StateBarrier: b.StateBarrier, Owner: entry, Start: b.Start, Last: b.Last, PStack: b.PStack, PDepth: b.PDepth, PCs: b.PCs, Body: b.Body, Exit: b.Exit, Boundary: b.Boundary}
			if i == u.Entry && u.Boundary != "" {
				n.Boundary = u.Boundary
			}
			if b.Start.M > 1 || b.Start.X > 1 || b.Last.M > 1 || b.Last.X > 1 {
				return nil, fmt.Errorf("invalid register width at %06x", b.Start.Address)
			}
			for _, e := range b.Exit.Edges {
				target := ir.HandlerKey{Address: e.PC, M: e.M, X: e.X}
				if e.Target < -1 || e.Target >= len(u.Blocks) || (e.Target >= 0 && u.Blocks[e.Target].Start != target) {
					return nil, fmt.Errorf("invalid edge at %06x to %+v", b.Last.Address, e)
				}
			}
			g.Nodes = append(g.Nodes, n)
		}
	}
	for _, u := range units {
		offset := entries[u.Key] - u.Entry
		for j := range u.Blocks {
			n := &g.Nodes[offset+j]
			n.link(entries, offset, u.Blocks[j].IndexedTail)
			// External edges retain the original PC and widths. A known local
			// destination uses the same global numbering as every other edge.
			for k := range n.External {
				if n.External[k].Target >= 0 {
					n.External[k].Target += offset
				}
			}
		}
	}
	g.solve()
	return g, nil
}

func (n *Node) link(entries map[ir.HandlerKey]int, offset int, indexedTail bool) {
	e := n.Exit
	switch {
	case n.Boundary != "":
	case e.Call != nil && e.Return != nil:
		n.Boundary = "ambiguous_transfer"
	case e.Call != nil:
		n.linkCall(entries, offset)
		return
	case e.Return != nil:
		r := e.Return
		switch {
		case r.Interrupt:
			n.Boundary = "interrupt_return"
		case r.OwnFrameWord:
			n.Boundary = "return_word"
		case e.Opaque || e.Frame != ir.CallerFrame || r.SourcePC == nil || *r.SourcePC != n.Last.Address || len(e.Edges) > 0:
			n.Boundary = "opaque_return"
		case r.Long:
			n.Return = "rtl"
		default:
			n.Return = "rts"
		}
	case indexedTail && e.Frame == ir.NoFrame && e.Opaque:
		// A table is an open set. Keep the original fallback even if every
		// enumerated destination has a body. This edge does not push a frame.
		n.Tail = true
		n.Boundary = "indexed_tail"
		for _, edge := range e.Edges {
			if edge.Kind != ir.FlowDispatch || edge.M != n.Last.M || edge.X != n.Last.X || edge.PC>>16 != n.Last.Address>>16 {
				continue
			}
			id, ok := entries[ir.HandlerKey{Address: edge.PC, M: edge.M, X: edge.X}]
			if edge.Target >= 0 {
				id, ok = offset+edge.Target, true
			}
			if ok && !slices.Contains(n.Next, id) {
				n.Next = append(n.Next, id)
			}
		}
	case e.Opaque || e.Frame != ir.NoFrame:
		n.Boundary = "opaque_transfer"
	case len(e.Edges) == 0:
		n.Boundary = "no_successor"
	default:
		for _, edge := range e.Edges {
			if edge.Target < 0 || edge.Kind > ir.FlowJump {
				n.External = append(n.External, edge)
			} else {
				n.Next = append(n.Next, offset+edge.Target)
			}
		}
		return
	}
	n.External = slices.Clone(e.Edges)
}

func (n *Node) linkCall(entries map[ir.HandlerKey]int, offset int) {
	e, c := n.Exit, n.Exit.Call
	s := &Site{Kind: "jsr", Entry: -1}
	n.Site = s
	length := uint32(3)
	if c.Long {
		s.Kind = "jsl"
		length = 4
	}
	pc := n.Last.Address
	bank := pc & 0xff0000
	after := bank | ((pc + length) & 0xffff)
	if c.Target != nil {
		s.Target = &ir.HandlerKey{Address: *c.Target, M: c.EntryM, X: c.EntryX}
	}
	switch {
	case e.Frame != ir.CalleeFrame || c.SourcePC == nil || *c.SourcePC != pc || c.EntryM != n.Last.M || c.EntryX != n.Last.X:
		n.Boundary = "call_contract"
	case c.Indirect && !c.Long && c.TableBase != nil && c.Target == nil:
		s.Kind = "indexed"
		n.Boundary = "indexed_call"
	case e.Opaque || c.Indirect || c.Target == nil:
		n.Boundary = "opaque_call"
	case !c.Long && *c.Target&0xff0000 != bank:
		n.Boundary = "near_bank"
	default:
		if entry, ok := entries[*s.Target]; ok {
			s.Entry = entry
		} else {
			n.Boundary = "missing_entry"
		}
	}
	for _, edge := range e.Edges {
		if edge.Target < 0 || edge.PC != after || (edge.Kind != ir.FlowResume && edge.Kind != ir.FlowDispatch) {
			n.External = append(n.External, edge)
			continue
		}
		r := Resume{To: offset + edge.Target, Fragment: -1, Reason: n.Boundary}
		// An indexed JSR can return in several widths. Only the designated
		// normal continuation is allowed into a conditional cycle.
		r.Guarded = s.Kind == "indexed" && edge.Kind == ir.FlowResume && edge.M == n.Last.M && edge.X == n.Last.X
		s.Resumes = append(s.Resumes, r)
	}
	if len(s.Resumes) == 0 && n.Boundary == "" {
		n.Boundary = "missing_continuation"
	}
}
