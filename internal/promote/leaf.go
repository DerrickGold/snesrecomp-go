package promote

import (
	"fmt"
	"slices"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// Only clone small balanced direct leaves in loops. The original body
// still serves standalone calls and the resume labels still belong to it.
// A clone with any possible handback retains the full unwind path.
func (r *routine) balancedLeaf() bool {
	if !r.closed() || r.piece != 0 || r.movesPB || r.popped || r.height != 1 || r.covered() > 64 || len(r.exits) != 1 {
		return false
	}
	for i, b := range r.Blocks {
		if !r.in[i].seen {
			continue
		}
		if !r.owned(i) || r.calls[i].kind != callNone || b.Poll != "" || r.yields(i) || b.movesStack() || b.leavesUnit() || r.in[i].free {
			return false
		}
		if r.leaves[i] != leaveNone && r.leaves[i] != leaveReturn {
			return false
		}
		for _, e := range b.Next {
			if e.Target < 0 || r.mismatched(i, e.Target) {
				return false
			}
		}
	}
	return true
}

func (r *routine) inLoop(start int) bool {
	seen := make([]bool, len(r.Blocks))
	todo := []int{start}
	seen[start] = true
	for len(todo) > 0 {
		i := todo[len(todo)-1]
		todo = todo[:len(todo)-1]
		for _, e := range r.Blocks[i].Next {
			if e.Target == start {
				return true
			}
			if e.Target >= 0 && !seen[e.Target] && r.owned(e.Target) {
				seen[e.Target] = true
				todo = append(todo, e.Target)
			}
		}
	}
	return false
}

// Find a short path to a normal RTS inside an otherwise open routine.
// Only RAM reads and local arithmetic may precede the return. On a guard
// miss the original body can therefore run from its first instruction.
func (r *routine) earlyPath() []int {
	if !r.open || r.Hooked || !r.short || r.piece != 0 || r.popped || r.movesPB || r.reason != "" {
		return nil
	}
	var find func(int, []int, int) []int
	find = func(i int, path []int, left int) []int {
		if i < 0 || !r.owned(i) || r.in[i].free || r.in[i].depth != 0 || slices.Contains(path, i) {
			return nil
		}
		b := &r.Blocks[i]
		left -= len(b.Code)
		if left < 0 || r.calls[i].kind != callNone || r.yields(i) || b.Poll != "" || b.Table != nil || b.leavesUnit() || b.Indirect != 0 || b.M != r.Key.M || b.X != r.Key.X {
			return nil
		}
		ok := true
		f := r.checked(i)
		r.run(i, &f, func(_ *Instr, op ir.Op, at *facts, _, _ uint8) {
			switch v := op.(type) {
			case ir.Read:
				p, known := at.classify(v.Seg, v.Width)
				ok = ok && known && p.kind == placeRAM
			case ir.Nop, ir.ReadReg, ir.WriteReg, ir.Alu, ir.SetNZ, ir.ConstI, ir.Goto, ir.CondBranch, ir.Return, ir.IncReg, ir.Shift, ir.BitTest:
			default:
				ok = false
			}
		})
		if !ok {
			return nil
		}
		path = append(path, i)
		if r.leaves[i] == leaveReturn {
			return path
		}
		if r.leaves[i] != leaveNone {
			return nil
		}
		for _, to := range b.Next {
			if to.Target >= 0 && to.M == b.M && to.X == b.X && !r.mismatched(i, to.Target) {
				if result := find(to.Target, path, left); result != nil {
					return result
				}
			}
		}
		return nil
	}
	return find(r.Entry, nil, 12)
}

func (w *writer) earlyCall(i int, c call) string {
	if !w.returnsEnabled || c.kind != callOpen || c.op.Long || w.Blocks[i].Banked || len(w.Blocks[i].Next) != 1 {
		return ""
	}
	t := c.target
	next := w.Blocks[i].Next[0]
	if t.Key.M != next.M || t.Key.X != next.X {
		return ""
	}
	path := t.earlyPath()
	if len(path) == 0 {
		return ""
	}
	a := &writer{routine: t, ordinary: w.ordinary, stops: map[int]bool{}, goes: map[int][]int{}, attempt: map[int]int{}}
	for j, n := range path {
		if j+1 < len(path) {
			a.attempt[n] = path[j+1]
		}
		a.block(n)
	}
	for _, n := range path {
		if a.stops[n] {
			fmt.Fprintf(&a.b, "  S%d: return 1;\n", n)
		}
	}
	if a.err != nil || a.sites.Len() != 0 || len(a.resumes) != 0 {
		return ""
	}
	name := fmt.Sprintf("%s_early%d", w.symbol(), i)
	fmt.Fprintf(&w.sites, "static int %s(CpuState *cpu, uint8 *sp) {\n%s", name, a.functionBody())
	return name
}
