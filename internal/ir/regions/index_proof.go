package regions

import "github.com/DerrickGold/snesrecomp-go/internal/ir"

// Tokens name individual bytes of the two index registers at the loop
// header. Only use them with the preflight that excludes every alias of
// the active stack. A pull restores the fact only if all predecessors
// agree on every byte, including across calls and internal loop edges.
type indexFacts struct {
	changed ir.ContinuationState
	saved   [maxStateStack]byte
}

func (f *indexFacts) step(ins []ir.Op, depth *int) {
	op, ok := ir.CallStackOp(ins)
	if !ok {
		for _, v := range ins {
			f.changed |= ir.RegionIndexWrites(v)
		}
		return
	}
	var token byte
	var bit ir.ContinuationState
	switch op.Reg {
	case ir.X:
		token, bit = 1, ir.ChangedX
	case ir.Y:
		token, bit = 3, ir.ChangedY
	}
	// A word is pushed high byte first. Number bytes by significance
	// so a later one-byte pull can only restore the original low byte.
	if !op.Pull {
		for i := 0; i < op.Width; i++ {
			var b byte
			if token != 0 && f.changed&bit == 0 {
				b = token + byte(ir.PushedByte(op.Width, i))
			}
			f.saved[*depth+i] = b
		}
		*depth += op.Width
		return
	}
	*depth -= op.Width
	f.changed &^= bit
	for i := 0; i < op.Width; i++ {
		if f.saved[*depth+i] != token+byte(ir.PushedByte(op.Width, i)) {
			f.changed |= bit
		}
		f.saved[*depth+i] = 0
	}
}

// Revisit joins on loss of a header value. Do not feed a completed
// iteration back into this analysis: the next header is a new origin.
func (p *StatePlan) indexInputs() []indexFacts {
	in := make([]indexFacts, len(p.Blocks))
	seen := make([]bool, len(in))
	seen[0] = true
	for changed := true; changed; {
		changed = false
		for i, b := range p.Blocks {
			if !seen[i] {
				continue
			}
			out, depth := in[i], b.StackIn
			for _, ins := range b.Body {
				out.step(ins, &depth)
			}
			for _, dst := range []int{b.Next, b.Taken} {
				if dst <= 0 {
					continue
				}
				edge := out
				clear(edge.saved[min(depth, p.Blocks[dst].StackIn):])
				if !seen[dst] {
					seen[dst] = true
					changed = true
					in[dst] = edge
					continue
				}
				before := in[dst]
				in[dst].changed |= edge.changed
				for j, v := range edge.saved {
					if before.saved[j] != v {
						in[dst].saved[j] = 0
					}
				}
				if in[dst] != before {
					changed = true
				}
			}
		}
	}
	return in
}

// Find the seed along a straight setup path. An alternate entry is
// harmless: the emitted guard validates the actual index and congruence.
func (g *Graph) setupIndex(owner, head int) (int, []ir.Op) {
	seen := map[int]bool{}
	id := -1
	var seed []ir.Op
	var reg ir.Reg
	for i := owner; i != head; {
		n := &g.Nodes[i]
		if seen[i] || n.Owner != owner || n.Site != nil || n.StateBarrier || n.Boundary != "" || len(n.External) != 0 || len(n.Next) != 1 {
			return -1, nil
		}
		seen[i] = true
		for _, ins := range n.Body {
			if seed != nil && writesIndex([][]ir.Op{ins}, reg) {
				id, seed = -1, nil
			}
			if load, ok := ir.LoadFacts(ins); ok && load.Immediate && (load.Destination.Reg == ir.X || load.Destination.Reg == ir.Y) {
				id, seed, reg = i, ins, load.Destination.Reg
			}
		}
		i = n.Next[0]
	}
	return id, seed
}
