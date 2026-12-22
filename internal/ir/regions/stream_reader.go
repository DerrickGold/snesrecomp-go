package regions

import (
	"slices"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
	"github.com/DerrickGold/snesrecomp-go/internal/ir/value"
)

// StreamReader summarizes only the terminal JSR of Call and its callee.
// Entry, Return and Resume are graph nodes. Fragment identifies this call's
// balanced path. The caller's prefix is outside the summary.
//
// Read Width bytes through [D+PointerDP],Y into A, then add Step to Y
// modulo IndexWidth bytes. A Compare tests the new index against Limit
// and defines C/N/Z even when Limit is zero. Otherwise INY supplies N/Z.
// Wrap runs on equality (zero without Compare). It sets Y to WrapValue
// and increments the pointer bank byte at D+PointerDP+2. BankFirst
// preserves the order of these effects and hence the final N/Z source.
// LoadNZ and WrapNZ record explicit SetNZ effects on LDA and LDY. A
// backend may use them to update packed P separately from the mirrors.
// S is restored but ReturnWord remains at S-1 (low byte) and S (high).
type StreamReader struct {
	Call, Entry, Resume, Fragment, Return int
	PointerDP                             uint32
	Width, IndexWidth, Step               int
	Wrap                                  bool
	Compare, BankFirst                    bool   `json:",omitempty"`
	Limit                                 uint16 `json:",omitempty"`
	WrapValue, ReturnWord                 uint16
	M, X                                  uint8
	LoadNZ, WrapNZ                        bool
}

// StreamReader checks a typed, closed JSR/RTS fragment. It does not prove
// memory safety or authorize eliding a call. A consumer must guard live
// native mode, PB and M/X, preserve the stack writes and flag effects, and
// establish callbacks, interrupts and timing cannot observe skipped steps.
// Batching also needs a stable, non-aliasing pointer, stack and source range
// with the guest's bank and index wrap rules and no observable bus accesses.
func (g *Graph) StreamReader(call int) *StreamReader {
	p := g.readerFragment(call)
	if p == nil {
		return nil
	}
	head, end := &g.Nodes[p.Entry], &g.Nodes[p.Return]
	f := &g.Fragments[p.Fragment]
	if (len(head.Body) != 3 && len(head.Body) != 4) || len(head.Body[0]) == 0 {
		return nil
	}
	ld, read := indexedStreamLoad(head.Body[0], head.Start.Address, p.Width)
	inc, step := single[ir.IncReg](head.Body[1])
	if !read || !step || inc != (ir.IncReg{Reg: ir.Y, Delta: p.Step}) {
		return nil
	}
	p.PointerDP = ld.Read.Seg.Offset
	p.LoadNZ = ld.NZ
	if p.Entry == p.Return && len(f.Members) == 1 && len(head.Body) == 3 {
		return p
	}

	// Preserve the flag producer. A compare with zero still sets carry.
	if len(head.Body) == 4 {
		testFact, ok := immediateOp(head.Body[2], ir.Compare)
		limit, reg := testFact.Literal.Value, testFact.Reg.Reg
		if !ok || reg != ir.Y || limit > value.Mask(p.IndexWidth) {
			return nil
		}
		cmp := testFact.ALU
		if cmp.Width != p.IndexWidth || cmp.Omit != 0 || cmp.LHS == cmp.RHS {
			return nil
		}
		p.Compare, p.Limit = true, uint16(limit)
	}
	// The nonzero arm bypasses exactly one LDY and one bank increment.
	branch, ok := head.localBranch()
	if !ok || branch != (ir.CondBranch{Flag: ir.ZF, TakeIf: 0}) || len(f.Members) != 3 ||
		head.Exit.Frame != ir.NoFrame || head.Exit.Return != nil || head.Next[1] != p.Return ||
		head.Next[0] == p.Entry || head.Next[0] == p.Return || !slices.Contains(f.Members, head.Next[0]) ||
		len(end.Body) != 1 || p.Width != 1 || p.PointerDP > 253 {
		return nil
	}
	wrap := &g.Nodes[head.Next[0]]
	if wrap.Exit.Frame != ir.NoFrame || wrap.Exit.Return != nil || len(wrap.Next) != 1 || wrap.Next[0] != p.Return ||
		len(wrap.Exit.Edges) != 1 || wrap.Exit.Edges[0].Kind != ir.FlowNext || len(wrap.Body) != 2 || len(wrap.Body[0]) == 0 || len(wrap.Body[1]) == 0 {
		return nil
	}
	reload, advance := wrap.Body[0], wrap.Body[1]
	if _, first := single[ir.IncMem](reload); first {
		reload, advance = advance, reload
		p.BankFirst = true
	}
	reset, valid := ir.LoadFacts(reload)
	k := reset.Literal
	bank, update := single[ir.IncMem](advance)
	if !valid || !reset.Immediate || k.Width != p.IndexWidth || k.Value > value.Mask(p.IndexWidth) ||
		reset.Destination.Reg != ir.Y || reset.Destination.Width != 0 && reset.Destination.Width != p.IndexWidth ||
		!update || bank != (ir.IncMem{Seg: ir.SegRef{Kind: ir.Direct, Offset: p.PointerDP + 2}, Width: 1, Delta: 1}) {
		return nil
	}
	p.Wrap, p.WrapValue = true, uint16(k.Value)
	p.WrapNZ = reset.NZ
	return p
}

