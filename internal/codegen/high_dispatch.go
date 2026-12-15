package codegen

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
	"github.com/DerrickGold/snesrecomp-go/internal/ir/regions"
)

// DispatchHelper shares a single machine-state loop across entry contexts.
// A zero return always means that the original guest body has not yet run.
func (c *CompactCatalog) DispatchHelper(p *regions.StatePlan) (string, error) {
	d := p.Dispatch.Loop
	var b strings.Builder
	bankMask := uint32(0xff)
	if p.Dispatch.MirrorPB {
		bankMask = 0x7f
	}
	b.WriteString(leafFastPath + "#if !SNESRECOMP_REVERSE_DEBUG && SNESRECOMP_BLOCK_TRACE_MODE == SNESRECOMP_BLOCK_TRACE_LATEST\n")
	fmt.Fprintf(&b, `    extern bool g_tailcall_context_valid;
    CpuState *real = cpu;
    const unsigned top = real->S, region_dp = real->D;
    uint8 *const region_ram = real->ram;
    if (!region_ram || real->emulation || real->_flag_D || g_tailcall_context_valid ||
        (unsigned)g_recomp_stack_top >= kRuntimeRecompStackCapacity ||
        (real->PB & 0x%02xu) != 0x%02xu || real->DB != 0x7fu || real->m_flag != %du || real->x_flag != %du ||
        top > entry_s || top >= 0x2000u || top < %du || region_dp + 1u < %du || region_dp > %du ||
        !(top < region_dp || top + 1u >= region_dp + %du) || !sr_unobserved_wram(0)) return 0;
    uint8 *const dp = region_ram + region_dp;
    uint8 *const low = region_ram + top + 1u;
`, bankMask, (p.Root.Address>>16)&bankMask, p.Root.M, p.Root.X, d.StackBytes+int(d.MirrorEnd), 1+max(0, int(d.MirrorEnd)-int(d.DirectFirst)), 8192-d.DirectEnd, d.DirectEnd+uint32(d.StackBytes))
	if p.Root.X != 0 {
		b.WriteString("    if ((real->X | real->Y) > 255u) return 0;\n")
	}
	for _, slot := range slices.Sorted(maps.Keys(d.Pages)) {
		fmt.Fprintf(&b, "    if (dp[%d] != %du) return 0;\n", slot, d.Pages[slot])
	}
	for _, slot := range d.Streams {
		fmt.Fprintf(&b, `    const unsigned stream%d = dp[%d] | (dp[%d] << 8) | (dp[%d] << 16);
    if (!((dp[%d] >= 0x40u && dp[%d] <= 0x7cu) || (dp[%d] >= 0xc0u && dp[%d] <= 0xfeu))) return 0;
`, slot, slot, slot+1, slot+2, slot+2, slot+2, slot+2, slot+2)
	}
	for _, slot := range d.Lookups {
		fmt.Fprintf(&b, `    if ((dp[%d] & 0xfeu) != 0x7eu) return 0;
    const uint8 *const page%d = region_ram + ((dp[%d] & 1u) << 16) + (dp[%d] << 8);
`, slot+2, slot, slot+2, slot+1)
	}
	// A synthetic RTS cannot be the continuation of an active caller.
	// Entry-stack comparisons also exclude ancestor unwind and adjusted returns.
	targets := map[uint32]int{}
	for _, table := range d.Tables {
		for _, to := range table.Targets {
			targets[d.Blocks[to].PC] = to
		}
	}
	b.WriteString("    if (g_cpu_return_scope) {\n        if (top > g_cpu_return_scope->entry_stack) return 0;\n        switch (g_cpu_return_scope->continuation & 0xffffu) {\n")
	for _, pc := range slices.Sorted(maps.Keys(targets)) {
		fmt.Fprintf(&b, "          case 0x%06xu:\n", pc&65535)
	}
	b.WriteString("            return 0;\n          default: break;\n        }\n    }\n")
	b.WriteString("    uint32 *const frame = sr_command_frame(real, entry_s);\n    if (!frame) return 0;\n    unsigned last = 0;\n")
	owners := map[int]uint32{}
	for pc, i := range targets {
		owners[i] = pc
	}
	all := ir.CPUFields(^ir.ContinuationState(0))
	b.WriteString(BeginState(all, fmt.Sprint(p.Root.M), fmt.Sprint(p.Root.X)))
	b.WriteString("        switch (entry) {\n")
	for _, i := range slices.Sorted(maps.Values(targets)) {
		fmt.Fprintf(&b, "          case %d: goto command_%d;\n", i, i)
	}
	b.WriteString("          default: return 0;\n        }\n")
	dest := func(to int) string {
		if to == regions.Leave {
			return "done"
		}
		return fmt.Sprintf("command_%d", to)
	}
	for i, n := range d.Blocks {
		fmt.Fprintf(&b, "      command_%d: ;\n", i)
		if pc, ok := owners[i]; ok {
			fmt.Fprintf(&b, "        last = 0x%04xu;\n", pc&65535)
		}
		depth := n.StackIn
		for j, ins := range n.Body {
			if op, ok := ir.CallStackOp(ins); ok {
				writeRegisterStack(&b, op, &depth)
				continue
			}
			if err := regionInstruction(&b, ins, n.Widths[j], n.XWidths[j], true, nil, i, j, true, true); err != nil {
				return "", err
			}
		}
		if depth != n.StackOut {
			return "", fmt.Errorf("unbalanced command at %06x", n.PC)
		}
		if t, ok := d.Tables[i]; ok {
			// The PEI high byte and absence of aliases were proved before entry.
			// Preserve both bytes in WRAM even though the matching RTS consumes them.
			fmt.Fprintf(&b, "        low[-1] = %du; low[-2] = dp[%d];\n        switch (low[-2]) {\n", t.High, t.Slot)
			for _, lo := range slices.Sorted(maps.Keys(t.Targets)) {
				fmt.Fprintf(&b, "          case %d: goto %s;\n", lo, dest(t.Targets[lo]))
			}
			// Every possible byte through the mask/shift/ADC chain was enumerated.
			b.WriteString("          default: __builtin_unreachable();\n        }\n")
			continue
		}
		if n.Branch != nil {
			fmt.Fprintf(&b, "        if (%s == %d) goto %s;\n", regName(n.Branch.Flag), n.Branch.TakeIf, dest(n.Taken))
		}
		fmt.Fprintf(&b, "        goto %s;\n", dest(n.Next))
	}
	b.WriteString("      done: ;\n" + CommitState(all) + "        *frame = ((uint32)real->PB << 16) | last;\n        return 1;\n      }\n#endif\n#endif\n    (void)cpu; (void)entry_s; (void)entry; return 0;\n")
	name := c.helper("region_state", "int", "CpuState *cpu, uint16 entry_s, unsigned entry", b.String())
	c.mu.Lock()
	p.Helper = name
	c.mu.Unlock()
	c.NoteSemantic("REGION_STATE", p.Root.Address)
	return name, nil
}

