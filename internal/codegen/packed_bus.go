package codegen

import (
	"fmt"
	"strings"
)

// The primary executor can inline the same low-RAM test and byte assembly
// dozens of times. Share only repeated calls in its emitted step templates.
// Never modify the canonical operation, a native span or the record encoding.
// The normal bus implementation still decides whether each access is direct.
func writeSharedPackedBus(c *strings.Builder, keys []string, operations map[string]CompactRunOp) *strings.Replacer {
	var bindings []string
	for _, width := range []int{1, 2} {
		for _, write := range []bool{false, true} {
			fn, result, param, arg, ret := readFunction(width), ctype(width), "", "", "return "
			if write {
				fn, result, param, arg, ret = writeFunction(width), "void", ", "+ctype(width)+" value", ", value", ""
			}
			call := fn + "(cpu,"
			sites := 0
			for _, key := range keys {
				op := operations[key]
				if op.pair == nil {
					sites += strings.Count(op.body, call)
				} else {
					for _, child := range op.pair {
						sites += strings.Count(child.body, call)
					}
				}
				if sites >= 2 {
					break
				}
			}
			if sites < 2 {
				continue
			}
			if len(bindings) == 0 {
				c.WriteString("\n#ifndef SNESRECOMP_HOT_PACKED_HELPER\n#define SNESRECOMP_HOT_PACKED_HELPER(name)\n#endif\n")
			}
			name := "sr_packed_" + strings.TrimPrefix(fn, "cpu_")
			bindings = append(bindings, call, name+"(cpu,")
			fmt.Fprintf(c, `#if SNESRECOMP_SHARED_BUS && SNESRECOMP_FAST_BUS > 1 && SNESRECOMP_COMPACT_SHIPPING
SNESRECOMP_HOT_PACKED_HELPER(%s)
static NOINLINE %s %s(CpuState *cpu, uint8 bank, uint16 address%s) {
    %s%s(cpu, bank, address%s);
}
#else
#define %s %s
#endif
`, name, result, name, param, ret, fn, arg, name, fn)
		}
	}
	if len(bindings) == 0 {
		return nil
	}
	return strings.NewReplacer(bindings...)
}
