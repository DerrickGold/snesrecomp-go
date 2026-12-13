package codegen

import (
	"fmt"
	"strings"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

func chainKey(b ir.FlowBlock) Variant { return Variant{b.PC, b.M, b.X} }

// A local continuation may be a public entry in a different function.
// Freeze the intersection after discovery and check it again locally.
// This prevents duplicating a shared tail in every caller that embeds it.
func (c *CompactCatalog) ObserveChains(f ir.RoutineFlow, links map[int]int) {
	if c.ChainOwners != nil {
		return
	}
	pred := make(map[int]int, len(links))
	for from, to := range links {
		pred[to] = from
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.chainParents == nil {
		c.chainParents = map[Variant]Variant{}
		c.chainCounts = map[Variant]int{}
		c.chainShared = map[Variant]bool{}
	}
	for i, b := range f.Blocks {
		key := chainKey(b)
		c.chainCounts[key]++
		j, found := pred[i]
		if !found {
			c.chainShared[key] = true
			continue
		}
		p := chainKey(f.Blocks[j])
		if prior, seen := c.chainParents[key]; seen && prior != p {
			c.chainShared[key] = true
		}
		c.chainParents[key] = p
	}
}

// A joined packed stream can duplicate a pooled record and split a
// shared region across owners. Require both endpoints to have a single
// owner. Native helpers can still be shared by identical owner pairs.
func (c *CompactCatalog) PrivateOwners() map[Variant]Variant {
	owners := map[Variant]Variant{}
	for k, p := range c.chainParents {
		if !c.chainShared[k] && (!c.PackBlock(k.Address) || (c.chainCounts[k] == 1 && c.chainCounts[p] == 1)) {
			owners[k] = p
		}
	}
	return owners
}

func (c *CompactCatalog) PrivateContinuation(from, to ir.FlowBlock) bool {
	p, ok := c.ChainOwners[chainKey(to)]
	return ok && p == chainKey(from)
}

// Match the complete emitted call, including its PC. Never infer the
// instructions from the text or fold a sequence containing extra hooks.
func (c *CompactCatalog) blockRun(line string, pc uint32) (compactRun, bool) {
	s, ok := strings.CutPrefix(line, "sr_compact_run_block(cpu, ")
	if !ok {
		return compactRun{}, false
	}
	name, ok := strings.CutSuffix(s, fmt.Sprintf(", 0x%06Xu);", pc&0xffffff))
	if !ok {
		return compactRun{}, false
	}
	c.mu.Lock()
	r, exists := c.runs[name]
	c.mu.Unlock()
	return r, exists && r.pc != nil && *r.pc == pc
}

// BareRun removes only the entry wrapper. Preserve the record's guest
// origin for layout. Whole-run promotion instead needs a plain run key,
// since it uses the key's PC to decide whether to emit an entry hook.
func (c *CompactCatalog) BareRun(line string, pc uint32) (string, bool) {
	r, ok := c.blockRun(line, pc)
	if !ok || !c.Semantic.Entries {
		return "", false
	}
	if c.WholeRuns > 0 {
		return c.CompactRun(r.ops, nil), true
	}
	name, _, _ := strings.Cut(strings.TrimPrefix(line, "sr_compact_run_block(cpu, "), ",")
	return "sr_compact_run(cpu, " + name + ");", true
}

// A branch to the head's old stop lands on the first appended operation.
// Branches inside the appended run are rebased on a private operand slice.
// A backedge to its first instruction already contains its own entry hook.
func (c *CompactCatalog) JoinPacked(first, second string, pc, next uint32) (string, bool) {
	return c.JoinPackedEntries(first, second, pc, next, false)
}

func (c *CompactCatalog) JoinPackedEntries(first, second string, pc, next uint32, skipNext bool) (string, bool) {
	a, ok := c.blockRun(first, pc)
	if !ok {
		return "", false
	}
	b, ok := c.blockRun(second, next)
	if !ok || len(a.ops)+1+len(b.ops) > 96 {
		return "", false
	}
	ops := append([]CompactRunOp(nil), a.ops...)
	if !skipNext || !c.Semantic.Entries {
		ops = append(ops, blockEntry(next))
	}
	base := uint32(len(ops))
	for _, op := range b.ops {
		if op.relative {
			op.args = append([]compactRunArg(nil), op.args...)
			op.args[0].value += base
		}
		ops = append(ops, op)
	}
	if !fitsPackedGraph(ops) {
		return "", false
	}
	return c.CompactRun(ops, &pc), true
}

// A pair of ordinary native instruction helpers can share the call and
// return. Keep both instruction scopes and the exact observation point.
// Validate both original calls against the typed instructions before use.
func (c *CompactCatalog) JoinNative(first, second string, a, b []ir.Op, next uint32) (string, bool) {
	return c.JoinNativeEntries(first, second, a, b, next, false)
}

func (c *CompactCatalog) JoinNativeEntries(first, second string, a, b []ir.Op, next uint32, skipNext bool) (string, bool) {
	ctx := Context{Compact: c}
	var body strings.Builder
	for i, ops := range [][]ir.Op{a, b} {
		line, ok := ctx.CompactInstruction(ops)
		if !ok || line != [2]string{first, second}[i] {
			return "", false
		}
		if i == 1 && (!skipNext || !c.Semantic.Entries) {
			fmt.Fprintf(&body, "    cpu_trace_block(cpu, 0x%06X);\n    WatchdogCheck();\n", next&0xffffff)
		}
		body.WriteString("    {\n")
		for _, op := range ops {
			lines, err := EmitOperation(&Context{}, op)
			if err != nil {
				return "", false
			}
			body.WriteString("      " + strings.Join(lines, "\n      ") + "\n")
		}
		body.WriteString("    }\n")
	}
	return c.helper("chain", "void", "CpuState *cpu", body.String()) + "(cpu);", true
}
