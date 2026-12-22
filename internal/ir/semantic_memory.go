package ir

// ForwardWRAM joins a short prefix ending in a redundant read. The default
// proof is a literal physical WRAM offset. guarded=true is for preflighted
// WRAM regions only, after their *original* entry checks have been kept.
func ForwardWRAM(code [][]Op, guarded bool) ([]Op, int) {
	return forwardWRAM(code, guarded, false)
}

// ForwardPhysical permits indexed physical WRAM only after wholeAddress
// proves the full 16-bit index range safe. A change to the index or any
// unproved intervening store still ends the search.
func ForwardPhysical(code [][]Op) ([]Op, int) {
	return forwardWRAM(code, false, true)
}

func forwardWRAM(code [][]Op, guarded, proofs bool) ([]Op, int) {
	if len(code) < 2 {
		return nil, 0
	}
	var combined []Op
	var source Value
	var address SegRef
	var width int
	have, wide := false, false
	inputs := map[Value]int{}
	indexed := func(s SegRef) Reg {
		if s.Index == nil {
			return ""
		}
		return *s.Index
	}
	same := func(s SegRef, w int) bool {
		return s.Kind == address.Kind && s.Offset == address.Offset && indexed(s) == indexed(address) && w == width
	}
	for i, ins := range code {
		if i >= 5 || len(combined)+len(ins) > 8 {
			return nil, 0
		}
		steps := localInstruction(ins, false)
		if len(steps) == 0 {
			return nil, 0
		}
		if proofs {
			// Distinct instructions may reuse the same temporary numbers.
			// Validate each original value scope *before* renaming them.
			ins = canonicalFrom(ins, 1+8*i)
		}
		for j, raw := range ins {
			var a SegRef
			var w int
			switch op := raw.(type) {
			case Read:
				if !decisionRead(op) {
					return nil, 0
				}
				a, w = op.Seg, op.Width
				inputs[op.Out] = op.Width
			case Write:
				a, w = op.Seg, op.Width
				if !decisionRead(Read{Seg: a, Width: w}) {
					return nil, 0
				}
			case ConstI:
				inputs[op.Out] = op.Width
			case ReadReg:
				inputs[op.Out] = 2
			case Alu:
				if op.Out != nil {
					inputs[*op.Out] = op.Width
				}
			case Shift:
				inputs[op.Out] = op.Width
			}
			if w != 0 {
				if !guarded && (a.Kind != WorkRAM || a.Index != nil && !proofs) {
					return nil, 0
				}
				if i == 0 {
					address, width, have = a, w, true
					switch op := raw.(type) {
					case Read:
						source, wide = op.Out, false
					case Write:
						source, wide = op.Src, inputs[op.Src] > w
					}
				} else if r, ok := raw.(Read); ok && have && same(a, w) && j == 0 {
					// The materialized read zero-extends. A full register
					// feeding an 8-bit store is only interchangeable for
					// consumers that independently mask its high byte.
					tail, ok := replaceRead(ins[1:], r.Out, source, wide)
					if !ok {
						return nil, 0
					}
					// Check SSA identities before sharing the value scope.
					if _, ok := checkScalarInstruction(append(append([]Op{}, combined...), ins...), true, decisionRead); !ok {
						return nil, 0
					}
					return append(combined, tail...), i + 1
				} else if _, store := raw.(Write); store {
					// Only disjoint, non-indexed offsets in one address
					// space prove non-aliasing without extra guards.
					if !have || !independentStore(a, w, address, width) {
						return nil, 0
					}
				}
			}
			if have && address.Index != nil && steps[j].Write.Has(*address.Index) {
				return nil, 0
			}
			combined = append(combined, raw)
		}
		if !have {
			return nil, 0
		}
	}
	return nil, 0
}

