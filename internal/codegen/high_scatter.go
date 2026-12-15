package codegen

import (
	"fmt"
	"strings"

	"github.com/DerrickGold/snesrecomp-go/internal/ir/regions"
)

// ScatterHelper emits the same word DAG for native and packed entries.
// Only pure, upper-half mapper reads and unobserved WRAM loads can happen
// before the rejection tests. Bailout replays the rejected record exactly
// once, including its pre-rejection writes and any external hook.
func (c *CompactCatalog) ScatterHelper(p *regions.StatePlan) (string, error) {
	s := p.Scatter
	var b strings.Builder
	b.WriteString(leafFastPath + "#if !SNESRECOMP_REVERSE_DEBUG && !SNESRECOMP_ROM_SHADOW && SNESRECOMP_BLOCK_TRACE_MODE == SNESRECOMP_BLOCK_TRACE_LATEST\n")
	fmt.Fprintf(&b, `    extern bool g_tailcall_context_valid;
    unsigned d = cpu->D, top = cpu->S;
    if (!cpu->ram || cpu->emulation || cpu->m_flag || cpu->x_flag ||
        cpu->_flag_D || (cpu->DB & 0x40u) || g_tailcall_context_valid ||
        d > %du || top < %du || top > entry_s || top >= 0x2000u ||
        !sr_unobserved_wram(0)) return 0;
    unsigned x = cpu->X, y = cpu->Y, slot = sr_read_wram16(cpu, %du), last = 0;
`, s.MaxD, s.MinS, s.Slot)
	// Drop dead flag calculations and hoist invariant page fields. The
	// address proof excludes every other writer, including the stack.
	used := make([]bool, len(s.Values))
	mutable := map[uint32]bool{}
	for _, w := range s.Writes {
		used[w.Value], used[w.Guard] = true, true
		if w.Base == "direct" {
			mutable[w.Offset] = true
		}
	}
	for _, k := range s.Bail {
		used[k] = true
	}
	for k := len(used) - 1; k > 0; k-- {
		if used[k] {
			v := s.Values[k]
			used[v.A], used[v.B], used[v.C] = true, true, true
		}
	}
	// Copy only dense records, including the exit lookahead. The low
	// bit names the first byte. A single mask bounds stack use at 32 bytes.
	bytes := uint32(3) << s.InputStride
	for k, v := range s.Values {
		if used[k] && v.Op == "record" {
			bytes |= 3 << v.Immediate
		}
	}
	span := s.InputBytes <= 32 && bytes == (uint32(1)<<s.InputBytes)-1
	readWord := func(off uint32) string {
		if span {
			return fmt.Sprintf("SR_SCATTER_WORD(%du)", off)
		}
		return fmt.Sprintf("cpu_read16(cpu, cpu->DB, (uint16)(y + %du))", off)
	}
	var body strings.Builder
	names := make([]string, len(used))
	for i, v := range s.Values {
		if i == 0 || !used[i] {
			continue
		}
		names[i] = fmt.Sprintf("r%d", i)
		if v.Op == "direct" && !mutable[v.Immediate] {
			fmt.Fprintf(&b, "    const unsigned %s = sr_read_wram16(cpu, d + %du);\n", names[i], v.Immediate)
			continue
		}
		var value string
		a, t := names[v.A], names[v.B]
		switch v.Op {
		case "slot", "x", "y":
			names[i] = v.Op
			continue
		case "const":
			names[i] = fmt.Sprintf("%du", v.Immediate)
			continue
		case "direct":
			value = fmt.Sprintf("sr_read_wram16(cpu, d + %du)", v.Immediate)
		case "record":
			value = readWord(v.Immediate)
		case "not":
			value = "!" + a
		case "select":
			value = a + " ? " + t + " : " + names[v.C]
		default:
			op := scatterOperators[v.Op]
			if op == "" {
				return "", fmt.Errorf("unknown scatter operation %q", v.Op)
			}
			value = a + " " + op + " " + t
		}
		fmt.Fprintf(&body, "        const unsigned %s = (uint16)(%s);\n", names[i], value)
	}
	fmt.Fprintf(&b, "    while (x <= %du && slot <= %du && y >= 0x8000u && y <= %du) {\n", s.MaxX, s.MaxSlot, 65536-s.InputBytes)
	if span {
		fmt.Fprintf(&b, `#if SNESRECOMP_ROM_PAGING && defined(SNESRECOMP_HAS_ROM_SPAN) && SNESRECOMP_HAS_ROM_SPAN
        uint8 row[%d];
        if (!sr_bus_read_rom_span(cpu->DB, (uint16)y, row, sizeof row)) break;
#define SR_SCATTER_WORD(i) ((unsigned)row[i] | ((unsigned)row[(i) + 1u] << 8))
#else
#define SR_SCATTER_WORD(i) cpu_read16(cpu, cpu->DB, (uint16)(y + (i)))
#endif
`, s.InputBytes)
	}
	b.WriteString(body.String())
	for _, k := range s.Bail {
		fmt.Fprintf(&b, "        if (%s) break;\n", names[k])
	}
	for _, w := range s.Writes {
		var addr string
		switch w.Base {
		case "direct":
			addr = fmt.Sprintf("d + %du", w.Offset)
		case "x", "slot":
			addr = fmt.Sprintf("%s + %du", w.Base, w.Offset)
		case "stack":
			addr = "top - 1u"
		case "counter":
			addr = fmt.Sprintf("%du", w.Offset)
		default:
			return "", fmt.Errorf("unknown scatter destination %q", w.Base)
		}
		b.WriteString("        ")
		if names[w.Guard] != "1u" {
			fmt.Fprintf(&b, "if (%s) ", names[w.Guard])
		}
		fmt.Fprintf(&b, "sr_write_wram16(cpu, %s, (uint16)%s);\n", addr, names[w.Value])
	}
	fmt.Fprintf(&b, "        last = %s;\n", readWord(uint32(s.InputStride)))
	if span {
		b.WriteString("#undef SR_SCATTER_WORD\n")
	}
	// LDA writes N/Z into P, CLC cleared P.C. CMP changes the mirrors only.
	// The positive Y step cannot wrap or change signed half on this path.
	fmt.Fprintf(&b, `        x += %du;
        y += %du;
        slot++;
        if (last == %du) break;
    }
    if (y == cpu->Y) return 0;
    cpu->A = (uint16)last;
    cpu->X = (uint16)x;
    cpu->Y = (uint16)y;
    cpu->P = (uint8)((cpu->P & ~0x83u) | (last == 0 ? 2u : 0u) | ((last & 0x8000u) >> 8));
    cpu->_flag_V = 0;
    cpu->_flag_Z = last == %du;
    cpu->_flag_C = last >= %du;
    cpu->_flag_N = ((last - %du) & 0x8000u) != 0;
    cpu_trace_block(cpu, cpu->_flag_Z ? 0x%06xu : 0x%06xu);
    return cpu->_flag_Z;
#endif
#endif
    (void)cpu; (void)entry_s;
    return 0;
`, s.OutputStride, s.InputStride, s.Sentinel, s.Sentinel, s.Sentinel, s.Sentinel, s.FinalPC, s.RepeatPC)
	name := c.helper("scatter", "int", "CpuState *cpu, uint16 entry_s", b.String())
	c.mu.Lock()
	p.Helper = name
	c.mu.Unlock()
	c.NoteSemantic("REGION_STATE", p.Root.Address)
	return name, nil
}

var scatterOperators = map[string]string{
	"add": "+", "sub": "-", "xor": "^", "and": "&", "or": "|", "lsr": ">>", "asl": "<<", "cmp": ">=", "both": "&&", "either": "||",
}
