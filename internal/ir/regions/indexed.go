package regions

import (
	"slices"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// IndexedLoop describes an immediate seed in the preheader, a stepped
// index at the latch and a conditional backedge. A compared bound or a
// sign test does not establish a trip count. Retain the exact calls whose
// fragments contain explicit index writes or unresolved exits.
type IndexedLoop struct {
	Loop, Preheader, Latch int
	Index                  ir.Reg
	Seed                   uint32
	Step                   int
	Compare                *uint32 `json:",omitempty"`
	Repeat                 ir.CondBranch
	IndexWrites            []int `json:",omitempty"`
	StackPairs             []int `json:",omitempty"`
	WritingCalls           []int `json:",omitempty"`
	OpenCalls              []int `json:",omitempty"`
}

func (g *Graph) indexedLoop(i int) *IndexedLoop {
	l := &g.Loops[i]
	if len(l.Calls) == 0 || len(l.Guards) != 0 || len(l.Entries) != 1 || len(l.Exits) != 1 || l.Exits[0].Reason != "branch" {
		return nil
	}
	head, latch := l.Entries[0], l.Exits[0].At
	owner := g.Nodes[head].Owner
	n := &g.Nodes[latch]
	pre, ins := g.setupIndex(owner, head)
	if n.Owner != owner {
		return nil
	}
	if len(ins) != 2 && len(ins) != 3 {
		return nil
	}
	seed, literal := ins[0].(ir.ConstI)
	set, write := ins[1].(ir.WriteReg)
	if !literal || !write || seed.Out != set.Src || (set.Reg != ir.X && set.Reg != ir.Y) || seed.Width != 2-int(g.Nodes[head].Start.X) {
		return nil
	}
	if len(ins) == 3 {
		z, ok := ins[2].(ir.SetNZ)
		if !ok || z.Src != seed.Out {
			return nil
		}
	}
	b, ok := n.localBranch()
	if !ok || n.Next[1] != head || n.Next[0] != l.Exits[0].To || len(n.Body) < 2 ||
		(b.Flag != ir.N && b.Flag != ir.ZF) || (b.TakeIf != 0 && b.TakeIf != 1) {
		return nil
	}
	p := &IndexedLoop{Loop: i, Preheader: pre, Latch: latch, Index: set.Reg, Seed: seed.Value, Repeat: b}
	end := len(n.Body) - 1
	if v, r, yes := immediateALU(n.Body[end-1], ir.Compare); yes {
		if r != p.Index {
			return nil
		}
		p.Compare = &v
		end--
	}
	p.Step, end = latchStep(n.Body[:end], p.Index, p.Compare != nil)
	if p.Step == 0 {
		return nil
	}
	for _, id := range l.Members {
		m := &g.Nodes[id]
		if m.Owner != owner || m.Boundary != "" || m.StateBarrier || m.Tail {
			return nil
		}
		body := m.Body
		if id == latch {
			body = body[:end]
		}
		if writesIndex(body, p.Index) {
			p.IndexWrites = append(p.IndexWrites, id)
		}
	}
	for _, c := range l.Calls {
		if g.indexStackPair(c, p.Index) {
			p.StackPairs = append(p.StackPairs, c.At)
		}
		writes, open := g.indexEffects(c.Fragment, p.Index)
		if writes {
			p.WritingCalls = append(p.WritingCalls, c.At)
		}
		if open {
			p.OpenCalls = append(p.OpenCalls, c.At)
		}
	}
	return p
}

// Keep the push/call/pull evidence separate from the write set.
// A matching width says nothing about aliasing of the guest stack.
func (g *Graph) indexStackPair(c Invoke, index ir.Reg) bool {
	before, after := g.Nodes[c.At].Body, g.Nodes[c.Resume].Body
	if len(before) < 2 || len(after) == 0 {
		return false
	}
	_, call := single[ir.Call](before[len(before)-1])
	push, a := ir.CallStackOp(before[len(before)-2])
	pull, b := ir.CallStackOp(after[0])
	return call && a && b && !push.Pull && pull.Pull && push.Reg == index && pull.Reg == index && push.Width == pull.Width
}

// Trace only the actual return contract at this call. A PHX/PLX pair
// counts as a write until stack disjointness can be established.
func (g *Graph) indexEffects(root int, index ir.Reg) (writes, open bool) {
	seen := map[int]bool{}
	pending := []int{root}
	for len(pending) > 0 {
		id := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		if seen[id] {
			continue
		}
		seen[id] = true
		f := &g.Fragments[id]
		open = open || len(f.Exits) > 0
		for _, m := range f.Members {
			writes = writes || writesIndex(g.Nodes[m].Body, index)
			open = open || g.Nodes[m].StateBarrier || g.Nodes[m].Tail
		}
		for _, c := range f.Calls {
			pending = append(pending, c.Fragment)
		}
	}
	return
}

// latchStep returns the stride and the prefix before the counter update.
// An explicit compare reads the register afresh. Independent work (for
// example advancing a second cursor) can separate it from the update.
// A branch testing the step flags directly must still be adjacent. The
// caller proves the prefix and all other paths preserve the counter.
func latchStep(body [][]ir.Op, r ir.Reg, compared bool) (step, prefix int) {
	prefix = len(body)
	if compared {
		for prefix > 0 && !writesIndex(body[prefix-1:prefix], r) {
			prefix--
		}
	}
	for prefix > 0 {
		inc, ok := single[ir.IncReg](body[prefix-1])
		if !ok || inc.Reg != r {
			break
		}
		if _, valid := ir.LocalRegisterEffect(inc); !valid {
			return 0, len(body)
		}
		step += inc.Delta
		prefix--
	}
	return step, prefix
}

func writesIndex(body [][]ir.Op, index ir.Reg) bool {
	for _, ops := range body {
		if slices.ContainsFunc(ops, func(raw ir.Op) bool {
			switch op := raw.(type) {
			case ir.IncReg:
				return op.Reg == index
			case ir.WriteReg:
				return op.Reg == index
			case ir.Transfer:
				return op.Destination == index
			case ir.PullReg:
				return op.Reg == index
			case ir.BlockMove:
				return true
			}
			return false
		}) {
			return true
		}
	}
	return false
}
