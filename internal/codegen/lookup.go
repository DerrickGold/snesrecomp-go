package codegen

import (
	"fmt"
	"strings"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
	"github.com/DerrickGold/snesrecomp-go/internal/ir/regions"
)

// LookupHelper shares one guarded body across caller widths whenever
// their normalized operation streams agree. A failed guard has no effects.
// No access below the guard can retry, even after a scatter or rollover.
func (c *CompactCatalog) LookupHelper(p *regions.LookupPlan) (string, error) {
	var b strings.Builder
	b.WriteString(leafFastPath + "#if !SNESRECOMP_REVERSE_DEBUG && SNESRECOMP_BLOCK_TRACE_MODE == SNESRECOMP_BLOCK_TRACE_LATEST\n")
	fmt.Fprintf(&b, `    CpuState *real = cpu;
    unsigned top = real->S;
    if (!real->ram || real->emulation || real->_flag_D || !sr_unobserved_wram(0) ||
        top < 3u || top > 0x1ffdu || real->D + %du > 0x2000u ||
        (top + 2u >= real->D && top - 2u < real->D + %du)) return 0;
`, p.DPBytes, p.DPBytes)
	for _, off := range p.Guards {
		fmt.Fprintf(&b, "    if (sr_read_wram8(real, real->D + %du) > 0x1fu) return 0;\n", off)
	}
	fmt.Fprintf(&b, `    cpu_mirrors_to_p(real);
    sr_write_wram8(real, top, real->P);
    sr_write_wram8(real, top - 1u, 0x%02xu);
    sr_write_wram8(real, top - 2u, 0x%02xu);
`, p.ExitDB, p.Bank)
	var local *lookupLocals
	if c.Semantic.AlgorithmLoops {
		local = beginLookupLocals(&b, p)
	}
	b.WriteString(BeginState(ir.ChangedA|ir.ChangedX|ir.ChangedY|ir.ChangedC, "real->m_flag", "real->x_flag"))
	for i, block := range p.Blocks {
		if i > 0 {
			fmt.Fprintf(&b, "      lk_%d: ;\n", i)
		}
		m, x := block.M, block.X
		for _, ins := range block.Body {
			b.WriteString("        {\n")
			for _, raw := range ins {
				if err := lookupOp(&b, raw, p.Bank, &m, &x, local); err != nil {
					return "", err
				}
			}
			b.WriteString("        }\n")
		}
		if block.Branch != nil {
			fmt.Fprintf(&b, "        if (cpu->_flag_Z == %du) goto lk_%d;\n", block.Branch.TakeIf, block.Taken)
		}
		if block.Next >= 0 {
			fmt.Fprintf(&b, "        goto lk_%d;\n", block.Next)
		}
	}
	b.WriteString(CommitState(ir.ChangedA | ir.ChangedX | ir.ChangedY))
	fmt.Fprintf(&b, `        real->DB = 0x%02xu;
        cpu_p_to_mirrors(real);
        cpu_trace_block(real, 0x%06xu);
        return 1;
      }
#endif
#endif
    (void)cpu; return 0;
`, p.ExitDB, p.FinalPC)
	name := c.helper("lookup_chain", "int", "CpuState *cpu", b.String())
	if p.Selection != nil {
		c.mu.Lock()
		p.Selection.Helper = name
		c.mu.Unlock()
	}
	return name, nil
}

func lookupOp(b *strings.Builder, raw ir.Op, bank byte, m, x *byte, local *lookupLocals) error {
	// The plan admits only the two banks that are entirely work RAM.
	window, ok := ir.FullWorkRAMBank(bank)
	if !ok {
		return fmt.Errorf("lookup bank %02x is not work RAM", bank)
	}
	base := window.Base
	if local != nil {
		switch v := raw.(type) {
		case ir.Read:
			local.read(b, v, base)
			return nil
		case ir.Write:
			local.write(b, v.Seg, v.Width, base, valueName(v.Src))
			return nil
		case ir.IncMem:
			// LookupPlan allows only direct, bounded DP increments.
			fmt.Fprintf(b, "          { %s v = (%s)(%s + (%d));\n",
				ctype(v.Width), ctype(v.Width), local.direct(v.Seg.Offset, v.Width), v.Delta)
			local.write(b, v.Seg, v.Width, base, "v")
			for _, line := range setNZNoP("v", v.Width) {
				fmt.Fprintf(b, "            %s\n", line)
			}
			b.WriteString("          }\n")
			return nil
		}
	}
	switch v := raw.(type) {
	case ir.RepFlags, ir.SepFlags:
		change, _ := ir.StatusFacts(raw)
		*m, *x = change.Widths(*m, *x)
		if change.Mask&0x20 != 0 {
			fmt.Fprintf(b, "          cpu->m_flag = %d;\n", *m)
		}
		if change.Mask&0x10 != 0 {
			fmt.Fprintf(b, "          cpu->x_flag = %d;", *x)
			if change.NarrowsIndex() {
				b.WriteString(" cpu->X &= 255u; cpu->Y &= 255u;")
			}
			b.WriteString("\n")
		}
		if change.Mask&1 != 0 {
			fmt.Fprintf(b, "          cpu->_flag_C = %d;\n", change.Apply(0)&1)
		}
	case ir.Read:
		if v.Seg.Kind == ir.DPIndirect {
			// Carries into the mirror and words straddling the bank end
			// wrap each byte separately. No unaligned halfword assumptions.
			fmt.Fprintf(b, "          unsigned ptr = 0x%xu + sr_read_wram16(real, real->D + %du) + %s;\n", base, v.Seg.Offset, regName(*v.Seg.Index))
			fmt.Fprintf(b, "          %s %s = sr_read_wram8(real, ptr & 0x1ffffu)", ctype(v.Width), valueName(v.Out))
			if v.Width == 2 {
				b.WriteString(" | ((uint16)sr_read_wram8(real, (ptr + 1u) & 0x1ffffu) << 8)")
			}
			b.WriteString(";\n")
			return nil
		}
		if v.Seg.Kind == ir.AbsoluteBank {
			v.Seg.Offset += base
		}
		fmt.Fprintf(b, "          %s %s = sr_read_wram%d(real, %s);\n", ctype(v.Width), valueName(v.Out), v.Width*8, wramAddress(v.Seg))
	case ir.Write:
		if v.Seg.Kind == ir.AbsoluteBank {
			v.Seg.Offset += base
		}
		fmt.Fprintf(b, "          sr_write_wram%d(real, %s, (%s)%s);\n", v.Width*8, wramAddress(v.Seg), ctype(v.Width), valueName(v.Src))
	default:
		var lines []string
		var err error
		switch raw.(type) {
		case ir.ExchangeAccumulatorBytes, ir.Nop:
			lines, err = EmitOperation(nil, raw)
		default:
			lines, err = WRAMInstruction([]ir.Op{raw}, *m, *x)
		}
		if err != nil {
			return err
		}
		for _, s := range lines {
			fmt.Fprintf(b, "          %s\n", s)
		}
	}
	return nil
}
