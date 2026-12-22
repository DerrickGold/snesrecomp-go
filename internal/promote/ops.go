package promote

import (
	"cmp"
	"fmt"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

func temp(v ir.Value) string { return fmt.Sprintf("t%d", v.ID) }

// local names the variable that holds a register at the current width.
func local(r ir.Reg, m uint8) string {
	switch r {
	case ir.X:
		return "x"
	case ir.Y:
		return "y"
	}
	if m != 0 {
		return "al"
	}
	return "a"
}

// nz records a clean value of the given width as the source of N and Z.
func (w *writer) nz(value string, width int) {
	w.line("zv = %s; nv = zv << %d;", value, 32-8*width)
}

func (w *writer) read(to string, seg ir.SegRef, width int, at *facts, site uint32) {
	p := w.place(seg, width, at)
	switch {
	case w.exact && site != 0:
		w.line("const uint32 %s = cpu_read%d_at(cpu, (uint8)((%s) >> 16), (uint16)(%s), 0x%06xu);", to, 8*width, p.ea, p.ea, site)
	case w.exact:
		w.line("const uint32 %s = cpu_read%d(cpu, (uint8)((%s) >> 16), (uint16)(%s));", to, 8*width, p.ea, p.ea)
	case w.handed && w.ins.modifies():
		w.ask(p, width)
		w.line("const uint32 %s = %s;", to, loadExpression(p, width))
	case w.reuse != nil && w.users[w.ins] && seg.Kind == ir.AbsoluteBank && seg.Index != nil && *seg.Index == w.reuse.index && seg.Offset >= w.reuse.first && seg.Offset+uint32(width) <= w.reuse.end:
		w.line("const uint32 %s = ready ? %s : %s;", to, w.reuse.load("saved", seg.Offset, width), loadExpression(p, width))
		w.refuse(to + " & SR_PROMOTED_HOST")
	case w.record != nil && p.kind == placeBus && seg.Kind == ir.AbsoluteBank && seg.Index != nil && *seg.Index == w.record.index:
		w.line("const uint32 %s = resident ? %s : %s;", to, w.record.load("record", seg.Offset, width), loadExpression(p, width))
		w.refuse(to + " & SR_PROMOTED_HOST")
	default:
		w.line("const uint32 %s = %s;", to, loadExpression(p, width))
		w.refuse(to + " & SR_PROMOTED_HOST")
	}
}

// ask settles in front of an instruction with several bus cycles whether any
// of them gets to a callback.
func (w *writer) ask(p place, width int) {
	w.refuse(fmt.Sprintf("sr_promoted_hosts(%s, %du)", p.ea, width))
	w.asked, w.handed = w.ins, false
}

func loadExpression(p place, width int) string {
	even := ""
	if p.even && width == 2 {
		even = "e"
	}
	switch {
	case p.stack && width == 1:
		return fmt.Sprintf("%s[%d]", p.frame, p.rel)
	case p.stack:
		return fmt.Sprintf("sr_ram16(%s + %d)", p.frame, p.rel)
	case p.kind == placeRAM && width == 1:
		return fmt.Sprintf("ram[%s]", p.offset)
	case p.kind == placeRAM:
		return fmt.Sprintf("sr_ram16%s(ram + (%s))", even, p.offset)
	case p.kind == placeChecked:
		return fmt.Sprintf("sr_low_read%d%s(cpu, ram, %s, %s)", 8*width, even, p.offset, p.ea)
	}
	return fmt.Sprintf("sr_promoted_read%d(cpu, %s)", 8*width, p.ea)
}

func (w *writer) write(seg ir.SegRef, width int, at *facts, value string) {
	w.put(w.place(seg, width, at), width, value)
}

// place loads the pointer of an indirect operand into a fresh temporary, so
// one operation with a read and a write computes its address once.
func (w *writer) place(seg ir.SegRef, width int, at *facts) place {
	inner, indirect := ir.IndirectPointer(seg)
	if !indirect {
		p, ok := at.classify(seg, width)
		if !ok {
			w.err = fmt.Errorf("unsupported segment %s", seg.Kind)
		}
		w.usesD, w.usesDB = w.usesD || p.readsD, w.usesDB || p.readsDB
		p.frame = w.frame
		if n, ok := w.burst[w.ins]; ok {
			if n > 0 {
				w.back(w.at, backIndex, fmt.Sprintf("(%s) > 0x%xu", p.offset, 0x2000-n))
			}
			p.kind = placeRAM
		}
		return p
	}
	q, _ := at.classify(inner, 2)
	q.frame = w.frame
	w.usesD = w.usesD || q.readsD
	if !q.stack && q.kind != placeRAM {
		// A device would notice if the ordinary body fetched it once more.
		w.refuse(fmt.Sprintf("(%s) > 0x1ffdu", cmp.Or(q.offset, q.ea)))
	}
	bank := "(db << 16)"
	if seg.Kind == ir.DPIndirectLong {
		b := q
		switch {
		case b.stack:
			b.rel += 2
		default:
			b.offset, b.ea = "("+b.offset+") + 2u", "(uint16)(("+b.ea+") + 2u)"
		}
		if b.kind == placeRAM {
			b.ea = ""
		}
		w.line("const uint32 bank = %s << 16;", loadExpression(b, 1))
		bank = "bank"
	} else if at.db.kind == baseConst {
		bank = fmt.Sprintf("0x%06xu", at.db.c<<16)
	} else {
		w.usesDB = true
	}
	word := loadExpression(q, 2)
	if q.kind == placeChecked {
		// The bus fetches an indirect pointer as two bytes of bank zero.
		word = fmt.Sprintf("sr_low_pointer(cpu, ram, %s)", q.offset)
	}
	ea := bank + " + " + word
	index := seg.Index
	if seg.Kind == ir.StackRelativeIndirectY {
		y := ir.Y
		index = &y
	}
	if index != nil {
		ea += " + " + indexName(*index)
	}
	w.line("const uint32 ea = %s;", ea)
	return place{kind: placeBus, ea: "ea"}
}

func (w *writer) push(value string, width, depth int) {
	if width == 1 {
		w.line("%s[%d] = (uint8)(%s);", w.frame, -depth, value)
		return
	}
	w.line("sr_ram16_put(%s - %d, %s);", w.frame, depth+1, value)
}

func (w *writer) pulled(width, depth int) string {
	if width == 1 {
		return fmt.Sprintf("%s[%d]", w.frame, 1-depth)
	}
	return fmt.Sprintf("sr_ram16(%s - %d)", w.frame, depth-1)
}

func (w *writer) operation(raw ir.Op, at *facts, m, x uint8, pb uint32) {
	width := func(r ir.Reg) int { return ir.RegisterWidth(r, m, x) }
	full := "a"
	if m != 0 {
		full = "(ah << 8 | al)"
	}
	switch op := raw.(type) {
	case ir.Nop, ir.Goto, ir.IndirectGoto, ir.CondBranch, ir.Call, ir.Return:
	case ir.Break:
		hook := "g_cpu_brk_hook"
		if op.COP {
			hook = "g_cpu_cop_hook"
		}
		w.line("if (%s) %s(cpu);", hook, hook)
	case ir.ConstI:
		w.line("const uint32 %s = 0x%xu;", temp(op.Out), op.Value&mask(op.Width))
	case ir.Read:
		w.read(temp(op.Out), op.Seg, op.Width, at, op.SitePC)
	case ir.Write:
		w.write(op.Seg, op.Width, at, temp(op.Src))
	case ir.ReadReg:
		w.line("const uint32 %s = %s;", temp(op.Out), local(op.Reg, m))
	case ir.WriteReg:
		w.line("%s = %s;", local(op.Reg, m), temp(op.Src))
	case ir.SetNZ:
		w.nz(temp(op.Src), op.Width)
	case ir.Alu:
		w.alu(op, at.decimal)
	case ir.Shift:
		top, full := 8*op.Width-1, mask(op.Width)
		src, out := temp(op.Src), temp(op.Out)
		switch op.Kind {
		case ir.ASL:
			w.line("const uint32 %s = %s << 1 & 0x%xu; c = %s >> %d;", out, src, full, src, top)
		case ir.LSR:
			w.line("const uint32 %s = %s >> 1; c = %s & 1u;", out, src, src)
		case ir.ROL:
			w.line("const uint32 %s = (%s << 1 | c) & 0x%xu; c = %s >> %d;", out, src, full, src, top)
		case ir.ROR:
			w.line("const uint32 %s = %s >> 1 | c << %d; c = %s & 1u;", out, src, top, src)
		}
		w.nz(out, op.Width)
	case ir.IncReg:
		r, n := local(op.Reg, m), width(op.Reg)
		w.line("%s = (%s %+d) & 0x%xu;", r, r, op.Delta, mask(n))
		w.nz(r, n)
	case ir.IncMem:
		w.modify(op.Seg, op.Width, at, func(p string) {
			w.line("const uint32 changed = (%s %+d) & 0x%xu;", p, op.Delta, mask(op.Width))
		})
		w.nz("changed", op.Width)
	case ir.BitTest:
		r := local(ir.A, m)
		w.line("zv = %s & %s;", r, temp(op.Operand))
		if !op.ZOnly {
			w.line("nv = %s << %d; vv = %s << %d;", temp(op.Operand), 32-8*op.Width, temp(op.Operand), 17-8*op.Width)
		}
	case ir.BitSetMem:
		w.modify(op.Seg, op.Width, at, func(p string) {
			w.line("zv = %s & %s; const uint32 changed = %s | %s;", p, local(ir.A, m), p, local(ir.A, m))
		})
	case ir.BitClearMem:
		w.modify(op.Seg, op.Width, at, func(p string) {
			w.line("zv = %s & %s; const uint32 changed = %s & ~%s;", p, local(ir.A, m), p, local(ir.A, m))
		})
	case ir.SetFlag:
		switch op.Flag {
		case ir.C:
			w.line("c = %d;", op.Value)
		case ir.V:
			w.line("vv = %d;", op.Value<<15)
		case ir.I:
			w.line("cpu->_flag_I = %d;", op.Value)
		case ir.DF:
			if op.Value != 0 || at.decimal { // otherwise clear already
				w.line("cpu->_flag_D = %d;", op.Value)
			}
		default:
			w.err = fmt.Errorf("unsupported flag %s", op.Flag)
		}
	case ir.RepFlags:
		w.status(op.Mask, 0)
		if op.Mask&0x20 != 0 && m == 1 {
			w.line("a = ah << 8 | al;")
		}
	case ir.SepFlags:
		w.status(op.Mask, 1)
		if op.Mask&0x20 != 0 && m == 0 {
			w.line("al = a & 0xffu; ah = a >> 8;")
		}
		if op.Mask&0x10 != 0 && x == 0 {
			w.line("x &= 0xffu; y &= 0xffu;")
		}
	case ir.ExchangeAccumulatorBytes:
		if m != 0 {
			w.line("const uint32 swap = al; al = ah; ah = swap;")
			w.nz("al", 1)
		} else {
			w.line("a = (a >> 8 | a << 8) & 0xffffu;")
			w.nz("(a & 0xffu)", 1)
		}
	case ir.PushReg:
		switch op.Reg {
		case ir.DB:
			w.usesDB = true
			w.push("db", 1, at.depth)
		case ir.PB:
			w.push(fmt.Sprintf("0x%02xu", pb), 1, at.depth)
		case ir.D:
			w.usesD = true
			w.push("d", 2, at.depth)
		case ir.P:
			mode := m<<5 | x<<4
			if at.decimal {
				mode |= 8
			}
			w.push(fmt.Sprintf("sr_promoted_status(cpu, nv, zv, c, vv) | 0x%02xu", mode), 1, at.depth)
		default:
			w.push(local(op.Reg, m), width(op.Reg), at.depth)
		}
	case ir.PullReg:
		switch op.Reg {
		case ir.DB:
			w.usesDB = true
			w.line("db = %s; cpu->DB = (uint8)db;", w.pulled(1, at.depth))
			w.nz("db", 1)
		case ir.D:
			w.usesD = true
			w.line("d = %s; cpu->D = (uint16)d;", w.pulled(2, at.depth))
			w.nz("d", 2)
		default:
			r, n := local(op.Reg, m), width(op.Reg)
			w.line("%s = %s;", r, w.pulled(n, at.depth))
			w.nz(r, n)
		}
	case ir.PushEffectiveAddress:
		if op.Seg.Kind == ir.AbsoluteBank {
			w.push(fmt.Sprintf("0x%04xu", op.Seg.Offset&0xffff), 2, at.depth)
		} else {
			p := w.place(ir.SegRef{Kind: ir.Direct, Offset: op.Seg.Offset}, 2, at)
			w.line("const uint32 pushed = %s;", loadExpression(p, 2))
			w.refuse("pushed & SR_PROMOTED_HOST")
			w.push("pushed", 2, at.depth)
		}
	case ir.Transfer:
		w.transfer(op, at, m, x, full)
	case ir.BlockMove:
		delta := 1
		if op.Direction == "mvp" {
			delta = -1
		}
		w.line("const uint32 count = (%s + 1u) & 0xffffu;", full)
		move := fmt.Sprintf("sr_promoted_move(cpu, 0x%02x%02xu, x, y, count, %d)", op.SourceBank, op.DestinationBank, delta)
		if w.refuse(move); !w.handed {
			w.line("(void)%s;", move)
		}
		sign := "+"
		if delta < 0 {
			sign = "-"
		}
		w.line("x = (x %s count) & 0xffffu; y = (y %s count) & 0xffffu;", sign, sign)
		if m != 0 {
			w.line("al = ah = 0xffu;")
		} else {
			w.line("a = 0xffffu;")
		}
		w.usesDB = true
		w.line("db = 0x%02xu; cpu->DB = 0x%02xu;", op.DestinationBank, op.DestinationBank)
	default:
		w.err = fmt.Errorf("unsupported operation %T", raw)
	}
}

func (w *writer) modify(seg ir.SegRef, width int, at *facts, change func(old string)) {
	p := w.place(seg, width, at)
	if p.kind != placeRAM {
		w.ask(p, width)
	}
	w.line("const uint32 old = %s;", loadExpression(p, width))
	change("old")
	w.put(p, width, "changed")
}

func (w *writer) put(p place, width int, value string) {
	even := ""
	if p.even && width == 2 {
		even = "e"
	}
	general := func(write string) {
		if w.refuse(write); !w.handed {
			w.line("(void)%s;", write)
		}
	}
	switch {
	case w.exact:
		w.line("cpu_write%d(cpu, (uint8)((%s) >> 16), (uint16)(%s), (uint%d)%s);", 8*width, p.ea, p.ea, 8*width, value)
	case p.stack && width == 1:
		w.line("%s[%d] = (uint8)%s;", p.frame, p.rel, value)
	case p.stack:
		w.line("sr_ram16_put(%s + %d, %s);", p.frame, p.rel, value)
	case p.kind == placeRAM && width == 1:
		w.line("ram[%s] = (uint8)%s;", p.offset, value)
	case p.kind == placeRAM:
		w.line("sr_ram16%s_put(ram + (%s), %s);", even, p.offset, value)
	case p.kind == placeChecked:
		general(fmt.Sprintf("sr_low_write%d%s(cpu, ram, %s, %s, %s)", 8*width, even, p.offset, p.ea, value))
	default:
		general(fmt.Sprintf("sr_promoted_write%d(cpu, %s, %s)", 8*width, p.ea, value))
	}
}

func (w *writer) alu(op ir.Alu, decimal bool) {
	l, r, full, top := temp(op.LHS), temp(op.RHS), mask(op.Width), 8*op.Width
	if decimal && (op.Kind == ir.Add || op.Kind == ir.Sub) {
		kind := op.Width - 1
		if op.Kind == ir.Sub {
			kind |= 2
		}
		out := temp(*op.Out)
		w.line("const uint32 total = sr_promoted_decimal(%s, %s, c, %du);", l, r, kind)
		w.line("const uint32 %s = total & 0x%xu; c = total >> 16 & 1u; vv = total >> 2 & 0x8000u;", out, full)
		w.nz(out, op.Width)
		return
	}
	switch op.Kind {
	case ir.Compare:
		w.line("c = %s >= %s;", l, r)
		w.line("const uint32 difference = (%s - %s) & 0x%xu;", l, r, full)
		w.nz("difference", op.Width)
		return
	case ir.Add:
		out := temp(*op.Out)
		w.line("const uint32 total = %s + %s + c;", l, r)
		w.line("const uint32 %s = total & 0x%xu; c = total >> %d;", out, full, top)
		w.line("vv = ((%s ^ %s) & (%s ^ %s)) << %d;", l, out, r, out, 16-top)
	case ir.Sub:
		out := temp(*op.Out)
		w.line("const uint32 total = %s - %s - (c ^ 1u);", l, r)
		w.line("const uint32 %s = total & 0x%xu; c = total >> 31 ^ 1u;", out, full)
		w.line("vv = ((%s ^ %s) & (%s ^ %s)) << %d;", l, r, l, out, 16-top)
	default:
		operator := map[ir.AluKind]string{ir.And: "&", ir.Or: "|", ir.Xor: "^"}[op.Kind]
		w.line("const uint32 %s = %s %s %s;", temp(*op.Out), l, operator, r)
	}
	w.nz(temp(*op.Out), op.Width)
}

// status applies REP (value 0) or SEP (value 1) to the arithmetic flags.
func (w *writer) status(mask byte, value int) {
	if mask&0x01 != 0 {
		w.line("c = %d;", value)
	}
	if mask&0x02 != 0 {
		w.line("zv = %d;", 1-value)
	}
	if mask&0x80 != 0 {
		w.line("nv = %du << 31;", value)
	}
	if mask&0x40 != 0 {
		w.line("vv = %d;", value<<15)
	}
	if mask&0x04 != 0 {
		w.line("cpu->_flag_I = %d;", value)
	}
	if mask&0x08 != 0 {
		w.line("cpu->_flag_D = %d;", value)
	}
}

func (w *writer) transfer(op ir.Transfer, at *facts, m, x uint8, full string) {
	src := ""
	switch op.Source {
	case ir.A:
		src = full
	case ir.X:
		src = "x"
	case ir.Y:
		src = "y"
	case ir.D:
		w.usesD = true
		src = "d"
	case ir.S:
		src = fmt.Sprintf("((uint32)(%s - ram) - %d)", w.frame, at.depth)
	}
	switch op.Destination {
	case ir.D:
		w.usesD = true
		w.line("d = %s; cpu->D = (uint16)d;", src)
		w.nz("d", 2)
	case ir.X, ir.Y:
		r := local(op.Destination, m)
		if x != 0 {
			if op.Source == ir.A && m != 0 {
				src = "al"
			}
			w.line("%s = %s & 0xffu;", r, src)
			w.nz(r, 1)
		} else {
			w.line("%s = %s;", r, src)
			w.nz(r, 2)
		}
	case ir.A:
		switch {
		case m == 0:
			w.line("a = %s;", src)
			w.nz("a", 2)
		case op.Source == ir.D || op.Source == ir.S:
			w.line("const uint32 word = %s; al = word & 0xffu; ah = word >> 8;", src)
			w.nz("word", 2)
		default:
			w.line("al = %s & 0xffu;", src)
			w.nz("al", 1)
		}
	}
}

// moveStack points S somewhere else. See facts.returnsHome.
func (w *writer) moveStack(i int, op ir.Transfer, at *facts, dirty state, m, x uint8) {
	src := "x"
	switch {
	case op.Source != ir.A:
	case m != 0:
		src = "(ah << 8 | al)"
	default:
		src = "a"
	}
	if !at.returnsHome(op, m, x) {
		w.usesFree = true
		w.line("fp = ram + %s;", src)
		w.frame = "fp"
		return
	}
	w.line("if (SR_PROMOTED_UNLIKELY(%s != (uint32)(sp - ram) - %d)) {", src, at.home)
	w.b.WriteString(store(dirty, m))
	w.syncWidths(w.widths[i], m, x)
	w.line("cpu->S = (uint16)%s;", src)
	w.line("return 0x%05x;", w.hand(w.Blocks[i].Next[0].resume()))
	w.line("}")
	w.frame = "sp"
}

// slide gives the bytes a block uses below and above a free stack pointer.
func (r *routine) slide(i int) (under, over int) {
	f := r.in[i]
	touch := func(from, to int) { under, over = max(under, -from), max(over, to) }
	r.run(i, &f, func(_ *Instr, raw ir.Op, at *facts, m, x uint8) {
		before := at.depth
		switch raw.(type) {
		case ir.Call, ir.Return, ir.Break:
			// A frame of the CPU is not part of what the block itself uses.
		default:
			if s, ok := ir.StackEffect(raw, m, x); ok && s.Pull {
				touch(1-before, s.Width-before)
			} else if ok {
				touch(1-before-s.Width, -before)
			}
		}
		if seg, width, ok := operand(raw); ok {
			if inner, ok := ir.IndirectPointer(seg); ok {
				seg, width = inner, 2
			}
			if seg.Kind == ir.Stack {
				rel := int(seg.Offset) - before
				touch(rel, rel+width-1)
			}
		}
	})
	return under, over
}

// pullStatus checks the widths a PLP restores. The successor was decoded at
// one pair. Any other pair, or decimal mode, continues in the ordinary body.
func (w *writer) pullStatus(i int, at *facts, dirty state, m, x uint8) {
	to := w.Blocks[i].Next[0]
	w.line("const uint32 status = %s;", w.pulled(1, at.depth))
	w.line("if (SR_PROMOTED_UNLIKELY((status & 0x38u) != 0x%02xu)) {", to.M<<5|to.X<<4)
	w.b.WriteString(store(dirty&sRegs, m))
	w.line("sr_promoted_pull_status(cpu, status);")
	w.leave(at.depth-1, to.resume())
	w.line("}")
	w.line("c = status & 1u; zv = ~status & 2u; nv = status << 24; vv = status << 9;")
	w.line("cpu->_flag_I = (uint8)(status >> 2 & 1u);")
	if at.decimal {
		w.line("cpu->_flag_D = 0;")
	}
}