// replaceRead substitutes one temporary in the rest of an instruction. A wide
// source has unrelated high bytes and may only reach consumers of a byte.
// Policy: a tail that computes with ALU, shift or bit test operations keeps
// its own read of a wide source, even where those would consume one byte.
func replaceRead(tail []Op, from, to Value, wide bool) ([]Op, bool) {
	out := make([]Op, len(tail))
	used := false
	use := func(v Value) Value {
		if v == from {
			return to
		}
		return v
	}
	for i, raw := range tail {
		uses, ok := ValueUses(raw)
		if !ok {
			return nil, false
		}
		for _, u := range uses {
			if u.Value != from {
				continue
			}
			if wide && u.Width != 1 {
				return nil, false
			}
			used = true
		}
		switch op := raw.(type) {
		case Alu:
			if wide {
				return nil, false
			}
			op.LHS, op.RHS = use(op.LHS), use(op.RHS)
			out[i] = op
		case Shift:
			if wide {
				return nil, false
			}
			op.Src = use(op.Src)
			out[i] = op
		case BitTest:
			if wide {
				return nil, false
			}
			op.Operand = use(op.Operand)
			out[i] = op
		case WriteReg:
			op.Src = use(op.Src)
			out[i] = op
		case SetNZ:
			op.Src = use(op.Src)
			out[i] = op
		case Write:
			op.Src = use(op.Src)
			out[i] = op
		case ReadReg, ConstI:
			out[i] = op
		default:
			return nil, false
		}
	}
	return out, used
}

// ForwardChecked is only for the body of a WRAMBlock. Entry guards and
// the generic path are built from the unmodified instruction sequence.
func ForwardChecked(body [][]Op) [][]Op {
	var out [][]Op
	for len(body) > 0 {
		ops, n := ForwardWRAM(body, true)
		if n == 0 {
			ops, n = body[0], 1
		}
		out = append(out, ops)
		body = body[n:]
	}
	return out
}

// GuardedForward proves all address expressions in the original prefix.
// The miss path re-executes the *original*, independent bus operations.
func GuardedForward(code [][]Op) ([]Op, int, WRAMBlock) {
	ops, n := ForwardWRAM(code, true)
	var b WRAMBlock
	var cursor wramCursor
	for _, ins := range code[:n] {
		reads, ok := decisionInstruction(ins, true)
		if !ok || !cursor.append(&b, ins, reads) {
			return nil, 0, WRAMBlock{}
		}
	}
	return ops, n, b
}

// ForwardProofReads works only on a private, preflighted graph copy.
// A uniquely owned straight edge can share an SSA scope across its seam.
// Keep entry guards, guest PCs, stack pushes and return ownership intact.
func (s *LeafSummary) ForwardProofReads() *LeafSummary {
	if s.Graph == nil {
		return s
	}
	g := *s.Graph
	g.Nodes = append([]LeafNode(nil), g.Nodes...)
	pred := make([]int, len(g.Nodes))
	for _, n := range g.Nodes {
		if n.Next >= 0 {
			pred[n.Next]++
		}
		if n.Branch != nil && n.Taken >= 0 {
			pred[n.Taken]++
		}
	}
	for i := range g.Nodes {
		a := &g.Nodes[i]
		if a.Next <= 0 || pred[a.Next] != 1 || a.Branch != nil || a.Push != nil || a.Repeat != 0 || a.Copy != nil {
			continue
		}
		b := &g.Nodes[a.Next]
		if b.Repeat != 0 || b.Copy != nil || len(b.Body) == 0 {
			continue
		}
		for k := len(a.Body) - 1; k >= 0 && len(a.Body)-k < 5; k-- {
			left := len(a.Body) - k
			span := append(a.Body[k:len(a.Body):len(a.Body)], b.Body[:min(len(b.Body), 5-left)]...)
			merged, count := forwardWRAM(span, true, true)
			if count <= left {
				continue
			}
			a.Body = append(a.Body[:k:k], merged)
			b.Body = b.Body[count-left:]
			break
		}
	}
	out := *s
	out.Graph = &g
	return &out
}
