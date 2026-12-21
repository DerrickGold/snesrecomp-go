package codegen

import (
	"fmt"
	"strings"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
	"github.com/DerrickGold/snesrecomp-go/internal/ir/regions"
)

func traversalEntry(b *strings.Builder, p *regions.StatePlan) {
	t := p.Traversal
	if t.TableReads != 0 {
		b.WriteString("#if SNESRECOMP_ROM_SHADOW\n    return 0;\n#endif\n")
	}
	if x := t.Index; x != nil {
		fmt.Fprintf(b, "    if ((unsigned)real->%s - %du > %du", x.Reg, x.Min, x.Max-x.Min)
		if x.Stride > 1 {
			fmt.Fprintf(b, " || ((real->%s - %du) & %du)", x.Reg, x.Min, x.Stride-1)
		}
		b.WriteString(") return 0;\n")
	}
	if p.Memory != nil && p.Memory.Countdown != nil {
		d := p.Memory.Countdown
		// The induction guard already excluded invalid entry residues.
		// A 16x16 product plus one 16-bit index fits in unsigned 32 bits.
		fmt.Fprintf(b, "    unsigned cursor_end = real->%s + ((real->%s - %du) / %du) * %du;\n    if (cursor_end > 0xffffu) return 0;\n", d.Cursor, d.Counter, d.Min, d.Decrement, d.Advance)
	}
	if p.Memory != nil && p.Memory.Counter != nil {
		memoryCounter(b, p)
	}
	traversalWindows(b, p, t.Entry, "real", "return 0")
	if p.Memory != nil {
		memoryPointers(b, p)
	}
}

func traversalWindows(b *strings.Builder, p *regions.StatePlan, list []regions.TraversalWindow, regs, fail string) {
	for _, w := range list {
		base, limit := "", "0x2000u"
		switch {
		case w.Kind == ir.WorkRAM && p.Memory != nil:
			if w.Index == "" && p.StackBytes == 0 {
				continue
			}
			limit = "0x20000u"
		case w.High:
			limit = "0x10000u"
		case w.Kind == ir.Direct:
			base = "real->D + "
		case w.Kind == ir.AbsoluteBank:
			limit = regionDBLimit
		}
		if w.Index != "" {
			if p.Memory != nil && p.Memory.Countdown != nil && w.Index == p.Memory.Countdown.Cursor {
				base += "cursor_end + "
			} else if p.Memory != nil && p.Memory.Counter != nil {
				base += counterIndex(p.Memory.Counter, w.Index) + " + "
			} else {
				base += regs + "->" + string(w.Index) + " + "
			}
		}
		if base != "" || w.End > 0x2000 && !w.High {
			fmt.Fprintf(b, "    if (%s0x%xu > %s) %s;\n", base, w.End, limit, fail)
		}
		if p.Memory != nil && p.StackBytes > 0 {
			// An indexed window can move downwards. Its last address is
			// not a lower bound. Keep all data clear of live stack slots.
			first := ""
			if w.Kind == ir.Direct {
				first = "real->D + "
			}
			fmt.Fprintf(b, "    if (%s0x%xu <= top && %s0x%xu > top + 1u - %du) %s;\n", first, w.First, base, w.End, p.StackBytes, fail)
		} else if w.Write && p.StackBytes > 0 {
			cond := ""
			if w.Kind == ir.AbsoluteBank {
				cond = "real->DB != 0x7fu && "
			}
			fmt.Fprintf(b, "    if (%s%s0x%xu <= top && %s0x%xu > top + 1u - %du) %s;\n", cond, base, w.First, base, w.End, p.StackBytes, fail)
		}
	}
}

// A high absolute address is WRAM in either native WRAM bank. Keep
// mapper and paging semantics elsewhere, at the original point of use.
func traversalRead(b *strings.Builder, op ir.Read, name string) {
	bank := "real->DB"
	if op.Seg.Kind == ir.Long {
		bank = fmt.Sprintf("0x%02xu", *op.Seg.Bank)
	}
	fmt.Fprintf(b, "          unsigned %s = %s;\n", name, wramOffset(op.Seg))
	fmt.Fprintf(b, "          %s %s = (uint8)(%s - 0x7eu) <= 1u ? sr_read_wram%d(real, %s + ((%s & 1u) << 16)) : cpu_read%d(real, %s, (uint16)%s);\n", ctype(op.Width), valueName(op.Out), bank, op.Width*8, name, bank, op.Width*8, bank, name)
}
