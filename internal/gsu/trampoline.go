package gsu

import (
	"fmt"
	"io"
)

// A byte loaded into R15 can reach only the low 256 PCs in its program
// bank. Some of those PCs are jump stubs: IWT R15,#target followed by a
// NOP delay slot. Both instructions are immutable and, on clean entry,
// neither changes anything except PC and prefetch. Keep every original
// label for direct callers, short grants and non-table byte values.
type jumpTable struct {
	start   uint32
	targets []uint16
}

func (p *Program) planJumpTables() {
	// Require both decoded PCs even if the same bytes can also be
	// reached in the middle of another instruction. Hooks break a run.
	nops := make(map[uint32]bool)
	for _, i := range p.code {
		if i.op == 1 && !i.hook && uint16(i.pc) <= 255+3 {
			nops[i.pc] = true
		}
	}
	// Use one range check per byte transfer. The longest run in each
	// bank wins and singletons stay on ordinary dispatch.
	tables := make(map[uint32]*jumpTable)
	var runs [4]*jumpTable
	for _, i := range p.code {
		if i.op != 0xff || i.hook || uint16(i.pc) > 255 || !nops[i.pc+3] {
			continue
		}
		t := runs[i.pc&3]
		if t == nil || t.start+4*uint32(len(t.targets)) != i.pc {
			t = &jumpTable{start: i.pc}
			runs[i.pc&3] = t
		}
		t.targets = append(t.targets, i.literal)
		bank := i.pc >> 16
		if other := tables[bank]; len(t.targets) >= 2 && (other == nil || len(t.targets) > len(other.targets)) {
			tables[bank] = t
		}
	}
	for _, i := range p.code {
		t := tables[i.pc>>16]
		if t == nil {
			continue
		}
		for _, r := range []*region{p.regions[i.pc], p.slices[i.pc]} {
			if r == nil || !r.delayed || r.exit != (operands{}) {
				continue
			}
			jump := r.ops[len(r.ops)-2]
			if jump.op != 0xef || jump.alt != 0 || jump.dst != 15 {
				continue
			}
			r.table = t
			p.Report.JumpChecks++
			if len(p.jumpTables) == 0 || p.jumpTables[len(p.jumpTables)-1] != t {
				p.jumpTables = append(p.jumpTables, t)
				p.Report.JumpTables = append(p.Report.JumpTables, t.start)
				p.Report.JumpEntries += len(t.targets)
			}
		}
	}
}

func (p *Program) emitJumpTables(w io.Writer) {
	for _, t := range p.jumpTables {
		fmt.Fprintf(w, "static const uint16_t fx_jumps_%06x[] = {", t.start)
		for _, v := range t.targets {
			fmt.Fprintf(w, " 0x%04x,", v)
		}
		fmt.Fprintln(w, " };")
	}
}

// next is the byte captured before the original slot, even when that slot
// changes ROMDR. Test the actual address after retiring all slot effects.
// Unsigned subtraction rejects indices below the start as well as above it.
func (t *jumpTable) emit(w io.Writer, count int) {
	offset := "next"
	if low := uint16(t.start); low != 0 {
		offset = fmt.Sprintf("(next - %du)", low)
	}
	fmt.Fprintf(w, "            if (left >= %d && %s < %du && !(%s & 3u)) {\n", count+2, offset, 4*len(t.targets), offset)
	fmt.Fprintf(w, "                SR_GSU_ACCOUNT(g, 0x%06xu | next, SR_GSU_WORK_REGION, 2);\n", t.start&0xff0000)
	fmt.Fprintf(w, "                next = fx_jumps_%06x[%s >> 2];\n", t.start, offset)
	fmt.Fprintln(w, "                left -= 2;")
	fmt.Fprintln(w, "            }")
}
