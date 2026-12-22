package ir

// byteLoad checks the SSA links, including the optional NZ update left by
// liveness. A live-width accumulator write needs a runtime M=1 guard.
func byteLoad(ops []Op) (Read, bool, bool) {
	return byteLoadInto(ops, A)
}

func byteLoadInto(ops []Op, reg Reg) (Read, bool, bool) {
	load, ok := LoadFacts(ops)
	read, w := load.Read, load.Destination
	if !ok || load.Immediate || read.Width != 1 || read.SitePC != 0 || read.SiteParameter != nil ||
		read.Seg.AddressParameter != nil || read.Seg.Bank != nil || w.Reg != reg || reg == A && w.Width == 2 {
		return Read{}, false, false
	}
	return read, load.NZ, true
}

// BeamPoll proves that another iteration reading the same status byte
// repeats the same register and flag effects. The caller must verify a
// taken self-edge. This is deliberately stricter than ClassifyWait.
func BeamPoll(block [][]Op) bool {
	if len(block) < 2 || len(block) > 3 || len(block[0]) == 0 || len(block[len(block)-1]) != 1 {
		return false
	}
	br, ok := BranchFacts(block[len(block)-1])
	if !ok {
		return false
	}
	first := block[0]
	read, ok := first[0].(Read)
	if !ok || read.Width != 1 || read.SitePC != 0 || read.SiteParameter != nil ||
		read.Seg != (SegRef{Kind: AbsoluteBank, Offset: 0x4212}) {
		return false
	}
	if len(first) == 2 && len(block) == 2 {
		if _, ok := BitFacts(first); ok {
			return br.Flag == ZF || br.Flag == N || br.Flag == V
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
		shift, dst, ok := ShiftFacts(test)
		return ok && dst.Reg == A && shift.Kind == LSR && shift.Width == 1 && dst.Width != 2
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
			bit, ok := BitFacts(test)
			return ok && bit.ZOnly && br.Flag == ZF && bit.Width == 1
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

// PlanPPUWrites stops before the first unsupported operation. Record only
// prefixes whose last load defines both the accumulator and the final NZ.
// The runtime validates the entire source range before its first write.
func PlanPPUWrites(code [][]Op) (PPUWriteRun, bool) {
	var p PPUWriteRun
	var best PPUWriteRun
	loads := 0
	lastNZ := false
	for len(code) > 0 {
		store, n := programStore(code)
		if n == 0 || store.Width != 1 || store.Address > 0x2133 {
			break
		}
		w := PPUWrite{Port: store.Address - 0x2100}
		if store.Load == nil {
			if store.Reg != "" || store.Constant != 0 {
				break
			}
			w.Zero = true
		} else {
			// The table emitter consumes original source slots, so a
			// forwarded single instruction belongs to the program emitter.
			s := store.Load.Source
			if n != 2 || s.Kind == "" || store.Reg != A {
				break
			}
			var index Reg
			if s.Index != nil {
				index = *s.Index
			}
			if loads > 0 && (p.Direct != (s.Kind == Direct) || p.Index != index) {
				break
			}
			w.Offset, p.Direct, p.Index = s.Offset, s.Kind == Direct, index
			lastNZ = store.Load.NZ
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
