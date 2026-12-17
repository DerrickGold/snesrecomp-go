package codegen

import (
	"fmt"
	"strings"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

func (c *CompactCatalog) indexedHelper() string {
	if c != nil && c.ThreadedCalls {
		return "sr_call_indexed_resolved"
	}
	return "sr_call_indexed"
}

// The shared call consumes an activation only on a non-local exit. The
// enclosing function must never pop it twice.
func (c *CompactCatalog) IndexedCallLines(op ir.Call) []string {
	expr, _ := c.indexedExpr(op, "cpu", "_entry_s")
	return []string{"{ int _jsr = " + expr + ";",
		"  if (_jsr >= 0) return (RecompReturn)_jsr;", "}"}
}

// CallbackHelper implements a bounded group of iterations. -1 resumes the
// original head, -(2+i) selects a regular exit, nonnegative values are
// already unwound. Nothing speculative survives a guard miss.
func (c *CompactCatalog) CallbackHelper(p *ir.CallbackLoop) string {
	var b strings.Builder
	var requires []string
	fmt.Fprint(&b, `
#if SNESRECOMP_COMPACT_SHIPPING && SNESRECOMP_FAST_BUS > 1 && !SNESRECOMP_TRACE && !SNESRECOMP_TRACE_RECORDER && !SNESRECOMP_WATCHDOG && !SNESRECOMP_COUNT_WATCHDOG_HEADERS && !defined(SNESRECOMP_FAST_BUS_IMPLEMENTATION) && SNESRECOMP_BLOCK_TRACE_MODE == SNESRECOMP_BLOCK_TRACE_LATEST
    CpuState *real = cpu;
    for (unsigned left = 32; left; --left) {
`)
	fmt.Fprintf(&b, "      if (real->emulation || !real->ram || real->m_flag != %d || real->x_flag != %d) break;\n", p.M, p.X)
	if p.X != 0 {
		b.WriteString("      if ((real->X | real->Y) > 255u) break;\n")
	}
	if p.Binary {
		b.WriteString("      if (real->_flag_D) break;\n")
	}
	b.WriteString(BeginState(p.State.Inputs, fmt.Sprint(p.M), fmt.Sprint(p.X)))
	for id, n := range p.Nodes {
		if id != 0 {
			fmt.Fprintf(&b, "      part%d: ;\n", id)
		}
		if n.Preflight {
			if guard := WRAMGuards(n.Memory, p.X); guard != "" {
				fmt.Fprintf(&b, "        if (%s) break;\n", guard)
			}
		}
		for _, ins := range n.Body {
			// Each instruction owns its temporary scope. Equivalent
			// copies in other routines should share one helper.
			ins = ir.CanonicalValues(ins)
			var lines []string
			var err error
			if n.Preflight {
				lines, err = WRAMInstruction(ins, p.M, p.X)
			} else {
				lines, err = DecisionInstruction(ins, p.M, p.X, "reject")
			}
			if err != nil {
				return ""
			}
			fmt.Fprintf(&b, "        {\n          %s\n        }\n", strings.Join(lines, "\n          "))
		}
		// Only publish a completed piece. Reads in another piece may
		// require values written in a predecessor's private locals.
		commit := func() {
			b.WriteString(CommitState(p.State.Commit[id].After))
			fmt.Fprintf(&b, "          cpu_trace_block(real, 0x%06Xu);\n", n.PC)
		}
		if n.Call != nil {
			commit()
			expr, guard := c.indexedExpr(*n.Call, "real", "entry_s")
			if guard != "" {
				requires = append(requires, guard)
			}
			fmt.Fprintf(&b, "        { int k = %s;\n", expr)
			b.WriteString("          if (k >= 0) return k;\n        }\n")
			// A width change resumes at the precise original decode. On
			// success, even for an unchanged width, reload all inputs.
			b.WriteString("        switch (((real->m_flag & 1u) << 1) | (real->x_flag & 1u)) {\n")
			for mode, to := range n.Resume {
				if to != 0 {
					fmt.Fprintf(&b, "        case %d: return %d;\n", mode, to-1)
				}
			}
			b.WriteString("        default: continue;\n        }\n")
			continue
		}
		transfer := func(to int) {
			if to >= 0 {
				fmt.Fprintf(&b, "          goto part%d;\n", to)
				return
			}
			commit()
			fmt.Fprintf(&b, "          return %d;\n", to-1)
		}
		if n.Branch != nil {
			fmt.Fprintf(&b, "        if (%s == %d) {\n", regName(n.Branch.Flag), n.Branch.TakeIf)
			transfer(n.Next[1])
			b.WriteString("        } else {\n")
			transfer(n.Next[0])
			b.WriteString("        }\n")
		} else {
			transfer(n.Next[0])
		}
	}
	b.WriteString("      }\n    }\n")
	if strings.Contains(b.String(), "goto reject;") {
		b.WriteString("reject:\n")
	}
	b.WriteString("#else\n    (void)cpu; (void)entry_s;\n#endif\n    return -1;")
	return c.helper("callback", "int", "CpuState *cpu, uint16 entry_s", b.String(), requires...)
}
