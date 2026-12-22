package codegen

import (
	"fmt"
	"strings"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
	"github.com/DerrickGold/snesrecomp-go/internal/ir/regions"
)

// LookupPlan proves the region cannot change D, call out, or store into
// the low WRAM mirror except at constant direct-page offsets. All guards
// have already passed, including the exclusion of stack aliases. Freeze
// bases for the duration of this invocation only. Keep every byte store
// visible: indirect reads may wrap into DP or alias a previous scatter.
type lookupLocals struct {
	width [257]int
}

func beginLookupLocals(b *strings.Builder, p *regions.LookupPlan) *lookupLocals {
	b.WriteString("    uint8 *const lk_ram = real->ram, *const lk_dp = lk_ram + real->D;\n")
	l := new(lookupLocals)
	// The only spills worth carrying are those used again inside the
	// loop. Include pointer fetches and read-modify-write instructions.
	// A narrow assignment to any byte of a wider spill kills promotion.
	type store struct {
		off   uint32
		width int
	}
	var stores []store
	for _, block := range p.Blocks {
		for _, ins := range block.Body {
			for _, raw := range ins {
				s, width, read, write := ir.MemoryOperand(raw)
				if s.Kind == ir.DPIndirect && read {
					l.width[s.Offset] = 2 // the pointer, whatever is read through it
				}
				if s.Kind != ir.Direct {
					continue
				}
				if read {
					l.width[s.Offset] = max(l.width[s.Offset], width)
				}
				if write {
					stores = append(stores, store{s.Offset, width})
				}
			}
		}
	}
	for i, w := range l.width {
		if w == 0 {
			continue
		}
		off := uint32(i)
		for _, s := range stores {
			if !ir.DisjointBytes(s.off, s.width, off, w) && (s.off != off || s.width < w) {
				l.width[i] = 0
				break
			}
		}
		if l.width[i] != 0 {
			fmt.Fprintf(b, "    %s lk_d%d = %s;\n", ctype(w), off, lookupLoad("lk_dp", fmt.Sprintf("%du", off), w))
		}
	}
	return l
}

func lookupLoad(mem, addr string, width int) string {
	if width == 1 {
		return fmt.Sprintf("%s[%s]", mem, addr)
	}
	return fmt.Sprintf("(uint16)(%s[%s] | ((uint16)%s[%s + 1u] << 8))", mem, addr, mem, addr)
}

func (l *lookupLocals) direct(off uint32, width int) string {
	if l.width[off] >= width {
		return fmt.Sprintf("(%s)lk_d%d", ctype(width), off)
	}
	return lookupLoad("lk_dp", fmt.Sprintf("%du", off), width)
}

func (l *lookupLocals) read(b *strings.Builder, v ir.Read, base uint32) {
	var src string
	switch v.Seg.Kind {
	case ir.DPIndirect:
		fmt.Fprintf(b, "          unsigned ptr = 0x%xu + %s + %s;\n", base, l.direct(v.Seg.Offset, 2), regName(*v.Seg.Index))
		src = "lk_ram[ptr & 0x1ffffu]"
		if v.Width == 2 {
			src += " | ((uint16)lk_ram[(ptr + 1u) & 0x1ffffu] << 8)"
		}
	case ir.Direct:
		src = l.direct(v.Seg.Offset, v.Width)
	case ir.AbsoluteBank:
		v.Seg.Offset += base
		src = lookupLoad("lk_ram", wramOffset(v.Seg), v.Width)
	}
	fmt.Fprintf(b, "          %s %s = %s;\n", ctype(v.Width), valueName(v.Out), src)
}

func (l *lookupLocals) write(b *strings.Builder, seg ir.SegRef, width int, base uint32, src string) {
	mem := "lk_dp"
	if seg.Kind == ir.AbsoluteBank {
		mem = "lk_ram"
		seg.Offset += base
	} else if w := l.width[seg.Offset]; w != 0 {
		fmt.Fprintf(b, "          lk_d%d = (%s)%s;\n", seg.Offset, ctype(w), src)
	}
	addr := wramOffset(seg)
	fmt.Fprintf(b, "          %s[%s] = (uint8)%s;\n", mem, addr, src)
	if width == 2 {
		fmt.Fprintf(b, "          %s[%s + 1u] = (uint8)((uint16)%s >> 8);\n", mem, addr, src)
	}
}
