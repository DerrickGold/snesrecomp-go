package codegen

import (
	"fmt"
	"strings"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// RegisterProgramHelper emits straight-line C. Guard all effective addresses
// before the first effect. Only the final register and flag values escape
// this span. The original helper still performs every PPU latch write.
func (c *CompactCatalog) RegisterProgramHelper(p ir.RegisterProgram) string {
	return c.helper(registerKind(p), "int", "CpuState *cpu", registerBody(p, false)+"    return 1;\n")
}

func registerKind(p ir.RegisterProgram) string {
	if p.HasDMA {
		return "irq_dma"
	}
	return "irq_registers"
}

func registerBody(p ir.RegisterProgram, proven bool) string {
	var guards, values, body strings.Builder
	current := map[ir.Reg]string{}
	last := map[ir.Reg]ir.RegisterStore{}
	var nz string
	var nzWidth int
	var checkedM, checkedX, ppu bool
	var sources []string
	for i, w := range p.Writes {
		ppu = ppu || w.Address < 0x4200
		if w.Reg == ir.A && !checkedM {
			fmt.Fprintf(&guards, "    if (cpu->m_flag != %du) return 0;\n", 2-w.Width)
			checkedM = true
		}
		if (w.Reg == ir.X || w.Reg == ir.Y) && !checkedX {
			fmt.Fprintf(&guards, "    if (cpu->x_flag != %du) return 0;\n", 2-w.Width)
			checkedX = true
		}
		v := fmt.Sprintf("0x%xu", w.Constant)
		if w.Load != nil {
			a := w.Load.Source
			if a.Kind != "" {
				addr := fmt.Sprintf("0x%xu", a.Offset)
				if a.Kind == ir.Direct {
					addr += " + (unsigned)cpu->D"
				}
				if a.Index != nil {
					addr += " + (unsigned)" + regName(*a.Index)
				}
				if a.Index != nil || a.Kind == ir.Direct || a.Offset+uint32(w.Width) > 0x2000 {
					fmt.Fprintf(&guards, "    if (%s > 0x%xu) return 0;\n", addr, 0x2000-w.Width)
				}
				v = fmt.Sprintf("sr_read_wram%d(cpu, %s)", 8*w.Width, addr)
			}
			name := fmt.Sprintf("v%d", i)
			fmt.Fprintf(&values, "    const %s %s = %s;\n", ctype(w.Width), name, v)
			v = name
			current[w.Reg], last[w.Reg] = v, w
			if w.Load.NZ {
				nz, nzWidth = v, w.Width
			}
		} else if w.Reg != "" {
			v = current[w.Reg]
			if v == "" {
				v = regName(w.Reg)
			}
		}
		sources = append(sources, v)
	}
	if !proven {
		body.WriteString(guards.String())
		fmt.Fprintf(&body, "    if (!sr_begin_irq_writes(cpu, %du, %t, %t)) return 0;\n", len(p.Writes), p.HasDMA, ppu)
	}
	body.WriteString(values.String())
	for i := 0; i < len(p.Writes); i++ {
		w := p.Writes[i]
		value, width := sources[i], w.Width
		// Only DMA configuration bytes can be joined. No trigger, timer
		// or PPU port may disappear. Two byte stores still cost two ticks.
		if w.Address >= 0x4300 && width == 1 && i+1 < len(p.Writes) {
			next := p.Writes[i+1]
			if next.Address == w.Address+1 && next.Width == 1 && w.Address>>4 == next.Address>>4 {
				value = fmt.Sprintf("((uint8)%s | ((uint16)(uint8)%s << 8))", value, sources[i+1])
				width = 2
				i++
			}
		}
		fmt.Fprintf(&body, "    sr_irq_write%d(0x%04xu, (%s)%s);\n", 8*width, w.Address, ctype(width), value)
	}
	for _, r := range []ir.Reg{ir.A, ir.X, ir.Y} {
		if w, ok := last[r]; ok {
			for _, line := range emitRegisterWrite(r, w.Width, current[r]) {
				fmt.Fprintf(&body, "    %s\n", line)
			}
		}
	}
	if nz != "" {
		for _, line := range setNZ(nz, nzWidth) {
			fmt.Fprintf(&body, "    %s\n", line)
		}
	}
	return body.String()
}

// A proof is local to the exact straight-line path that consumed it.
// Every predicate dominates every side effect, including clock charging.
// No reusable runtime flag survives a call, a callback or a branch.
func (c *CompactCatalog) ProvenWriteHelper(spans []ir.WriteSpan, proof ir.WriteProof) string {
	var b strings.Builder
	if proof.M != 0 {
		fmt.Fprintf(&b, "    if (cpu->m_flag != %du) return 0;\n", 2-proof.M)
	}
	if proof.X != 0 {
		fmt.Fprintf(&b, "    if (cpu->x_flag != %du) return 0;\n", 2-proof.X)
	}
	for _, bound := range proof.Bounds {
		fmt.Fprintf(&b, "    if (%s > 0x%xu) return 0;\n", ppuBase(bound.Direct, bound.Index), bound.Max)
	}
	fmt.Fprintf(&b, "    if (!sr_begin_irq_writes(cpu, %du, %t, %t)) return 0;\n", proof.Accesses, proof.DMA, proof.PPU)
	prefix := "proof"
	for _, s := range spans {
		if len(spans) > 1 {
			b.WriteString("    {\n")
		}
		if s.PPU.Count != 0 {
			writePPUTable(&b, s.PPU)
			fmt.Fprintf(&b, "    sr_apply_proven_ppu_writes(cpu, %s, writes, %du);\n", ppuBase(s.PPU.Direct, s.PPU.Index), len(s.PPU.Writes))
			if len(spans) == 1 {
				prefix = "ppu_writes"
			}
		} else {
			b.WriteString(registerBody(s.Program, true))
			if len(spans) == 1 {
				prefix = registerKind(s.Program)
			}
		}
		if len(spans) > 1 {
			b.WriteString("    }\n")
		}
	}
	b.WriteString("    return 1;\n")
	return c.helper(prefix, "int", "CpuState *cpu", b.String())
}
