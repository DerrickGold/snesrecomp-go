package codegen

import (
	"fmt"
	"strings"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// No speculative access may escape the ordinary WRAM image. Stage the
// bounded store set until a verified RTS is reached. Reject overlapping
// later reads, and preserve the actual return word even on success.
func renderIndexedReturn(p *ir.ThreadedReturn) string {
	k := p.Key
	var b strings.Builder
	fmt.Fprintf(&b, "    if (target == 0x%06xu && real->PB == 0x%02xu && real->m_flag == %du && real->x_flag == %du) {\n", k.Address, k.Address>>16, k.M, k.X)
	if k.X != 0 {
		b.WriteString("      if ((real->X | real->Y) > 255u) return 0;\n")
	}
	for _, n := range p.Nodes {
		if n.Memory.Binary {
			b.WriteString("      if (real->_flag_D) return 0;\n")
			break
		}
	}
	const all = ^ir.ContinuationState(0)
	b.WriteString(BeginState(all, fmt.Sprint(k.M), fmt.Sprint(k.X)))
	var stores []int
	for i, n := range p.Nodes {
		if n.Preflight {
			if g := WRAMGuards(n.Memory, k.X); g != "" {
				fmt.Fprintf(&b, "        if (%s) return 0;\n", g)
			}
		}
		address := func(s ir.SegRef) string {
			a := wramAddress(s)
			if n.Memory.FullBank && s.Kind == ir.AbsoluteBank {
				a = "(((uint32)real->DB & 1u) << 16) + " + a
			}
			return a
		}
		for _, ops := range n.Body {
			var inner strings.Builder
			for _, raw := range ir.CanonicalValues(ops) {
				switch op := raw.(type) {
				case ir.Write:
					if !n.Preflight || len(stores) >= 4 || (op.Width != 1 && op.Width != 2) {
						return ""
					}
					j := len(stores)
					fmt.Fprintf(&b, "        uint32 addr%d; uint16 val%d;\n", j, j)
					fmt.Fprintf(&inner, "          addr%d = %s;\n          if (addr%d <= (unsigned)real->S + 2u && addr%d + %du > (unsigned)real->S + 1u) return 0;\n          val%d = %s;\n", j, address(op.Seg), j, j, op.Width, j, valueName(op.Src))
					stores = append(stores, op.Width)
					continue
				case ir.IncMem:
					return ""
				case ir.Read:
					for j, w := range stores {
						fmt.Fprintf(&inner, "          if ((uint32)((%s) - addr%d + %du) < %du) return 0;\n", address(op.Seg), j, op.Width-1, op.Width+w-1)
					}
				}
				lines, err := decisionInstruction([]ir.Op{raw}, k.M, k.X, "reject", n.Preflight, n.Memory.FullBank)
				if err != nil {
					return ""
				}
				fmt.Fprintf(&inner, "          %s\n", strings.Join(lines, "\n          "))
			}
			fmt.Fprintf(&b, "        {\n%s        }\n", inner.String())
		}
		fmt.Fprintf(&b, "        if (%s %s %d) {\n", regName(n.Branch.Flag), []string{"!=", "=="}[p.Take[i]], n.Branch.TakeIf)
		for j, w := range stores {
			fmt.Fprintf(&b, "          sr_write_wram%d(real, addr%d, (uint%d)val%d);\n", 8*w, j, 8*w, j)
		}
		b.WriteString(CommitState(all))
		fmt.Fprintf(&b, "          cpu_trace_block(real, 0x%06xu);\n          return 1;\n        }\n", p.RTS[i])
	}
	b.WriteString("      }\n    }\n")
	return b.String()
}

// A static script walk suggests candidates, never an exhaustive set. Test
// the live post-push target once in the runtime, including on a guard miss.
func (c *CompactCatalog) indexedGuard(pc uint32) string {
	if c == nil || !c.ThreadedCalls || len(c.IndexedReturns[pc]) == 0 {
		return ""
	}
	var body strings.Builder
	for _, p := range c.IndexedReturns[pc] {
		body.WriteString(renderIndexedReturn(p))
	}
	if body.Len() == 0 {
		return ""
	}
	src := leafFastPath + "    CpuState *real = cpu;\n" + body.String()
	if strings.Contains(src, "goto reject;") {
		src += "reject:\n    return 0;\n"
	}
	src += "#else\n    (void)cpu; (void)target;\n#endif\n    return 0;"
	return c.helper("indexed_return", "int", "CpuState *cpu, uint32 target", src)
}

func (c *CompactCatalog) indexedFallback(op ir.Call, cpu, entry, site string) (string, string) {
	pc := *op.SourcePC & 0xffffff
	args := fmt.Sprintf("%s, %s, %s, 0x%04xu", cpu, entry, site, *op.TableBase)
	if guard := c.indexedGuard(pc); guard != "" {
		return "sr_call_indexed_guarded(" + args + ", " + guard + ")", guard
	}
	// One shared driver avoids two copies of the paired-tail loop when
	// only some call sites have a proven return candidate.
	if c != nil && c.ThreadedCalls && len(c.IndexedReturns) != 0 {
		return "sr_call_indexed_guarded(" + args + ", NULL)", ""
	}
	return c.indexedHelper() + "(" + args + ")", ""
}
