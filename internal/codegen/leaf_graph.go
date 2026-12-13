package codegen

import (
	"fmt"
	"strings"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

func writeReturnImage(out *strings.Builder, long, staged bool) {
	if long {
		if staged {
			out.WriteString("        low[2] = real->PB;\n")
		} else {
			out.WriteString("        low[2] = cpu->PB;\n")
		}
	}
	out.WriteString("        low[1] = (uint8)(ret >> 8);\n        low[0] = (uint8)ret;\n")
}

// Only preflighted WRAM operations ever touch real memory. On a declined
// branch the IR has proved no guest stores were executed. Restore the
// JSR/JSL image too, so the ordinary call sees the exact original machine.
func (c *CompactCatalog) emitLeafGraph(out *strings.Builder, s *ir.LeafSummary, bytes, deferred int, args *ir.CallOperands) bool {
	g := s.Graph
	if len(g.Nodes) == 0 {
		return false
	}
	var plan *ir.RegionState
	if c.Semantic.Boundaries {
		plan = s.StatePlan()
		if plan == nil {
			return false
		}
		out.WriteString(beginCallState(plan.Inputs, s, args))
	} else if g.Partial {
		fmt.Fprintf(out, `        {
        struct { uint16 A, X, Y; uint8 P, _flag_N, _flag_Z, _flag_C, _flag_V, m_flag, x_flag, _flag_D; } state = {
            real->A, real->X, real->Y, real->P, real->_flag_N, real->_flag_Z,
            real->_flag_C, real->_flag_V, %du, %du, 0 }, *cpu = &state;
`, s.M, s.X)
	}
	label := func(i int) string {
		if i == ir.LeafFallback {
			return "leaf_retry"
		}
		return fmt.Sprintf("leaf_block_%d", i)
	}
	for i, n := range g.Nodes {
		if i > 0 {
			fmt.Fprintf(out, "      %s: ;\n", label(i))
		}
		if i != 0 && i == deferred {
			writeReturnImage(out, s.Long, true)
		}
		if n.Copy != nil {
			writeTerminatedCopy(out, n.Copy, bytes+g.ExtraBytes)
		}
		if n.Repeat != 0 {
			fmt.Fprintf(out, "        for (unsigned reps=%du; reps; --reps) {\n", n.Repeat)
		}
		depth := n.FrameBytes + n.StackIn
		if !c.emitLeafBody(out, s, n.Body, &depth, args) {
			return false
		}
		if n.Repeat != 0 {
			out.WriteString("        }\n")
		}
		if n.Push != nil {
			p := *n.Push
			p.Offset += depth - n.FrameBytes
			// low is the lowest byte of the outer return image.
			if p.Long {
				pb := "real->PB"
				if s.Long {
					pb = "(uint8)(site->route->pc24 >> 16)"
				}
				if p.KnownPB {
					pb = fmt.Sprintf("%du", p.PB)
				}
				fmt.Fprintf(out, "        low[-%d] = %s;\n", p.Offset+1, pb)
			}
			if args == nil {
				fmt.Fprintf(out, "        low[-%d] = %du; low[-%d] = %du;\n", p.End()-1, p.Word>>8, p.End(), uint8(p.Word))
			} else {
				word := parameterName(args.Bind(uint32(p.Word), 2))
				fmt.Fprintf(out, "        low[-%d] = (uint8)(%s >> 8); low[-%d] = (uint8)%s;\n", p.End()-1, word, p.End(), word)
			}
		}
		if n.Next == ir.LeafReturn {
			if plan != nil {
				out.WriteString(CommitState(plan.Commit[i].After))
			}
			if args == nil {
				fmt.Fprintf(out, "        cpu_trace_block(real, 0x%06Xu);\n", n.PC)
			} else {
				fmt.Fprintf(out, "        cpu_trace_block(real, %s);\n", parameterName(args.Bind(n.PC, 4)))
			}
			out.WriteString("        goto leaf_done;\n")
			continue
		}
		if n.Branch != nil {
			fmt.Fprintf(out, "        if (%s == %d) goto %s;\n", regName(n.Branch.Flag), n.Branch.TakeIf, label(n.Taken))
		}
		fmt.Fprintf(out, "        goto %s;\n", label(n.Next))
	}
	out.WriteString("      leaf_done: ;\n")
	if g.Partial && plan == nil {
		for _, r := range []ir.Reg{ir.A, ir.X, ir.Y, ir.P, ir.N, ir.ZF, ir.C, ir.V} {
			if s.Outputs.Has(r) {
				fmt.Fprintf(out, "        real->%s = %s;\n", strings.TrimPrefix(regName(r), "cpu->"), regName(r))
			}
		}
	}
	out.WriteString("        real->host_return_valid = 1;\n        return -1;\n")
	if g.Partial || plan != nil {
		out.WriteString("        }\n")
	}
	if g.CopyGuard {
		fmt.Fprintf(out, "      leaf_retry: memcpy(low-%d, saved, sizeof saved);\n", g.ExtraBytes)
	} else if g.Partial {
		out.WriteString("      leaf_retry: ;\n")
		if deferred != 0 {
			return true
		}
		for i := 0; i < bytes; i++ {
			fmt.Fprintf(out, "        low[%d] = old%d;\n", i, i)
		}
	}
	return true
}
