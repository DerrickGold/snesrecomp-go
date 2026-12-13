package codegen

import (
	"fmt"
	"strings"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

type spanTable struct {
	bodies   []string
	prefixes map[ir.SpanSite]int
}

// Keep ordinary records byte-exact behind a new prefix. A guard miss leaves
// the cursor pointing at the first original record. A hit consumes the whole
// span without a secondary lookup or CPU state handoff between instructions.
func nativeSpans(names []string, runs map[string]compactRun, ids map[string]uint32, widths map[string][]int, budget, escapeBytes int, opt SemanticOptions) spanTable {
	in := make([][]*ir.SpanStep, len(names))
	for i, name := range names {
		for _, op := range runs[name].ops {
			in[i] = append(in[i], nativeStep(op))
		}
	}
	table := spanTable{prefixes: make(map[ir.SpanSite]int)}
	for _, span := range ir.SelectNativeSpans(in, min(budget, 1<<16)) {
		first := span.Sites[0]
		ops := runs[names[first.Run]].ops[first.Start : first.Start+len(span.Steps)]
		body, ok := nativeSpanBody(span, ops, ids, widths, escapeBytes, opt)
		if !ok {
			continue
		}
		for _, site := range span.Sites {
			table.prefixes[site] = len(table.bodies)
		}
		table.bodies = append(table.bodies, body)
	}
	return table
}

// ID 1 is reserved in ordinary streams. A separate table keeps the original
// IDs and both target-sized dispatch tables stable, even with many spans.
func (t spanTable) prefix(data []byte, run, step int) []byte {
	id, ok := t.prefixes[ir.SpanSite{Run: run, Start: step}]
	if !ok {
		return data
	}
	data = append(data, 1, byte(id))
	if len(t.bodies) > 256 {
		data = append(data, byte(id>>8))
	}
	return data
}

func (t spanTable) writeHandlers(c *strings.Builder) {
	if len(t.bodies) == 0 {
		return
	}
	c.WriteString("#ifndef SNESRECOMP_COMPACT_COLD_ATTRIBUTES\n#define SNESRECOMP_COMPACT_COLD_ATTRIBUTES\n#endif\n")
	for i, body := range t.bodies {
		fmt.Fprintf(c, "NOINLINE SNESRECOMP_COMPACT_COLD_ATTRIBUTES static const uint8 *sr_compact_span_%d(CpuState *cpu, const uint8 *code) {\n%s    return code;\n}\n", i, body)
	}
	c.WriteString("static const uint8 *(*const sr_span_table[])(CpuState *, const uint8 *) = {\n")
	for i := range t.bodies {
		fmt.Fprintf(c, "    sr_compact_span_%d,\n", i)
	}
	c.WriteString("};\n")
}

func (t spanTable) writeCase(c *strings.Builder) {
	if len(t.bodies) == 0 {
		return
	}
	size := 1
	if len(t.bodies) > 256 {
		size = 2
	}
	fmt.Fprintf(c, `        SR_COMPACT_RUN_CASE(1) {
            unsigned slot = sr_compact_read_operand(code, %d);
            if (slot >= %du) return;
            code = sr_span_table[slot](cpu, code + %d);
            SR_COMPACT_RUN_NEXT();
        }
`, size, len(t.bodies), size)
}

func nativeStep(op CompactRunOp) *ir.SpanStep {
	var s *ir.SpanStep
	if op.pair != nil {
		s = ir.NativeSpanStep(op.key, op.pair[0].typed, op.pair[1].typed)
	} else {
		s = ir.NativeSpanStep(op.key, op.typed)
	}
	if s == nil {
		return nil
	}
	j := 0
	for _, ins := range s.Instructions {
		for _, a := range ins.Args {
			if j >= len(op.args) || a.Parameter.Width != op.args[j].width || a.Value != op.args[j].value {
				return nil
			}
			j++
		}
	}
	if j != len(op.args) {
		return nil
	}
	return s
}

func nativeSpanBody(span ir.NativeSpan, ops []CompactRunOp, ids map[string]uint32, widths map[string][]int, escapeBytes int, opt SemanticOptions) (string, bool) {
	trim := opt.Boundaries
	var out strings.Builder
	out.WriteString("            /* native span")
	for _, op := range ops {
		fmt.Fprintf(&out, " %d", ids[op.key])
	}
	out.WriteString(" */\n")
	out.WriteString("            #if SNESRECOMP_COMPACT_SHIPPING && SNESRECOMP_FAST_BUS > 1 && !SNESRECOMP_TRACE && !SNESRECOMP_TRACE_RECORDER && !SNESRECOMP_WATCHDOG && !SNESRECOMP_COUNT_WATCHDOG_HEADERS && !defined(SNESRECOMP_FAST_BUS_IMPLEMENTATION)\n")
	out.WriteString("            CpuState *real = cpu;\n            if (!cpu->emulation && cpu->ram")
	if span.Check.Binary {
		out.WriteString(" && !cpu->_flag_D")
	}
	if guard := wramGuards(span.Check, 0, true); guard != "" {
		fmt.Fprintf(&out, " && !(%s)", guard)
	}
	out.WriteString(") {\n")
	if trim {
		var block ir.StateBlock
		for _, step := range span.Steps {
			for _, ins := range step.Instructions {
				block.Body = append(block.Body, ins.Ops)
			}
		}
		state := ir.PlanRegionState([]ir.StateBlock{block}, false)
		if state == nil {
			return "", false
		}
		if opt.Profit && !state.Cost(len(span.Steps), []ir.WRAMBlock{span.Check}, false).Worthwhile() {
			return "", false
		}
		out.WriteString(BeginState(state.Inputs, "real->m_flag", "real->x_flag"))
	} else {
		out.WriteString("                struct { uint16 A,X,Y; uint8 P,_flag_N,_flag_Z,_flag_C,_flag_V,m_flag,x_flag,_flag_D; } state = {\n                    real->A,real->X,real->Y,real->P,real->_flag_N,real->_flag_Z,real->_flag_C,real->_flag_V,real->m_flag,real->x_flag,0 }, *cpu = &state;\n")
	}
	if span.Check.Reads+span.Check.Writes > 0 {
		out.WriteString("                uint8 *ram = real->ram;\n")
	}
	offset := 0
	for i, step := range span.Steps {
		op := ops[i]
		offset++
		if ids[op.key] >= 255 {
			offset += escapeBytes
		}
		slot := 0
		for _, ins := range step.Instructions {
			out.WriteString("                {\n")
			for j := range ins.Args {
				arg := op.args[slot]
				width := widths[op.key][slot]
				slot++
				fmt.Fprintf(&out, "                    uint%d _operand%d = ", 8*arg.width, j)
				if width == 0 {
					fmt.Fprintf(&out, "%du;\n", arg.value)
				} else {
					fmt.Fprintf(&out, "sr_compact_read_operand(code + %d, %d);\n", offset, width)
					offset += width
				}
			}
			for _, operation := range ins.Ops {
				lines, err := spanOperation(operation)
				if err != nil {
					return "", false
				}
				fmt.Fprintf(&out, "                    %s\n", strings.Join(lines, "\n                    "))
			}
			out.WriteString("                }\n")
		}
	}
	for _, r := range []ir.Reg{ir.A, ir.X, ir.Y, ir.P, ir.N, ir.ZF, ir.C, ir.V} {
		if span.Commit.Has(r) {
			fmt.Fprintf(&out, "                real->%s = %s;\n", strings.TrimPrefix(regName(r), "cpu->"), regName(r))
		}
	}
	if trim {
		out.WriteString("              }\n")
	}
	fmt.Fprintf(&out, "                code += %d;\n            }\n            #endif\n", offset)
	return out.String(), true
}

// Live widths can differ across callers with identical operand templates.
// Never give a CpuState accessor a pointer to the scalar copy.
func spanOperation(raw ir.Op) ([]string, error) {
	switch op := raw.(type) {
	case ir.Read:
		addr := wramAddress(op.Seg)
		return []string{fmt.Sprintf("%s %s = %s;", ctype(op.Width), valueName(op.Out), spanLoad(op.Width, addr))}, nil
	case ir.Write:
		return []string{spanStore(op.Width, wramAddress(op.Seg), valueName(op.Src))}, nil
	case ir.IncMem:
		lines := []string{fmt.Sprintf("{ uint32 addr = %s;", wramAddress(op.Seg)),
			fmt.Sprintf("  %s v = (%s)(%s + (%d));", ctype(op.Width), ctype(op.Width), spanLoad(op.Width, "addr"), op.Delta),
			"  " + spanStore(op.Width, "addr", "v")}
		lines = appendIndented(lines, setNZNoP("v", op.Width), "  ")
		return append(lines, "}"), nil
	case ir.ReadParameter:
		return EmitOperation(nil, op)
	case ir.WriteReg:
		if op.Width == 0 {
			return []string{scalarWrite(op.Reg, 0, valueName(op.Src))}, nil
		}
	case ir.ShiftRun:
		return append(emitShiftRunValue(op), scalarWrite(ir.A, op.WriteWidth, "_shift_value")), nil
	}
	return WRAMInstruction([]ir.Op{raw}, 0, 0)
}

func scalarWrite(reg ir.Reg, width int, value string) string {
	field := regName(reg)
	narrow, flag := zeroExtendLow(value), "cpu->x_flag"
	if reg == ir.A {
		narrow, flag = preserveHigh(field, value), "cpu->m_flag"
	}
	switch width {
	case 0:
		value = flag + " ? " + narrow + " : " + value
	case 1:
		value = narrow
	}
	return field + " = (uint16)(" + value + ");"
}

// Addresses are pure, checked expressions. Use the same two little-endian
// bytes as the shipping bus even for unaligned words. Keeping the pointer
// local avoids reloading it and calling size-optimized bus helpers mid-span.
func spanLoad(width int, addr string) string {
	if width == 1 {
		return "ram[" + addr + "]"
	}
	return fmt.Sprintf("((uint16)ram[%[1]s] | ((uint16)ram[%[1]s + 1u] << 8))", addr)
}

func spanStore(width int, addr, value string) string {
	line := fmt.Sprintf("ram[%s] = (uint8)%s;", addr, value)
	if width == 2 {
		line += fmt.Sprintf(" ram[%s + 1u] = (uint8)(%s >> 8);", addr, value)
	}
	return line
}
