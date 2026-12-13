package codegen

import (
	"fmt"
	"sort"
	"strings"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// One native preflight for all checked bodies. The low half describes
// M/X, JSL, binary arithmetic, DB policy, eager push and stack bounds.
// The upper half can hold a single D/X/Y guard with a 13-bit limit.
// A remaining local guard or rollback requirement prevents an eager push.
const sharedFrameSupport = leafFastPath + `
static NOINLINE uint8 *sr_shared_leaf_frame(CpuState *cpu, uint16 entry_s,
        const SrRowCallSite *site, uint32 shape) {
    extern bool g_tailcall_context_valid;
    const unsigned top = cpu->S, bytes = 2u + ((shape >> 2) & 1u);
    const unsigned depth = (shape >> 7) & 7u, extra = (shape >> 10) & 63u;
    const unsigned active = (unsigned)g_recomp_stack_top;
    if (cpu->emulation || !cpu->ram || g_tailcall_context_valid ||
        active >= kRuntimeRecompStackCapacity || active + depth >= kRuntimeRecompStackCapacity ||
        top - 3u >= 0x2000u - 3u || top < bytes + extra || top - bytes > entry_s ||
        cpu->m_flag != ((shape >> 1) & 1u) || cpu->x_flag != (shape & 1u) ||
        ((shape & 8u) && cpu->_flag_D) ||
        ((shape & 16u) && (cpu->DB & 0x40u)) ||
        ((shape & 32u) && (cpu->DB & 0xfeu) != 0x7eu)) return NULL;
    unsigned gate = shape >> 16;
    if (gate) {
        unsigned address = (gate & 0x2000u) ? cpu->D : 0;
        if (gate & 0x4000u) address += cpu->X;
        if (gate & 0x8000u) address += cpu->Y;
        if (address > (gate & 0x1fffu)) return NULL;
    }
    uint8 *low = cpu->ram + top + 1u - bytes;
    if (shape & 64u) {
        const uint16 ret = (uint16)(site->pc_flags + bytes);
        if (bytes == 3u) low[2] = cpu->PB;
        low[1] = (uint8)(ret >> 8);
        low[0] = (uint8)ret;
    }
    return low;
}
#endif
`

func beginCallState(inputs ir.ContinuationState, s *ir.LeafSummary, args *ir.CallOperands) string {
	if args != nil {
		// Each caller's entry widths were checked before reaching this point.
		return BeginState(inputs, "real->m_flag", "real->x_flag")
	}
	return BeginState(inputs, fmt.Sprint(s.M), fmt.Sprint(s.X))
}

func sharedCallEntry(b *strings.Builder, s *ir.LeafSummary, args *ir.CallOperands, bytes int) bool {
	shape := uint32(s.M)<<1 | uint32(s.X) | uint32(bytes-2)<<2
	w := s.Memory
	if w.Binary {
		shape |= 8
	}
	if w.FullBank {
		shape |= 32
	} else if w.CheckDB {
		shape |= 16
	}
	w.CheckDB, w.FullBank = false, false
	if len(w.Guards) == 1 {
		g := w.Guards[0]
		if g.Delta == 0 && g.Limit < 0x2000 && (g.Index == "" && g.Direct || g.Index == ir.X || g.Index == ir.Y) {
			bound := g.Limit
			if g.Direct {
				bound |= 0x2000
			}
			if g.Index == ir.X {
				bound |= 0x4000
			}
			if g.Index == ir.Y {
				bound |= 0x8000
			}
			shape |= bound << 16
			w.Guards = nil
		}
	}
	b.WriteString("    CpuState *real = cpu;\n")
	push := len(w.Guards) == 0
	if g := s.Graph; g != nil {
		push = push && !g.Partial && !g.CopyGuard
		if g.CopyGuard {
			b.WriteString("    const unsigned top = cpu->S;\n")
		}
		// The graph limits imply depth <= 7 and at most 7*3+20*2 bytes.
		// Keep a full local check if a future budget exceeds that encoding.
		if g.Depth > 7 || g.ExtraBytes > 63 {
			push = false
		} else {
			shape |= uint32(g.Depth)<<7 | uint32(g.ExtraBytes)<<10
		}
	}
	if push {
		shape |= 64
	}
	expr := fmt.Sprintf("0x%xu", shape)
	if args != nil {
		expr = parameterName(args.Bind(shape, 4))
	}
	fmt.Fprintf(b, "    uint8 *low = sr_shared_leaf_frame(cpu, entry_s, site, %s);\n    if (low", expr)
	if g := s.Graph; g != nil && (g.Depth > 7 || g.ExtraBytes > 63) {
		fmt.Fprintf(b, " && cpu->S >= %du && (unsigned)g_recomp_stack_top + %du < kRuntimeRecompStackCapacity", bytes+g.ExtraBytes, g.Depth)
	}
	if check := WRAMGuards(w, s.X); check != "" {
		fmt.Fprintf(b, " && !(%s)", check)
	}
	b.WriteString(") {\n")
	if !push {
		fmt.Fprintf(b, "        const uint16 ret = (uint16)(site->pc_flags + %du);\n", bytes)
	}
	return push
}

type boundCall struct {
	name string
	args ir.CallOperands
}

// Wait until the final used set is known. Group identical lowerings of
// the typed parameterized IR, including every guard, branch and commit.
// Singleton bodies keep their original constants and three-argument ABI.
func (c *CompactCatalog) writeSharedCalls(h, src *strings.Builder, names []string) map[string]bool {
	groups := make(map[string][]boundCall)
	var order []string
	for _, name := range names {
		if s := c.checkedCalls[name]; s != nil {
			var operands ir.CallOperands
			body := c.renderLeaf(s, &operands)
			if body == "" {
				continue
			}
			if rows := groups[body]; len(rows) == 0 {
				order = append(order, body)
			} else if len(rows[0].args) != len(operands) {
				// Leave the original helper in place for a different layout.
				continue
			}
			groups[body] = append(groups[body], boundCall{name, operands})
		}
	}
	// names arrive sorted. A sorted list of keys keeps definition order
	// independent of map iteration or regeneration worker count.
	sort.Strings(order)
	shared := make(map[string]bool)
	count := 0
	for _, body := range order {
		rows := groups[body]
		if len(rows) < 2 {
			continue
		}
		emitCallFamily(h, src, body, rows)
		for _, r := range rows {
			shared[r.name] = true
		}
		count++
	}
	fmt.Fprintf(h, "#define SNESRECOMP_SHARED_CALL_MEMBERS %d\n#define SNESRECOMP_SHARED_CALL_FAMILIES %d\n", len(shared), count)
	return shared
}

// Bind only the differences. Most families need one extra argument.
// For wider tuples use a constant row with only the varying columns.
func emitCallFamily(h, src *strings.Builder, body string, rows []boundCall) {
	name := compactSymbol("macro", "shared-call/"+rows[0].name+body)
	var init strings.Builder
	operands := make([]string, len(rows))
	args := make([]ir.CallOperands, len(rows))
	for i, r := range rows {
		args[i] = r.args
	}
	columns := ir.PlanCallColumns(args)
	field := ""
	switch len(columns.Varying) {
	case 0:
	case 1:
		field = ", uint32 arg"
		for i, r := range rows {
			operands[i] = fmt.Sprintf(", 0x%xu", r.args[columns.Varying[0]])
		}
	default:
		field = ", const uint32 *arg"
		fmt.Fprintf(h, "extern const uint32 %s_data[];\n", name)
		fmt.Fprintf(src, "\nconst uint32 %s_data[] = {\n", name)
		for i, r := range rows {
			operands[i] = fmt.Sprintf(", %s_data + %d", name, i*len(columns.Varying))
			src.WriteString("    ")
			for _, j := range columns.Varying {
				fmt.Fprintf(src, "0x%xu,", r.args[j])
			}
			src.WriteByte('\n')
		}
		src.WriteString("};\n")
	}
	for i, col := range columns.Fields {
		value := fmt.Sprintf("0x%xu", col.Base)
		if col.Index >= 0 {
			value = "arg"
			if len(columns.Varying) > 1 {
				value = fmt.Sprintf("arg[%d]", col.Index)
			}
			if col.Base != 0 {
				value += fmt.Sprintf(" + 0x%xu", col.Base)
			}
		}
		fmt.Fprintf(&init, "    const uint32 _operand%d = %s;\n", i, value)
	}
	fmt.Fprintf(h, "int %s(%s%s);\n", name, leafParams, field)
	for i, r := range rows {
		fmt.Fprintf(h, "#define %s(cpu, entry_s, raw) %s((cpu), (entry_s), (raw)%s)\n", r.name, name, operands[i])
	}
	fmt.Fprintf(src, "\nNOINLINE int %s(%s%s) {\n%s\n}\n", name, leafParams, field, strings.Replace(body, leafFastPath, leafFastPath+init.String(), 1))
}
