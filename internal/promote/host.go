package promote

import (
	"slices"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// The game module can have a callback behind three kinds of registers. It runs
// inside the access, sees all of CpuState and can change it. What matters is
// the address an access really has: an index, a pointer, a direct page at
// $2100 or the second byte of a word get there as well as a plain operand. DMA
// gets there too, inside the write that starts it.
//
// An access that cannot reach such a register needs nothing. One that always
// does has a block to itself, with CpuState exact in front of it and taken
// back behind it. For any other the runtime looks at the address before it
// does anything, and a hit hands the block back. The ordinary body then runs
// the instruction, with everything the callback may want to see or change.
// That works only at the start of a block, so the unit is cut there.

// hostReach says whether an access gets to a register with a callback.
type hostReach uint8

const (
	hostNever hostReach = iota
	hostMaybe
	hostAlways
)

// span is a range of addresses. With sometimes, whether there is a callback
// depends on more than the address, so the runtime decides.
type span struct {
	first, last uint32
	sometimes   bool
}

// These lists agree with sr_host_read and sr_host_write in the runtime, whose
// test asks the bus for every address: RDNMI, INIDISP, the ports of the sound
// CPU, and MDMAEN.
var (
	hostReads  = []span{{first: 0x4210, last: 0x4210}}
	hostWrites = []span{{first: 0x2100, last: 0x2100}, {first: 0x2140, last: 0x2143}, {first: 0x420b, last: 0x420b, sometimes: true}}
)

// use is what one operation does at an address.
type use struct{ reads, writes bool }

func (u use) registers() []span {
	var list []span
	if u.reads {
		list = append(list, hostReads...)
	}
	if u.writes {
		list = append(list, hostWrites...)
	}
	return list
}

// uses lists the accesses of an operation that go through the bus. A pointer
// is fetched before the access it is for.
func uses(raw ir.Op) (seg ir.SegRef, width int, u use, ok bool) {
	switch op := raw.(type) {
	case ir.Read:
		return op.Seg, op.Width, use{reads: true}, true
	case ir.Write:
		return op.Seg, op.Width, use{writes: true}, true
	case ir.IncMem:
		return op.Seg, op.Width, use{true, true}, true
	case ir.BitSetMem:
		return op.Seg, op.Width, use{true, true}, true
	case ir.BitClearMem:
		return op.Seg, op.Width, use{true, true}, true
	case ir.PushEffectiveAddress:
		if op.Seg.Kind != ir.AbsoluteBank { // PEI reads, PEA does not
			return ir.SegRef{Kind: ir.Direct, Offset: op.Seg.Offset}, 2, use{reads: true}, true
		}
	}
	return seg, 0, u, false
}

// extent bounds the 24-bit addresses an operand can have. The last one is not
// wrapped, so a range that runs past a bank continues in the next. An operand
// in bank zero wraps there instead, and paged says so. Without a bound known
// is false.
func (f *facts) extent(s ir.SegRef, width int) (first, last uint32, paged, known bool) {
	more := uint32(width - 1)
	index := num{}
	if s.Index != nil {
		index = *f.index(*s.Index)
	}
	at := func(base uint32) (uint32, uint32) { return base + index.Min, base + index.Max + more }
	switch s.Kind {
	case ir.WorkRAM:
		first, last = at(0x7e0000 + s.Offset)
		return first, last, false, true
	case ir.Direct:
		switch f.d.kind {
		case baseConst:
			first, last = at(f.d.c + s.Offset)
		case baseLow:
			first, last = at(s.Offset)
			last += directLimit
		default:
			return 0, 0, true, false
		}
		return first, last, true, true
	case ir.AbsoluteBank:
		// An unknown bank is at worst one that has registers, like the next.
		bank := uint32(0)
		if f.db.kind == baseConst {
			bank = f.db.c
		}
		first, last = at(bank<<16 | s.Offset&0xffff)
		return first, last, false, true
	case ir.Long:
		bank := uint32(0)
		if s.Bank != nil {
			bank = uint32(*s.Bank)
		}
		first, last = at(bank<<16 | s.Offset&0xffff)
		return first, last, false, true
	case ir.DPIndirect, ir.DPIndirectX, ir.StackRelativeIndirectY:
		if f.db.kind != baseConst {
			return 0, 0, false, false
		}
		offset := num{Max: 0xffff}
		if s.Kind == ir.StackRelativeIndirectY {
			offset.Max += f.y.Max
		} else if s.Kind == ir.DPIndirect {
			offset.Max += index.Max
		}
		return f.db.c << 16, f.db.c<<16 + offset.Max + more, false, true
	}
	return 0, 0, false, false
}

// meets reports a register in a range of addresses.
func meets(first, last uint32, paged bool, registers []span) bool {
	hit := func(bank, low, high uint32) bool {
		return bank&0x40 == 0 && slices.ContainsFunc(registers, func(r span) bool { return low <= r.last && high >= r.first })
	}
	if paged {
		if first > 0xffff {
			first, last = first-0x10000, last-0x10000
		}
		return hit(0, first, min(last, 0xffff)) || last > 0xffff && hit(0, 0, last-0x10000)
	}
	for bank := first >> 16; bank <= last>>16; bank++ {
		low, high := uint32(0), uint32(0xffff)
		if bank == first>>16 {
			low = first & 0xffff
		}
		if bank == last>>16 {
			high = last & 0xffff
		}
		if hit(bank&0xff, low, high) {
			return true
		}
	}
	return false
}

// narrow is the range within which an access counts as one to the register
// itself. A byte index stays in it.
const narrow = 0x101

// hosts classifies one access.
func (f *facts) hosts(s ir.SegRef, width int, u use) hostReach {
	if s.Kind == ir.Stack {
		return hostNever // the entry check keeps S in work RAM, $100 below the first register
	}
	first, last, paged, known := f.extent(s, width)
	registers := u.registers()
	switch {
	case !known:
		return hostMaybe
	case !meets(first, last, paged, registers):
		return hostNever
	case s.Index != nil && f.index(*s.Index).Gap.On():
		if g, ok := f.hostGap(s, width, u, 0); ok && g.Within(f.index(*s.Index).Gap) {
			return hostNever
		}
	}
	switch {
	case last-first > narrow:
		return hostMaybe
	}
	registers = slices.DeleteFunc(registers, func(r span) bool { return r.sometimes })
	if meets(first, last, paged, registers) {
		return hostAlways
	}
	return hostMaybe
}

// reachOf classifies a whole instruction, at the facts in front of it.
func (r *routine) reachOf(i int, ins *Instr, raw ir.Op, at *facts) hostReach {
	if move, ok := raw.(ir.BlockMove); ok {
		// Length and direction are only known when it runs.
		if move.SourceBank&0x40 == 0 || move.DestinationBank&0x40 == 0 {
			return hostMaybe
		}
		return hostNever
	}
	b := &r.Blocks[i]
	if _, ok := raw.(ir.IndirectGoto); ok && b.Indirect != 0 && ins == b.last() {
		first, last := uint32(b.Operand), uint32(b.Operand)+2
		if b.Indirect == 0x7c { // in the program's bank, the others are in bank zero
			if b.PC>>16&0x40 != 0 {
				return hostNever
			}
			first, last = first+at.x.Min, last-1+at.x.Max
		}
		if meets(first, last, true, hostReads) {
			return hostMaybe
		}
		return hostNever
	}
	seg, width, u, ok := uses(raw)
	if !ok {
		return hostNever
	}
	if ins.modifies() {
		u = use{reads: true, writes: true}
	}
	reach := at.hosts(seg, width, u)
	if inner, ok := pointer(seg); ok && at.hosts(inner, 3, use{reads: true}) != hostNever {
		reach = hostMaybe
	}
	if reach == hostAlways && (u.reads && u.writes || !plain(raw)) {
		// The ordinary body has steps of its own between the two cycles, and
		// has changed flags by the second. Leave the whole of it to that one.
		return hostMaybe
	}
	return reach
}

// plain says that an operation is nothing but an access.
func plain(raw ir.Op) bool {
	switch raw.(type) {
	case ir.Read, ir.Write:
		return true
	}
	return false
}

// modifies says that an instruction reads memory and writes it back in two
// operations, as a shift does.
func (ins *Instr) modifies() bool {
	reads, writes := false, false
	for _, raw := range ins.Ops {
		switch raw.(type) {
		case ir.Read:
			reads = true
		case ir.Write:
			writes = true
		}
	}
	return reads && writes
}

// visitHosts classifies every instruction of a block from the facts behind the
// block's own checks.
func (r *routine) visitHosts(i int, f facts, visit func(j int, reach hostReach)) {
	b, j := &r.Blocks[i], 0
	r.run(i, &f, func(ins *Instr, raw ir.Op, at *facts, _, _ uint8) {
		for ins != &b.Code[j] {
			j++
		}
		if reach := r.reachOf(i, ins, raw, at); reach != hostNever {
			visit(j, reach)
		}
	})
}

// begins is what the first instruction of a block reaches.
func (r *routine) begins(i int, f facts) (out hostReach) {
	r.visitHosts(i, f, func(j int, reach hostReach) {
		if j == 0 {
			out = max(out, reach)
		}
	})
	return out
}

// alone says that nothing behind the first instruction of a block could rely
// on what a callback changes. Such code works on what was just read, as a poll
// does with its test and its branch.
func (r *routine) alone(i int) bool {
	b := &r.Blocks[i]
	if slices.ContainsFunc(b.Next, func(to Edge) bool { return to.Target < 0 && to.Piece == nil }) {
		return false
	}
	for j := range b.Code[1:] {
		for _, raw := range b.Code[1+j].Ops {
			switch op := raw.(type) {
			case ir.ConstI, ir.ReadReg, ir.WriteReg, ir.SetNZ, ir.CondBranch, ir.Nop:
			case ir.Alu:
				if op.Kind == ir.Add || op.Kind == ir.Sub {
					return false // the decimal flag decides how
				}
			default:
				return false
			}
		}
	}
	return true
}

// request asks for the cuts that this plan misses, and says whether there are
// any. A poll is never cut, see walk.
func (r *routine) request(splits Splits) (more bool) {
	for i := range r.Blocks {
		if b := &r.Blocks[i]; r.owned(i) && b.Poll == "" {
			r.visitHosts(i, r.checked(i), func(j int, reach hostReach) {
				if j > 0 {
					more = splits.add(b.Code[j].PC, Split{Before: true}) || more
				} else if reach == hostAlways && !r.alone(i) {
					more = splits.add(b.Code[0].PC, Split{After: true}) || more
				}
			})
		}
	}
	return more
}

// yields marks a block in which a callback of the host certainly runs.
func (r *routine) yields(i int) bool { return r.Blocks[i].Yields || r.host[i] == hostAlways }

// hostGap is the range of index values with which an access can reach a register
// with a callback, starting from a block in which the index was lower by moved.
// A pointer to work RAM is below it and one to ROM above.
func (f *facts) hostGap(s ir.SegRef, width int, u use, moved uint32) (gap, bool) {
	base := uint32(0)
	switch s.Kind {
	case ir.AbsoluteBank:
		if f.db.kind == baseConst {
			base = f.db.c << 16
		}
	case ir.Long:
		if s.Bank != nil {
			base = uint32(*s.Bank) << 16
		}
	default:
		return gap{}, false
	}
	base += s.Offset & 0xffff
	out, found := gap{}, false
	for bank := base >> 16; bank <= base>>16+1; bank++ {
		for _, r := range u.registers() {
			if bank&0x40 != 0 || bank<<16|r.last < base {
				continue
			}
			g := gap{Hi: min(bank<<16|r.last-base, 0xffff)}
			if first := bank<<16 | r.first; first > base+uint32(width-1) {
				g.Lo = first - base - uint32(width-1)
			}
			if g.Lo > 0xffff {
				continue
			}
			if !found {
				out, found = g, true
			}
			out = gap{Lo: min(out.Lo, g.Lo), Hi: max(out.Hi, g.Hi)}
		}
	}
	// Below moved the index would have wrapped on its way.
	if !found || out.Lo < moved || out.Hi == moved {
		return gap{}, false
	}
	return gap{Lo: out.Lo - moved, Hi: out.Hi - moved}, true
}

// Split asks for a block boundary in front of an instruction or behind it.
type Split struct{ Before, After bool }

// Splits lists boundaries by the address of the instruction.
type Splits map[uint32]Split

// add merges a request and reports whether it was new.
func (s Splits) add(pc uint32, at Split) bool {
	old := s[pc]
	s[pc] = Split{old.Before || at.Before, old.After || at.After}
	return s[pc] != old
}

// cut returns a copy of a unit with more block boundaries. The first part of a
// block keeps its number, because edges and the entry lead to it. What ends
// the block goes with the last part.
func (u *Unit) cut(at Splits) *Unit {
	out := *u
	out.Blocks = slices.Clone(u.Blocks)
	for i := range out.Blocks {
		out.Blocks[i].Next = slices.Clone(out.Blocks[i].Next)
		out.Blocks[i].Dispatch = slices.Clone(out.Blocks[i].Dispatch)
	}
	for i := range u.Blocks {
		b := u.Blocks[i]
		if b.Poll != "" {
			continue // a poll is one block, and the access is its first instruction
		}
		from := i
		for j := 1; j < len(b.Code); j++ {
			if !at[b.Code[j].PC].Before && !at[b.Code[j-1].PC].After {
				continue
			}
			head, start := &out.Blocks[from], b.Code[j].PC
			tail := *head
			ins := &b.Code[j]
			done := slices.IndexFunc(head.Code, func(c Instr) bool { return c.PC == start })
			tail.PC, tail.M, tail.X, tail.Label = ins.PC, ins.M, ins.X, ins.M<<1|ins.X
			tail.Context, tail.Code = ins.Context, head.Code[done:]
			tail.Origin, tail.Yields = len(out.Blocks), false
			head.Code = head.Code[:done:done]
			head.Next = []Edge{{Target: len(out.Blocks), PC: ins.PC, M: ins.M, X: ins.X, Label: ins.M<<1 | ins.X}}
			head.Dispatch, head.Indirect, head.Operand, head.Table = nil, 0, 0, nil
			head.Fixed, head.Banked = false, false
			from = len(out.Blocks)
			out.Blocks = append(out.Blocks, tail)
		}
	}
	return &out
}
