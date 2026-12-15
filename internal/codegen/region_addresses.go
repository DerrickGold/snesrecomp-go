package codegen

import (
	"fmt"
	"strings"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
	"github.com/DerrickGold/snesrecomp-go/internal/ir/regions"
)

// A mirrored data bank exposes 8 KiB. Native WRAM banks expose 64 KiB
// each. Keep the addition wide until the whole access passes its check.
const regionDBLimit = "((real->DB & 0x40u) ? 0x10000u : 0x2000u)"

func regionEntryAddresses(b *strings.Builder, p *regions.StatePlan) {
	a := p.Addresses
	if a == nil {
		if p.CheckDB {
			b.WriteString("    if (real->DB & 0x40u) return 0;\n")
		}
		return
	}
	if p.CheckDB {
		b.WriteString("    if ((real->DB & 0x40u) && (uint8)(real->DB - 0x7eu) > 1u) return 0;\n")
	}
	if p.Recovery == nil {
		regionWindows(b, a.Entry, "real", "return 0")
	}
}

func regionWindows(b *strings.Builder, windows []regions.AddressWindow, regs, failure string) {
	for _, w := range windows {
		base, limit := "", regionDBLimit
		if w.Direct {
			base, limit = "real->D + ", "0x2000u"
		}
		if w.Index != "" {
			index := regs + "->" + string(w.Index)
			if w.Bounded {
				fmt.Fprintf(b, "    if (%s > %du) %s;\n", index, w.Upper, failure)
			}
			if w.Bias != 0 {
				fmt.Fprintf(b, "    if (%s < %du) %s;\n", index, w.Bias, failure)
				index = fmt.Sprintf("(%s - %du)", index, w.Bias)
			}
			base += index + " + "
		}
		fmt.Fprintf(b, "    if (%s0x%xu > %s", base, w.End, limit)
		if w.ReadOnlyROM {
			// Only a non-speculative, non-writing window may touch the
			// normal mapper. Shadow reads have an additional contract.
			fmt.Fprintf(b, "\n#if !SNESRECOMP_ROM_SHADOW\n        && !(%s0x%xu >= 0x8000u && %s0x%xu <= 0x10000u)\n#endif\n    ", base, w.First, base, w.End)
		}
		fmt.Fprintf(b, ") %s;\n", failure)
	}
}

func regionAddress(b *strings.Builder, s ir.SegRef, width int, name string, store, stack bool, plan *regions.AddressPlan, access regions.Access) {
	a := wramAddress(s)
	limit := 0x2000
	db := s.Kind == ir.AbsoluteBank || s.Kind == ir.DPIndirect
	if (!store || plan != nil && plan.NoRetry) && (s.Kind == ir.WorkRAM || s.Kind == ir.Long) {
		limit = 0x20000
		if s.Kind == ir.Long {
			limit = 0x10000
			if *s.Bank == 0x7f {
				a = "0x10000u + " + a
				limit = 0x20000
			}
		}
	}
	if access.Preloaded {
		a = memoryPointer(s.Offset, s.Kind == ir.DPIndirectLong)
		if s.Index != nil {
			a += " + (uint32)" + regName(*s.Index)
		}
		db = false
	} else if s.Kind == ir.DPIndirect {
		base := fmt.Sprintf("(real->D + %du)", s.Offset)
		if !access.Pointer {
			fmt.Fprintf(b, "          if (%s > 0x1ffeu) goto retry;\n", base)
		}
		a = "sr_read_wram16(real, " + base + ")"
		if s.Index != nil {
			a += " + (uint32)" + regName(*s.Index)
		}
	}
	fmt.Fprintf(b, "          unsigned %s = %s;\n", name, a)
	if !access.Covered {
		if plan != nil && db {
			fmt.Fprintf(b, "          if (%s + %du > %s) goto retry;\n", name, width, regionDBLimit)
		} else {
			fmt.Fprintf(b, "          if (%s > 0x%xu) goto retry;\n", name, limit-width)
		}
	}
	if plan != nil && db && !access.BusRead {
		fmt.Fprintf(b, "          %s += (real->DB == 0x7fu) << 16;\n", name)
	}
	if !store || plan != nil && plan.NoRetry {
		return
	}
	// Check the physical address, including aliases of the guest stack.
	if stack {
		fmt.Fprintf(b, "          if (%s <= top && %s + %du > top + 1u - sizeof image) goto retry;\n", name, name, width)
	}
	if plan != nil && plan.WideUndo {
		fmt.Fprintf(b, "          undo[used++] = %s | 0x%xu;\n          undo[used++] = (uint32)sr_read_wram%d(real, %s) << 16;\n", name, (width-1)<<17, 8*width, name)
	} else {
		fmt.Fprintf(b, "          undo[used++] = ((uint32)sr_read_wram%d(real, %s) << 16) | %s | 0x%xu;\n", 8*width, name, name, (width-1)<<15)
	}
}
