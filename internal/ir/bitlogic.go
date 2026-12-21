package ir

import "github.com/DerrickGold/snesrecomp-go/internal/ir/value"

// Each output bit depends only on the corresponding input bit. Two images
// are therefore a complete truth table, including constant and inverted bits.
type bitTransform struct{ zero, one uint32 }

func logicValue(k AluKind, x, mask uint32) uint32 {
	switch k {
	case And:
		return x & mask
	case Or:
		return x | mask
	case Xor:
		return x ^ mask
	}
	panic("nonlogical ALU")
}

func (v bitTransform) then(k AluKind, m uint32) bitTransform {
	return bitTransform{logicValue(k, v.zero, m), logicValue(k, v.one, m)}
}

const LogicLimit = 6

func logicInput(ops []Op) (logicStep, bool) {
	s, ok := immediateLogic(ops)
	return s, ok && s.op.Omit == 0 && s.k.Value <= value.Mask(s.op.Width) && (s.op.Width == s.write.Width || s.op.Width == 1 && s.write.Width == 0)
}

// Predicate represents (input & Mask == Bits) == Equal. A constant branch
// is not evidence for waiting on a device.
type Predicate struct {
	Mask, Bits uint32
	Equal      bool
}

func (v bitTransform) predicate(br CondBranch) (Predicate, bool) {
	equal := br.TakeIf == 1
	if br.TakeIf != 0 && br.TakeIf != 1 {
		return Predicate{}, false
	}
	switch br.Flag {
	case N:
		v.zero &= 128
		v.one &= 128
		equal = !equal
	case ZF:
	default:
		return Predicate{}, false
	}
	mask := v.zero ^ v.one
	return Predicate{mask, v.zero, equal}, mask != 0 && v.zero&v.one == 0
}

// NormalizeBeam keeps the actual read, ALU operations, and branch intact.
// The caller must also establish the byte mode, bank and exact self edge.
func NormalizeBeam(block [][]Op) (Predicate, bool) {
	if len(block) < 3 || len(block) > LogicLimit+2 || len(block[len(block)-1]) != 1 {
		return Predicate{}, false
	}
	br, ok := block[len(block)-1][0].(CondBranch)
	if !ok {
		return Predicate{}, false
	}
	v := bitTransform{one: 255}
	first := block[0]
	r, _, load := byteLoad(first)
	if !load {
		if len(first) == 0 {
			return Predicate{}, false
		}
		var read bool
		r, read = first[0].(Read)
		m, ok := fusedByteAnd(first, r)
		if !read || !ok || r.Width != 1 || r.SitePC != 0 || r.SiteParameter != nil || m > 255 {
			return Predicate{}, false
		}
		v.one = m
	}
	if r.Seg != (SegRef{Kind: AbsoluteBank, Offset: 0x4212}) {
		return Predicate{}, false
	}
	for _, ops := range block[1 : len(block)-1] {
		s, ok := logicInput(ops)
		if !ok || s.op.Width != 1 {
			return Predicate{}, false
		}
		v = v.then(s.op.Kind, s.k.Value)
	}
	return v.predicate(br)
}

// Enumerate candidate instruction forms shortest first. For a fixed form,
// solve all bit positions in parallel. Each immediate-bit assignment covers
// a subset of positions, which can be chosen independently. At most 3*2 +
// 9*4 assignments are checked. Never remove the final NZ producer.
func (v bitTransform) synthesize(width, budget int) ([]AluKind, []uint32) {
	all := value.Mask(width)
	kinds := [...]AluKind{And, Or, Xor}
	for n := 1; n <= 2 && n <= budget; n++ {
		forms := 3
		if n == 2 {
			forms = 9
		}
		for f := 0; f < forms; f++ {
			form := [2]AluKind{kinds[f%3], kinds[f/3]}
			var imm [2]uint32
			left := all
			for choice := 0; choice < 1<<n; choice++ {
				trial := bitTransform{one: all}
				for i, k := range form[:n] {
					var mask uint32
					if choice&(1<<i) != 0 {
						mask = all
					}
					trial = trial.then(k, mask)
				}
				matched := left &^ ((trial.zero ^ v.zero) | (trial.one ^ v.one))
				for i := 0; i < n; i++ {
					if choice&(1<<i) != 0 {
						imm[i] |= matched
					}
				}
				left &^= matched
				if left == 0 {
					return form[:n], imm[:n]
				}
			}
		}
	}
	return nil, nil
}

// SearchLogic returns a strictly shorter replacement and the consumed
// prefix length. Only pure accumulator instructions with consistent write
// semantics qualify. The last instruction retains its original SSA outputs.
func SearchLogic(span [][]Op) ([][]Op, int) {
	var steps [LogicLimit]logicStep
	var tr bitTransform
	n := 0
	for _, ops := range span {
		if n == LogicLimit {
			break
		}
		s, ok := logicInput(ops)
		if !ok || n > 0 && (s.op.Width != steps[0].op.Width || s.write.Width != steps[0].write.Width) {
			break
		}
		if n == 0 {
			tr.one = value.Mask(s.op.Width)
		}
		steps[n] = s
		n++
		tr = tr.then(s.op.Kind, s.k.Value)
	}
	if n < 2 {
		return nil, 0
	}
	form, imm := tr.synthesize(steps[0].op.Width, n-1)
	if len(form) == 0 {
		return nil, 0
	}
	out := make([][]Op, len(form))
	for i, k := range form {
		s := steps[n-len(form)+i]
		s.k.Value = imm[i]
		s.op.Kind = k
		out[i] = []Op{s.k, s.read, s.op, s.write}
	}
	return out, n
}
