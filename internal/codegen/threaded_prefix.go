package codegen

import (
	"fmt"
	"strings"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// ThreadedPrefixHelper returns the original block to resume. Check each
// writing node before its first instruction. A data-dependent read in a
// read-only node may instead roll back to the last completed node. Never
// replay an earlier store or restart a partially completed handler.
func (c *CompactCatalog) ThreadedPrefixHelper(p *ir.ThreadedPrefix, m, x uint8) string {
	var b strings.Builder
	root := p.Members[0]
	fmt.Fprintf(&b, "\n#if SNESRECOMP_COMPACT_SHIPPING && SNESRECOMP_FAST_BUS > 1 && !SNESRECOMP_TRACE && !SNESRECOMP_TRACE_RECORDER && !SNESRECOMP_WATCHDOG && !SNESRECOMP_COUNT_WATCHDOG_HEADERS && !defined(SNESRECOMP_FAST_BUS_IMPLEMENTATION) && SNESRECOMP_BLOCK_TRACE_MODE == SNESRECOMP_BLOCK_TRACE_LATEST\n    CpuState *real = cpu;\n    if (real->emulation || !real->ram || real->m_flag != %d || real->x_flag != %d || !sr_unobserved_wram(0)) return %d;\n", m, x, root)
	if x != 0 {
		fmt.Fprintf(&b, "    if ((real->X | real->Y) > 255u) return %d;\n", root)
	}
	if p.Binary {
		fmt.Fprintf(&b, "    if (real->_flag_D) return %d;\n", root)
	}
	const all = ^ir.ContinuationState(0)
	var nodes strings.Builder
	checkpoint := false
	for i, n := range p.Nodes {
		if i != 0 {
			fmt.Fprintf(&nodes, "      part%d: ;\n", i)
		}
		reject := fmt.Sprintf("reject%d", i)
		var insns strings.Builder
		if n.Preflight {
			if guard := WRAMGuards(n.Memory, x); guard != "" {
				fmt.Fprintf(&insns, "        if (%s) { next = %d; goto finish; }\n", guard, p.Members[i])
			}
		}
		for _, ops := range n.Body {
			lines, err := decisionInstruction(ir.CanonicalValues(ops), m, x, reject, n.Preflight, n.Memory.FullBank)
			if err != nil {
				return ""
			}
			fmt.Fprintf(&insns, "        {\n          %s\n        }\n", strings.Join(lines, "\n          "))
		}
		rollback := strings.Contains(insns.String(), "goto "+reject+";")
		if rollback {
			if n.Preflight || n.Memory.Writes != 0 {
				return ""
			}
			checkpoint = true
			nodes.WriteString("        saved = state;\n")
		}
		nodes.WriteString(insns.String())
		fmt.Fprintf(&nodes, "        cpu_trace_block(real, 0x%06Xu);\n", n.PC)
		jump := func(j int) string {
			if j < 0 {
				return fmt.Sprintf("next = %d; goto finish;", p.Exits[-j-1])
			}
			return fmt.Sprintf("goto part%d;", j)
		}
		if n.Branch != nil {
			fmt.Fprintf(&nodes, "        if (%s == %d) { %s }\n", regName(n.Branch.Flag), n.Branch.TakeIf, jump(n.Next[1]))
		}
		fmt.Fprintf(&nodes, "        %s\n", jump(n.Next[0]))
		if rollback {
			fmt.Fprintf(&nodes, "      %s: state = saved; next = %d; goto finish;\n", reject, p.Members[i])
		}
	}
	b.WriteString(beginState(all, fmt.Sprint(m), fmt.Sprint(x), checkpoint))
	b.WriteString("        int next;\n")
	b.WriteString(nodes.String())
	b.WriteString("      finish:\n")
	b.WriteString(CommitState(all))
	fmt.Fprintf(&b, "        return next;\n      }\n#else\n    (void)cpu;\n    return %d;\n#endif", root)
	return c.helper("handler_prefix", "int", "CpuState *cpu", b.String())
}
