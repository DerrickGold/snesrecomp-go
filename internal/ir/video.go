package ir

// byteLoad checks the SSA links, including the optional NZ update left by
// liveness. A live-width accumulator write needs a runtime M=1 guard.
func byteLoad(ops []Op) (Read, bool, bool) {
	return byteLoadInto(ops, A)
}

func byteLoadInto(ops []Op, reg Reg) (Read, bool, bool) {
	if len(ops) != 2 && len(ops) != 3 {
		return Read{}, false, false
	}
	read, r := ops[0].(Read)
	write, w := ops[1].(WriteReg)
	// With X=1, width specialization can store the zero-extended byte
	// into a full index register. A must always preserve its high byte.
	if !r || !w || read.Width != 1 || read.SitePC != 0 || read.SiteParameter != nil ||
		read.Seg.AddressParameter != nil || read.Seg.Bank != nil ||
		write.Reg != reg || write.Src != read.Out || write.Width < 0 || write.Width > 2 ||
		(reg == A && write.Width == 2) {
		return Read{}, false, false
	}
	if len(ops) == 3 {
		nz, ok := ops[2].(SetNZ)
		if !ok || nz.Width != 1 || nz.Src != read.Out {
			return Read{}, false, false
		}
	}
	return read, len(ops) == 3, true
}

// BeamPoll proves that another iteration reading the same status byte
// repeats the same register and flag effects. The caller must verify a
// taken self-edge. This is deliberately stricter than ClassifyWait.
func BeamPoll(block [][]Op) bool {
	if len(block) < 2 || len(block) > 3 || len(block[0]) == 0 || len(block[len(block)-1]) != 1 {
		return false
	}
	br, ok := block[len(block)-1][0].(CondBranch)
	if !ok || (br.TakeIf != 0 && br.TakeIf != 1) {
		return false
	}
	first := block[0]
	read, ok := first[0].(Read)
	if !ok || read.Width != 1 || read.SitePC != 0 || read.SiteParameter != nil ||
		read.Seg != (SegRef{Kind: AbsoluteBank, Offset: 0x4212}) {
		return false
	}
	if len(first) == 2 && len(block) == 2 {
		if bit, ok := first[1].(BitTest); ok {
			return !bit.ZOnly && bit.Width == 1 && bit.Operand == read.Out &&
				(br.Flag == ZF || br.Flag == N || br.Flag == V)
		}
	}
	if br.Flag == C && len(block) == 3 {
		// A fresh LDA followed by LSR A moves bit zero into carry.
		// ROR is not equivalent because it also consumes the old carry.
		_, _, load := byteLoad(first)
		test := block[1]
		if !load || len(test) != 3 {
			return false
		}
		src, a := test[0].(ReadReg)
		shift, b := test[1].(Shift)
		dst, c := test[2].(WriteReg)
		return a && b && c && src.Reg == A && shift.Kind == LSR && shift.Width == 1 && shift.Src == src.Out &&
			dst.Reg == A && dst.Src == shift.Out && (dst.Width == 0 || dst.Width == 1)
	}
	if br.Flag != ZF && br.Flag != N {
		return false
	}
	if _, nz, load := byteLoad(first); load {
		if len(block) == 2 {
			return nz
		}
		test := block[1]
		if len(test) == 2 {
			k, a := test[0].(ConstI)
			bit, b := test[1].(BitTest)
			return a && b && bit.ZOnly && br.Flag == ZF && bit.Width == 1 &&
				k.Width == 1 && bit.Operand == k.Out
		}
		step, match := immediateLogic(test)
		return match && step.op.Kind == And && step.op.Width == 1 &&
			step.write.Width != 2 && step.op.Omit == 0
	}
	_, ok = fusedByteAnd(first, read)
	return len(block) == 2 && ok
}

// FuseSemantic can fold LDA / AND into one instruction. Check the
// forwarded operand and any retained packed status update as well.
// The caller validates the leading byte read and its address.
func fusedByteAnd(first []Op, read Read) (uint32, bool) {
	if len(first) != 4 && len(first) != 5 {
		return 0, false
	}
	if len(first) == 5 {
		nz, ok := first[1].(SetNZ)
		if !ok || nz.Width != 1 || nz.Src != read.Out {
			return 0, false
		}
	}
	tail := first[len(first)-3:]
	k, a := tail[0].(ConstI)
	op, b := tail[1].(Alu)
	wr, c := tail[2].(WriteReg)
	return k.Value, a && b && c && k.Width == 1 && op.Kind == And && op.Width == 1 && op.Omit == 0 &&
		op.LHS == read.Out && op.RHS == k.Out && k.Out != read.Out && op.Out != nil &&
		*op.Out != read.Out && *op.Out != k.Out && wr.Src == *op.Out && wr.Reg == A &&
		(wr.Width == 0 || wr.Width == 1)
}

// PPUWriteRun is a single-entry sequence of byte loads from low WRAM
// followed by byte stores through DB. All loads have one base expression.
// Explicit zero stores must still update the PPU's internal latches.
type PPUWriteRun struct {
	Count  int
	Direct bool
	Index  Reg
	Writes []PPUWrite
}

type PPUWrite struct {
	Offset uint32
	Port   uint32
	Zero   bool
}

func ppuStore(ops []Op) (PPUWrite, bool) {
	if len(ops) != 2 {
		return PPUWrite{}, false
	}
	w, ok := ops[1].(Write)
	if !ok || w.Width != 1 || w.Seg.Offset < 0x2101 || w.Seg.Offset > 0x2133 ||
		w.Seg != (SegRef{Kind: AbsoluteBank, Offset: w.Seg.Offset}) {
		// $2100 can invoke a game callback. DMA, APU and WRAM ports
		// have their own semantics and are also outside this range.
		return PPUWrite{}, false
	}
	out := PPUWrite{Port: w.Seg.Offset - 0x2100}
	switch v := ops[0].(type) {
	case ReadReg:
		return out, v.Reg == A && v.Out == w.Src
	case ConstI:
		out.Zero = true
		return out, v.Width == 1 && v.Value == 0 && v.Out == w.Src
	}
	return PPUWrite{}, false
}

// PlanPPUWrites stops before the first unsupported operation. Record only
// prefixes whose last load defines both the accumulator and the final NZ.
// The runtime validates the entire source range before its first write.
func PlanPPUWrites(code [][]Op) (PPUWriteRun, bool) {
	var p PPUWriteRun
	var best PPUWriteRun
	loads := 0
	lastNZ := false
	for len(code) > 0 {
		n := 1
		w, store := ppuStore(code[0])
		if !store || !w.Zero {
			if len(code) < 2 {
				break
			}
			r, nz, ok := byteLoad(code[0])
			if !ok {
				break
			}
			s := r.Seg
			if !(s.Kind == Direct && s.Offset < 0x100 ||
				(s.Kind == AbsoluteBank || s.Kind == WorkRAM) && s.Offset < 0x2000) {
				break
			}
			var index Reg
			if s.Index != nil {
				index = *s.Index
				if index != X && index != Y {
					break
				}
			}
			if loads > 0 && (p.Direct != (s.Kind == Direct) || p.Index != index) {
				break
			}
			w, store = ppuStore(code[1])
			if !store || w.Zero {
				break
			}
			w.Offset, p.Direct, p.Index = s.Offset, s.Kind == Direct, index
			n, lastNZ = 2, nz
			loads++
		}
		p.Writes = append(p.Writes, w)
		p.Count += n
		code = code[n:]
		if loads >= 4 && lastNZ {
			best = p
		}
	}
	return best, best.Count != 0
}
