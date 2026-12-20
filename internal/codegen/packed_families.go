package codegen

import (
	"fmt"
	"sort"
	"strings"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// All families retain the original value operation and width, sharing
// only address formation. The address is sampled at the original bus op.
const packedAddressHelper = `
static NOINLINE uint32 sr_packed_address(CpuState *cpu, uint16 offset, uint8 mode) {
    uint32 n = offset;
    if (mode & 1u) n += cpu->X;
    if (mode & 2u) n += cpu->Y;
    if (mode & 4u) return ((uint32)cpu->DB << 16) + n;
    return (uint16)(cpu->D + n);
}
`

func addressOperation(op ir.Op, form uint8) ([]string, compactOperand) {
	a := compactOperand{"uint8", "_address_form", fmt.Sprintf("%du", form)}
	parts := []string{"uint32 _address = sr_packed_address(cpu, 0x4a95, _address_form);"}
	const args = "cpu, (uint8)(_address >> 16), (uint16)_address"
	switch o := op.(type) {
	case ir.Read:
		parts = append(parts, fmt.Sprintf("%s %s = %s(%s);", ctype(o.Width), valueName(o.Out), readFunction(o.Width), args))
	case ir.Write:
		parts = append(parts, fmt.Sprintf("%s(%s, %s);", writeFunction(o.Width), args, valueName(o.Src)))
	}
	return parts, a
}

// Only pay for a selector when two or more distinct templates collapse to
// the same lowered body. Group before ranking for the dispatcher so changing
// its cutoff on a subsequent generation cannot change which handlers exist.
func (c *CompactCatalog) groupAddressForms(names []string, runs map[string]compactRun, h, src *strings.Builder) (map[string]compactRun, int) {
	// Take the same representative of each lowered body on every run.
	// Its typed operands can carry information absent from the body key.
	sort.Strings(names)
	counts := map[string]int{}
	bodies := map[string]CompactRunOp{}
	for _, name := range names {
		for _, op := range runs[name].ops {
			counts[op.key]++
			bodies[op.key] = op
		}
	}
	keys := make([]string, 0, len(counts))
	for k := range counts {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		a, b := keys[i], keys[j]
		return counts[a] > counts[b] || counts[a] == counts[b] && a < b
	})
	alt := map[string]string{}
	groups := map[string]int{}
	// Explicit placement plans retain their specialized prefix. Their
	// handler swaps are tied to a particular cutoff and cannot be retried.
	if c.Placement != nil {
		keys = keys[min(len(keys), c.PackedFastCount/2):]
	}
	for _, k := range keys {
		if op, ok := c.addressForm(bodies[k]); ok {
			alt[k] = op.key
			groups[op.key]++
		}
	}
	out := make(map[string]compactRun, len(names))
	saved := 0
	for _, count := range groups {
		saved += count - 1
	}
	fmt.Fprintf(h, "#define SNESRECOMP_COMPACT_PACKED_FAMILIES %d\n", saved)
	if saved == 0 {
		return runs, 0
	}
	if c.PackedNarrow {
		src.WriteString(packedAddressReader)
	} else {
		src.WriteString(packedAddressHelper)
	}
	for _, name := range names {
		run := runs[name]
		run.ops = append([]CompactRunOp(nil), run.ops...)
		for i, op := range run.ops {
			if key, ok := alt[op.key]; ok && groups[key] > 1 {
				if merged, yes := c.addressForm(op); yes && merged.key == key {
					run.ops[i] = merged
				}
			}
		}
		out[name] = run
	}
	return out, saved
}

func (c *CompactCatalog) addressForm(op CompactRunOp) (CompactRunOp, bool) {
	slot, mode, ok := ir.PackedAddress(op.typed)
	if !ok {
		return CompactRunOp{}, false
	}
	body, args, ok := instructionTemplate(op.typed, true, c, slot, mode)
	if !ok {
		return CompactRunOp{}, false
	}
	merged, ok := bindRunOperands(CompactRunOp{body: body}, "family "+body, args)
	if c.PackedNarrow && ok {
		for i, a := range args {
			if a.token == "_address_form" && i > 0 && args[i-1].ctype == "uint16" && merged.args[i].value <= 7 && merged.args[i-1].value <= 0xffff {
				merged.addressMode = i
				return merged, true
			}
		}
		return CompactRunOp{}, false
	}
	return merged, ok
}
