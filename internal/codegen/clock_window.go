package codegen

import (
	"fmt"
	"strings"

	"github.com/DerrickGold/snesrecomp-go/internal/cpu65816"
	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// ClockWindowBlock describes original instructions before any packing or
// sharing. End is the untaken successor, including for backwards branches.
type ClockWindowBlock struct {
	Cost cpu65816.ClockEstimate
	End  uint32
}

type windowGuards struct {
	direct   uint32
	db, wide bool
	indexed  map[int]map[ir.Reg]uint32
}

// Absolute indexed addressing carries from $7e to $7f. Even the final
// byte of a word at $ffff+$ffff fits. Direct accesses use bank zero, and
// only the bottom 8 KiB is guaranteed to be WRAM there.
func (g *windowGuards) memory(s ir.SegRef, width int) bool {
	if s.AddressParameter != nil || width < 1 || width > 2 {
		return false
	}
	end := s.Offset + uint32(width)
	switch s.Kind {
	case ir.WorkRAM:
		return s.Index == nil && end <= 0x20000
	case ir.AbsoluteBank:
		g.db = true
		g.wide = g.wide || end > 0x2000 || s.Index != nil
	case ir.Direct:
		return end <= 0x2000
	default:
		return false
	}
	return true
}

func (g *windowGuards) check(i int) string {
	var out string
	for _, r := range []ir.Reg{ir.A, ir.X, ir.Y} {
		if end := g.indexed[i][r]; end != 0 {
			out += fmt.Sprintf("region_dp + %s > %du || ", regName(r), 0x2000-end)
		}
	}
	return out
}

// ClockWindowHelper keeps scalar state in locals across all internal
// branches. The owner accepts a checkpoint only after the next block's
// complete address guard passes. On every side exit that block is still
// unexecuted and the previous block is pending with its original entry MX.
func (c *CompactCatalog) ClockWindowHelper(f ir.RoutineFlow, nodes []int, costs map[int]ClockWindowBlock, resume map[int]int) (string, error) {
	root := f.Blocks[nodes[0]]
	guards := windowGuards{indexed: make(map[int]map[ir.Reg]uint32)}
	for _, i := range nodes {
		body, _, ok := ir.ClockBody(f.Blocks[i])
		if !ok {
			return "", nil
		}
		bounds, ok := ir.ClockDirectBounds(body, f.Blocks[i].M, f.Blocks[i].X)
		if !ok {
			return "", nil
		}
		guards.direct = max(guards.direct, bounds[""])
		guards.indexed[i] = bounds
		for _, ins := range body {
			for _, op := range ins {
				switch v := op.(type) {
				case ir.Read:
					ok = guards.memory(v.Seg, v.Width)
				case ir.Write:
					ok = guards.memory(v.Seg, v.Width)
				case ir.IncMem:
					ok = guards.memory(v.Seg, v.Width)
				case ir.BitSetMem, ir.BitClearMem:
					return "", nil
				}
				if !ok {
					return "", nil
				}
			}
		}
	}
	var b strings.Builder
	b.WriteString("#if SR_CLOCK_WINDOWS_ENABLED && SNESRECOMP_COMPACT_SHIPPING && SNESRECOMP_FAST_BUS > 1\n")
	b.WriteString("    CpuState *real = cpu; SrClockWindow window; unsigned result;\n")
	fmt.Fprintf(&b, "    if (real->emulation || !real->ram || real->_flag_D || real->m_flag != %du || real->x_flag != %du || !sr_unobserved_wram(0)) return 0;\n", root.M, root.X)
	if root.X != 0 {
		b.WriteString("    if ((real->X | real->Y) > 255u) return 0;\n")
	}
	if guards.wide {
		b.WriteString("    if (real->DB != 0x7eu) return 0;\n")
	} else if guards.db {
		b.WriteString("    if ((real->DB & 0x40u) && real->DB != 0x7eu) return 0;\n")
	}
	b.WriteString("    uint8 *const region_ram = real->ram; const unsigned region_dp = real->D;\n    (void)region_ram; (void)region_dp;\n")
	if guards.direct != 0 {
		fmt.Fprintf(&b, "    if (region_dp > %du) return 0;\n", 0x2000-guards.direct)
	}
	fmt.Fprintf(&b, "    if (%s!sr_clock_window_open(real, 0x%06xu, &window)) return 0;\n", guards.check(nodes[0]), root.PC)
	const state = ir.ChangedA | ir.ChangedX | ir.ChangedY | ir.ChangedP | ir.ChangedN | ir.ChangedZ | ir.ChangedC | ir.ChangedV
	b.WriteString(BeginState(state, fmt.Sprint(root.M), fmt.Sprint(root.X)))
	for _, i := range nodes {
		node := f.Blocks[i]
		body, branch, _ := ir.ClockBody(node)
		fmt.Fprintf(&b, "      node_%d: ;\n", resume[i])
		m := node.M
		for j, ins := range body {
			if err := regionInstruction(&b, ir.CanonicalValues(ins), m, node.X, false, nil, i, j, true, false); err != nil {
				return "", err
			}
			for _, v := range ins {
				switch v.(type) {
				case ir.RepFlags:
					m = 0
				case ir.SepFlags:
					m = 1
				}
			}
		}
		edge := func(t int) string {
			exit := fmt.Sprintf("result = %du; goto finish;", resume[t])
			if _, ok := costs[t]; !ok {
				return exit
			}
			next := f.Blocks[t]
			row := costs[i]
			cost := row.Cost
			base := cost.Base
			if next.PC != row.End {
				base += cost.Taken
			}
			charge := fmt.Sprintf("%du", base)
			if cost.DirectPage != 0 {
				charge += fmt.Sprintf(" + ((region_dp & 255u) ? %du : 0u)", cost.DirectPage)
			}
			if cost.IORebate != 0 && !guards.wide {
				charge += fmt.Sprintf(" - ((real->DB & 0x40u) ? 0u : %du)", cost.IORebate)
			}
			return fmt.Sprintf("if (%s!sr_clock_window_next(&window, 0x%06xu, %du, %s)) { %s } goto node_%d;", guards.check(t), next.PC, 2*next.M+next.X, charge, exit, resume[t])
		}
		if branch != nil {
			fmt.Fprintf(&b, "        if (%s == %d) { %s }\n", regName(branch.Flag), branch.TakeIf, edge(node.Exit.Edges[1].Target))
		}
		fmt.Fprintf(&b, "        %s\n", edge(node.Exit.Edges[0].Target))
	}
	b.WriteString("      finish:\n")
	b.WriteString(CommitState(state))
	b.WriteString("          real->m_flag = cpu->m_flag;\n      }\n    sr_clock_window_close(&window);\n    return result;\n#else\n    (void)cpu; return 0;\n#endif\n")
	return c.helper("clock_window", "unsigned", "CpuState *cpu", b.String()), nil
}