// dispatchMemory is used only for the checked command component. Reads of
// the input stream retain the mapper, including carries out of the bank.
// Indexed DB accesses that carry out of $7f reach the low bank-$80 mirror.
func dispatchMemory(b *strings.Builder, raw ir.Op, name string) bool {
	var s ir.SegRef
	switch v := raw.(type) {
	case ir.Read:
		s = v.Seg
		if s.Kind == ir.DPIndirectLong {
			if s.Index == nil {
				fmt.Fprintf(b, "          uint8 %s = page%d[dp[%d]];\n", valueName(v.Out), s.Offset, s.Offset)
			} else {
				fmt.Fprintf(b, "          const unsigned %s = stream%d + cpu->Y;\n          %s %s = cpu_read%d(real, (uint8)(%s >> 16), (uint16)%s);\n", name, s.Offset, ctype(v.Width), valueName(v.Out), v.Width*8, name, name)
			}
			return true
		}
	case ir.Write:
		s = v.Seg
	default:
		return false
	}
	if s.Kind != ir.AbsoluteBank {
		return false
	}
	fmt.Fprintf(b, "          const unsigned %s = (0x10000u + %s) & 0x1ffffu;\n", name, wramOffset(s))
	switch v := raw.(type) {
	case ir.Read:
		fmt.Fprintf(b, "          %s %s = region_ram[%s];\n", ctype(v.Width), valueName(v.Out), name)
		if v.Width == 2 {
			fmt.Fprintf(b, "          %s |= (uint16)region_ram[(%s + 1u) & 0x1ffffu] << 8;\n", valueName(v.Out), name)
		}
	case ir.Write:
		fmt.Fprintf(b, "          region_ram[%s] = (uint8)%s;\n", name, valueName(v.Src))
		if v.Width == 2 {
			fmt.Fprintf(b, "          region_ram[(%s + 1u) & 0x1ffffu] = (uint8)(%s >> 8);\n", name, valueName(v.Src))
		}
	}
	return true
}
