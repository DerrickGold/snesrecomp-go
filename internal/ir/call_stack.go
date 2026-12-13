package ir

// RegisterStack is restricted to A/X/Y in native mode, with the width
// established at this instruction. Saving a register really writes guest
// memory. A later pull reads that memory, even when a store has aliased it.
type RegisterStack struct {
	Reg   Reg
	Width int
	Pull  bool
}

func CallStackOp(ins []Op) (RegisterStack, bool) {
	if len(ins) != 1 {
		return RegisterStack{}, false
	}
	var p RegisterStack
	var m, x *uint8
	switch op := ins[0].(type) {
	case PushReg:
		p.Reg, m, x = op.Reg, op.StaticM, op.StaticX
	case PullReg:
		p.Reg, m, x, p.Pull = op.Reg, op.StaticM, op.StaticX, true
	default:
		return p, false
	}
	w := x
	if p.Reg == A {
		w = m
	}
	if !decisionReg(p.Reg) || w == nil || *w > 1 {
		return p, false
	}
	p.Width = 2 - int(*w)
	return p, true
}

func (p RegisterStack) effects() (read, write ContinuationState) {
	if !p.Pull {
		return changedField(p.Reg), 0
	}
	read = ChangedP
	if p.Reg == A && p.Width == 1 {
		read |= ChangedA
	}
	return read, changedField(p.Reg) | ChangedP | ChangedZ | ChangedN
}

// The frame offset counts return images only. Track additional register
// bytes separately so an inlined JSR/JSL can never overwrite its caller's
// saved registers. Every join must have an unambiguous incoming depth.
func (g *LeafGraph) planCallStack() bool {
	seen := make([]bool, len(g.Nodes))
	var visit func(int, int) bool
	visit = func(i, depth int) bool {
		if i < 0 {
			return depth == 0
		}
		n := &g.Nodes[i]
		if seen[i] {
			return n.StackIn == depth
		}
		seen[i] = true
		n.StackIn = depth
		for _, ins := range n.Body {
			op, ok := CallStackOp(ins)
			if !ok {
				continue
			}
			if n.Repeat != 0 {
				return false
			}
			g.RegisterStack = true
			if op.Pull {
				depth -= op.Width
				if depth < 0 {
					return false
				}
			} else {
				depth += op.Width
				g.ExtraBytes = max(g.ExtraBytes, n.FrameBytes+depth)
			}
		}
		if n.Push != nil {
			g.ExtraBytes = max(g.ExtraBytes, n.Push.End()+depth)
		}
		return visit(n.Next, depth) && (n.Branch == nil || visit(n.Taken, depth))
	}
	return visit(0, 0)
}
