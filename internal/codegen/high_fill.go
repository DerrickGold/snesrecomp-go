package codegen

import (
	"fmt"
	"math/bits"
	"strings"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
	"github.com/DerrickGold/snesrecomp-go/internal/ir/regions"
)

// FillHelper uses the existing single-exit region ABI and observer gates.
// The memory plan bounds every store before the first byte is written.
// Byte stores retain odd alignment, little-endian order and overlapping
// writes, including word stores whose stride is only one byte.
func (c *CompactCatalog) FillHelper(p *regions.StatePlan) (string, error) {
	f := p.Fill
	if f == nil || len(p.Blocks) != 1 || p.Traversal == nil || p.Addresses == nil {
		return "", fmt.Errorf("missing preflight for strided fill")
	}
	var b strings.Builder
	b.WriteString(leafFastPath + "#if !SNESRECOMP_REVERSE_DEBUG && SNESRECOMP_BLOCK_TRACE_MODE == SNESRECOMP_BLOCK_TRACE_LATEST\n")
	fmt.Fprintf(&b, `    extern bool g_tailcall_context_valid;
    CpuState *real = cpu;
    unsigned top = real->S;
    if (real->emulation || !real->ram || g_tailcall_context_valid ||
        (unsigned)g_recomp_stack_top >= kRuntimeRecompStackCapacity ||
        top < 3u || top >= 0x2000u || top > entry_s ||
        real->m_flag != %du || real->x_flag != %du || !sr_unobserved_wram(0)) return 0;
`, p.Root.M, p.Root.X)
	if !p.Addresses.IndependentPB {
		fmt.Fprintf(&b, "    if (real->PB != 0x%02xu) return 0;\n", p.Root.Address>>16)
	}
	if p.Root.X != 0 {
		b.WriteString("    if ((real->X | real->Y) > 255u) return 0;\n")
	}
	regionEntryAddresses(&b, p)
	traversalEntry(&b, p)
	fmt.Fprintf(&b, `#ifdef SNESRECOMP_REGION_TEST
    extern int sr_test_region(uint32, int, uint32, unsigned, unsigned, unsigned, unsigned);
    const uint32 root = 0x%06xu;
    if (!sr_test_region(root, 0, 0, 0, 0, 0, 0)) return 0;
#endif
`, p.Root.Address)
	base := ""
	switch f.Kind {
	case ir.Direct:
		base = "real->D + "
	case ir.AbsoluteBank:
		base = "(real->DB == 0x7fu ? 0x10000u : 0u) + "
	case ir.WorkRAM:
	default:
		return "", fmt.Errorf("unsupported fill destination %q", f.Kind)
	}
	value := fmt.Sprintf("%du", f.Value)
	if f.Source != "" {
		value = "real->" + string(f.Source)
	}
	fmt.Fprintf(&b, `    uint8 *const dst = real->ram + %s0x%xu;
    const unsigned value = %s;
    unsigned i = real->%s;
`, base, f.Offset, value, f.Index)
	width := ir.IndexWidth(p.Root.X)
	n := p.Blocks[0]
	// An even step preserves the parity of the first byte address in both
	// directions. Check the actual pointer (including DP, bank and cursor).
	// memcpy avoids imposing a uint16 effective type on the WRAM byte array.
	if f.Width == 2 && f.Step%2 == 0 {
		b.WriteString(`#if !defined(SNESRECOMP_DISABLE_ALIGNED_FILLS) && defined(UINTPTR_MAX) && defined(__BYTE_ORDER__) && defined(__ORDER_LITTLE_ENDIAN__) && __BYTE_ORDER__ == __ORDER_LITTLE_ENDIAN__ && (defined(__clang__) || (defined(__GNUC__) && (__GNUC__ > 4 || (__GNUC__ == 4 && __GNUC_MINOR__ >= 7))))
    if (((uintptr_t)(dst + i) & 1u) == 0) {
        const uint16 word = (uint16)value;
        for (;;) {
            __builtin_memcpy(__builtin_assume_aligned(dst + i, 2), &word, sizeof(word));
`)
		if err := fillLatch(&b, f, n, width, "            "); err != nil {
			return "", err
		}
		b.WriteString("        }\n    } else\n#endif\n")
	}
	b.WriteString("    for (;;) {\n        dst[i] = (uint8)value;\n")
	if f.Width == 2 {
		b.WriteString("        dst[i + 1u] = (uint8)(value >> 8);\n")
	}
	if err := fillLatch(&b, f, n, width, "        "); err != nil {
		return "", err
	}
	fmt.Fprintf(&b, `    }
    cpu_trace_block(real, 0x%06xu);
#ifdef SNESRECOMP_REGION_TEST
    sr_test_region(root, 4, 1, 0, %d, 0, 0);
#endif
    real->%s = (uint16)i;
`, n.PC, bits.OnesCount16(uint16(p.Outputs)), f.Index)
	// CMP changes only the live C/N/Z mirrors. A decrement changes
	// only the N/Z mirrors. Neither synchronizes the packed status.
	if f.Step > 0 {
		b.WriteString("    real->_flag_C = 1;\n")
	}
	fmt.Fprintf(&b, `    real->_flag_Z = i == %du;
    real->_flag_N = ((i - %du) & %su) != 0;
    return 1;
#endif
#endif
    (void)cpu; (void)entry_s;
    return 0;
`, f.Limit, f.Limit, signBit(width))
	name := c.helper("region_state", "int", "CpuState *cpu, uint16 entry_s", b.String())
	c.mu.Lock()
	p.Helper = name
	c.mu.Unlock()
	c.NoteSemantic("REGION_STATE", p.Root.Address)
	return name, nil
}

// Both store paths implement the same width-aware cursor, branch and
// profiling events. Neither path forms a pointer past the final store.
func fillLatch(b *strings.Builder, f *regions.FillPlan, n regions.StateNode, width int, indent string) error {
	if f.Step > 0 {
		fmt.Fprintf(b, "%si += %du;\n", indent, f.Step)
	} else {
		fmt.Fprintf(b, "%si = (%s)(i - %du);\n", indent, ctype(width), -f.Step)
	}
	fmt.Fprintf(b, `#ifdef SNESRECOMP_REGION_TEST
%ssr_test_region(root, 1, 0x%06xu, 0, %d, %d, %d);
#endif
`, indent, n.Last, n.LocalWrites, n.RemovedWrites, n.CrossBlockWrites)
	switch f.Flag {
	case ir.ZF:
		fmt.Fprintf(b, "%sif (i == %du) break;\n", indent, f.Limit)
	case ir.C:
		fmt.Fprintf(b, "%sif (i >= %du) break;\n", indent, f.Limit)
	case ir.N:
		fmt.Fprintf(b, "%sif (i & %su) break;\n", indent, signBit(width))
	default:
		return fmt.Errorf("unsupported fill latch %q", f.Flag)
	}
	fmt.Fprintf(b, `#ifdef SNESRECOMP_REGION_TEST
%ssr_test_region(root, 2, 0, 0, 0, 0, 0);
#endif
`, indent)
	return nil
}