// Require one matched call and one closed return, preserving the exact
// status context at the caller continuation. The fragment can be shared
// but its return word always belongs to this particular call.
func (g *Graph) readerFragment(call int) *StreamReader {
	if g == nil || !g.readerNode(call) {
		return nil
	}
	n := &g.Nodes[call]
	s := n.Site
	if s == nil || s.Kind != "jsr" || s.Target == nil || !g.readerNode(s.Entry) ||
		len(s.Resumes) != 1 || len(n.Exit.Edges) != 1 || n.Exit.Edges[0].Kind != ir.FlowResume ||
		n.Exit.Frame != ir.CalleeFrame || n.Exit.Call == nil || n.Exit.Return != nil || len(n.Next) != 0 {
		return nil
	}
	c, ok := single[ir.Call](n.Body[len(n.Body)-1])
	pc, m, x := n.Last.Address, n.Last.M, n.Last.X
	if !ok || n.Exit.Call.Long || n.Exit.Call.Indirect || n.Exit.Call.TableBase != nil ||
		c.Long || c.Indirect || c.TableBase != nil || c.SourcePC == nil || *c.SourcePC != pc ||
		c.Target == nil || *c.Target>>16 != pc>>16 || c.EntryM != m || c.EntryX != x ||
		*s.Target != (ir.HandlerKey{Address: *c.Target, M: m, X: x}) || g.Nodes[s.Entry].Start != *s.Target {
		return nil
	}

	r := s.Resumes[0]
	if r.Guarded || r.Reason != "" || !g.readerNode(r.To) || r.Fragment < 0 || r.Fragment >= len(g.Fragments) {
		return nil
	}
	resume := &g.Nodes[r.To]
	frame := ir.CallFrameAt(pc, false)
	after := frame.Target()
	if n.Exit.Edges[0].PC != after || n.Exit.Edges[0].M != m || n.Exit.Edges[0].X != x ||
		resume.Owner != n.Owner || !sameStatus(n, resume, true) ||
		resume.Start != (ir.HandlerKey{Address: after, M: m, X: x}) {
		return nil
	}
	f := &g.Fragments[r.Fragment]
	if f.Entry != s.Entry || len(f.Returns) != 1 || len(f.Calls)+len(f.Exits) != 0 ||
		!slices.Contains(f.Members, f.Entry) || !slices.Contains(f.Members, f.Returns[0]) {
		return nil
	}
	for _, id := range f.Members {
		if !g.readerNode(id) {
			return nil
		}
		b := &g.Nodes[id]
		if b.Owner != f.Entry || b.Site != nil || b.Exit.Call != nil || !sameStatus(n, b, false) ||
			b.Start.M != m || b.Start.X != x || b.Last.M != m || b.Last.X != x ||
			b.Start.Address>>16 != pc>>16 || b.Last.Address>>16 != pc>>16 {
			return nil
		}
	}
	end := &g.Nodes[f.Returns[0]]
	ret, ok := single[ir.Return](end.Body[len(end.Body)-1])
	if !ok || ret.Long || ret.Interrupt || ret.OwnFrameWord || ret.SourcePC == nil || *ret.SourcePC != end.Last.Address ||
		end.Return != "rts" || end.Exit.Frame != ir.CallerFrame || end.Exit.Return == nil ||
		end.Exit.Return.Long || end.Exit.Return.Interrupt || end.Exit.Return.OwnFrameWord || len(end.Next)+len(end.Exit.Edges) != 0 {
		return nil
	}
	return &StreamReader{Call: call, Entry: s.Entry, Resume: r.To, Fragment: r.Fragment, Return: f.Returns[0],
		Width: ir.AccumulatorWidth(m), IndexWidth: ir.IndexWidth(x), Step: 1, ReturnWord: frame.Word, M: m, X: x}
}

func (g *Graph) readerNode(id int) bool {
	if id < 0 || id >= len(g.Nodes) {
		return false
	}
	n := &g.Nodes[id]
	return n.Boundary == "" && !n.StateBarrier && !n.Tail && !n.Exit.Opaque && n.Exit.Indexed == nil &&
		len(n.External) == 0 && len(n.Body) > 0 && n.Last.M <= 1 && n.Last.X <= 1
}

// An earlier dead-flag pass may erase the now-overwritten load flags.
func indexedStreamLoad(ins []ir.Op, pc uint32, width int) (ir.LoadFact, bool) {
	f, ok := ir.LoadFacts(ins)
	r, w := f.Read, f.Destination
	return f, ok && !f.Immediate && w.Reg == ir.A && (w.Width == 0 || w.Width == width) &&
		r.Seg.Kind == ir.DPIndirectLong && r.Seg.Offset <= 255 && r.Seg.Bank == nil && r.Seg.Index != nil && *r.Seg.Index == ir.Y &&
		r.Seg.AddressParameter == nil && r.SiteParameter == nil && (r.SitePC == 0 || r.SitePC == pc) && r.Width == width
}
