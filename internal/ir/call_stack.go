package ir

// RegisterStack tracks the direction and width of a single stack access.
// A push writes guest memory and a pull can observe an aliasing store.
type RegisterStack struct {
	Reg   Reg
	Width int
	Pull  bool
}

// CallStackOp restricts general stack facts to private scalar call frames.
func CallStackOp(ins []Op) (RegisterStack, bool) {
	p, ok := StackFacts(ins)
	return p, ok && IsGeneralRegister(p.Reg)
}

// StackFacts also covers fixed-width interrupt saves and restores.
// A dynamic A/X/Y needs an established mode at this instruction.
func StackFacts(ins []Op) (RegisterStack, bool) {
	if len(ins) != 1 {
		return RegisterStack{}, false
	}
	p, ok := StackEffect(ins[0], unknownMode, unknownMode)
	return p, ok && p.Reg != "" && p.Width != 0
}

func (p RegisterStack) effects() (read, write ContinuationState) {
	if !p.Pull {
		return changedField(p.Reg), 0
	}
	// A byte pulled into A keeps B, like any other narrow write.
	e, _ := FieldEffects(WriteReg{Reg: p.Reg, Width: p.Width}, unknownMode, unknownMode)
	read, _, write = e.whole()
	return read | ChangedP, write | ChangedP | ChangedZ | ChangedN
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
