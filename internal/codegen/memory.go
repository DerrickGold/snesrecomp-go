package codegen

import (
	"fmt"
	"strings"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
	"github.com/DerrickGold/snesrecomp-go/internal/ir/regions"
)

func memoryPointer(slot uint32, long bool) string {
	if long {
		return fmt.Sprintf("long_ptr_%d", slot)
	}
	return fmt.Sprintf("ptr_%d", slot)
}

// Capture addresses, never the data they point to. Prove the bytes holding
// every pointer survive every store. Source and destination data may alias,
// so the emitted reads and stores still execute in their original order.
func memoryPointers(b *strings.Builder, p *regions.StatePlan) {
	if r := p.Memory.Descending; r != "" {
		ind := p.Traversal.Index
		fmt.Fprintf(b, "    if (real->%s + %du < real->%s) return 0;\n", r, ind.Min, ind.Reg)
	}
	for _, v := range p.Memory.Pointers {
		name := memoryPointer(v.Slot, v.Long)
		size := uint32(2)
		if v.Long {
			size++
		}
		fmt.Fprintf(b, "    if (real->D + %du > 0x2000u) return 0;\n", v.Slot+size)
		bank := "real->DB"
		if v.Long {
			bank = name + "_bank"
			fmt.Fprintf(b, "    unsigned %s = sr_read_wram8(real, real->D + %du);\n", bank, v.Slot+2)
		}
		fmt.Fprintf(b, "    unsigned %s = sr_read_wram16(real, real->D + %du);\n", name, v.Slot)
		span := memorySpan(p, v.Index, v.End)
		if !v.Write {
			// Bank bit 6 excludes low WRAM mirrors, register windows and
			// DSP ports on the supported boards. Capture the guest bank,
			// never a host pointer. ROM and save reads stay on the bus.
			first := name
			if p.Memory.Counter != nil && v.Index != "" {
				first += " + real->" + string(v.Index)
			}
			table := first + " >= 0x8000u"
			if v.Long {
				table = "((" + bank + " & 0x40u) || " + table + ")"
			}
			fmt.Fprintf(b, "    int %s_table = %s && (uint8)(%s - 0x7eu) > 1u;\n", name, table, bank)
			fmt.Fprintf(b, "    if (%s_table) {\n#if SNESRECOMP_ROM_SHADOW\n        return 0;\n#endif\n", name)
			if v.Long {
				// At most one carry. The next bank must be all cartridge
				// space. Reject 7d -> 7e, ff -> 00 and any I/O mirror.
				fmt.Fprintf(b, "        unsigned end = %s + %s;\n", name, span)
				fmt.Fprintf(b, "        if (end > 0x20000u || (end > 0x10000u && (!((%s + 1u) & 0x40u) || %s == 0x7du))) return 0;\n", bank, bank)
				fmt.Fprintf(b, "        %s += %s << 16;\n", name, bank)
			} else {
				fmt.Fprintf(b, "        if (%s + %s > 0x10000u) return 0;\n", name, span)
			}
			b.WriteString("    } else ")
		}
		fmt.Fprintf(b, "    if (((%s & 0x40u) && (uint8)(%s - 0x7eu) > 1u) || %s + %s > ((%s & 0x40u) ? 0x10000u : 0x2000u)) return 0;\n", bank, bank, name, span, bank)
		fmt.Fprintf(b, "    %s += (%s == 0x7fu) << 16;\n", name, bank)
	}
	for _, v := range p.Memory.Pointers {
		size := uint32(2)
		if v.Long {
			size++
		}
		disjoint := func(first, end string) {
			fmt.Fprintf(b, "    if (%s < real->D + %du && %s > real->D + %du) return 0;\n", first, v.Slot+size, end, v.Slot)
		}
		for _, dst := range p.Memory.Pointers {
			if dst.Write {
				name := memoryPointer(dst.Slot, dst.Long)
				disjoint(name, name+" + "+memorySpan(p, dst.Index, dst.End))
			}
		}
		for _, w := range p.Traversal.Entry {
			if !w.Write || w.First >= 0x2000 {
				continue
			}
			base := ""
			switch w.Kind {
			case ir.Direct:
				if w.First >= v.Slot+size || w.Index == "" && w.End <= v.Slot {
					continue
				}
				base = "real->D + "
			case ir.AbsoluteBank:
				base = "((real->DB == 0x7fu) << 16) + "
			}
			first := base
			if p.Memory.Counter != nil && w.Index != "" {
				first += "real->" + string(w.Index) + " + "
			}
			disjoint(fmt.Sprintf("%s%du", first, w.First), base+memorySpan(p, w.Index, w.End))
		}
	}
}

func memorySpan(p *regions.StatePlan, r ir.Reg, end uint32) string {
	if d := p.Memory.Countdown; d != nil && d.Cursor == r {
		return fmt.Sprintf("cursor_end + %du", end)
	}
	if p.Memory.Counter != nil && r != "" {
		return fmt.Sprintf("%s + %du", counterIndex(p.Memory.Counter, r), end)
	}
	if r != "" {
		return fmt.Sprintf("real->%s + %du", r, end)
	}
	return fmt.Sprintf("%du", end)
}

// The terminal INC/DEC updates WRAM even on the exiting iteration. Use
// the number of backedges for address bounds, never as a loop replacement.
func memoryCounter(b *strings.Builder, p *regions.StatePlan) {
	c := p.Memory.Counter
	end := c.Offset + uint32(c.Width)
	fmt.Fprintf(b, "    if (real->D + %du > 0x2000u) return 0;\n", end)
	sign := ""
	if c.Delta > 0 {
		sign = "0u - "
	}
	fmt.Fprintf(b, "    unsigned backedges = (%s)(%ssr_read_wram%d(real, real->D + %du) - 1u);\n", ctype(c.Width), sign, c.Width*8, c.Offset)
	for _, r := range []ir.Reg{ir.X, ir.Y} {
		last := counterIndex(c, r)
		if last != "real->"+string(r) {
			fmt.Fprintf(b, "    if (%s > 0xffffu) return 0;\n", last)
		}
	}
	for _, w := range p.Traversal.Entry {
		if !w.Write || w.Kind != ir.AbsoluteBank || w.First >= 0x2000 {
			continue
		}
		fmt.Fprintf(b, "    if (real->DB != 0x7fu && real->%s + %du < real->D + %du && %s > real->D + %du) return 0;\n", w.Index, w.First, end, memorySpan(p, w.Index, w.End), c.Offset)
	}
}

func counterIndex(c *regions.MemoryCounter, r ir.Reg) string {
	step := c.StepX
	if r == ir.Y {
		step = c.StepY
	}
	if step == 0 {
		return "real->" + string(r)
	}
	return fmt.Sprintf("real->%s + backedges * %du", r, step)
}
