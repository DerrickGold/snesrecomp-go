package codegen

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// Only a ranking hint. No correctness decision relies on a PC or loop
// frequency. A common PC can occur in more than one width variant.
func (catalog *CompactCatalog) NoteRunLoops(flow ir.RoutineFlow) {
	loops := ir.FindLoops(flow)
	if len(loops) == 0 {
		return
	}
	catalog.mu.Lock()
	defer catalog.mu.Unlock()
	if catalog.wholeLoops == nil {
		catalog.wholeLoops = make(map[uint32]bool)
	}
	for _, loop := range loops {
		for _, i := range loop.Blocks {
			catalog.wholeLoops[flow.Blocks[i].PC] = true
		}
	}
}

// Match the exact call shapes still present after routine and region
// sharing. An escaped address or unrecognized caller retains the stream.
var sequenceRef = regexp.MustCompile(`\bsr_compact_sequence_[0-9a-f]{24}\b`)
var runSite = regexp.MustCompile(`\bsr_compact_run(_block)?\(cpu, (sr_compact_sequence_[0-9a-f]{24})(?:, (0x[0-9a-fA-F]+u|[A-Za-z_]\w*))?\);`)

func runCandidate(r compactRun, refs int, loop bool) ir.RunCandidate {
	candidate := ir.RunCandidate{References: refs, InLoop: loop}
	for _, op := range r.ops {
		record := ir.RunRecord{Layout: op.key}
		for _, raw := range op.typed {
			// The packed opcode emitter is the authority for which operations can
			// fall through and which literals can become operands (including banks).
			normalized, _, ok := compactOperation(raw, true)
			if !ok {
				return ir.RunCandidate{}
			}
			record.Ops = append(record.Ops, normalized)
		}
		for i, arg := range op.args {
			record.Args = append(record.Args, ir.Binding{Parameter: ir.Parameter{Slot: i, Width: arg.width}, Value: arg.value})
		}
		candidate.Records = append(candidate.Records, record)
	}
	return candidate
}

// Preserve instruction scope and the original observation order.
// These calls need neither a record pointer nor speculative guard/fallback.
func (catalog *CompactCatalog) writeWholeRun(h, c *strings.Builder, id int, plan ir.WholeRun, run compactRun, opcodes []uint32) string {
	fn := fmt.Sprintf("sr_compact_whole_%d", id)
	signature := "void " + fn + "(CpuState *cpu"
	for i := range plan.Parameters {
		signature += fmt.Sprintf(", uint32 arg%d", i)
	}
	signature += ")"
	fmt.Fprintf(h, "%s;\n", signature)
	fmt.Fprintf(c, "\nNOINLINE %s {\n    /* whole run", signature)
	for _, code := range opcodes {
		fmt.Fprintf(c, " %d", code)
	}
	c.WriteString(" */\n")
	var bodies []string
	if catalog.WholeRunLocals || catalog.Semantic.Boundaries {
		bodies = plannedLocalBodies(run, catalog.SharePackedALU, catalog.Semantic.Proofs)
		if bodies != nil {
			c.WriteString("    struct { uint16 A,X,Y; uint8 P,_flag_N,_flag_Z,_flag_C,_flag_V; } local;\n")
		}
	}
	slot := 0
	for index, op := range run.ops {
		c.WriteString("    {\n")
		for i, operand := range op.args {
			binding := plan.Bindings[slot]
			slot++
			value := fmt.Sprintf("%du", binding.Value)
			if binding.Parameter.Slot >= 0 {
				value = fmt.Sprintf("arg%d", binding.Parameter.Slot)
			}
			fmt.Fprintf(c, "        uint%d _operand%d = %s;\n", 8*operand.width, i, value)
		}
		body := op.body
		if bodies != nil && bodies[index] != "" {
			body = bodies[index]
		}
		fmt.Fprintf(c, "        %s\n    }\n", strings.ReplaceAll(body, "\n", "\n        "))
	}
	c.WriteString("}\n")
	return fn
}

func (catalog *CompactCatalog) promoteWholeRuns(h, c *strings.Builder, files map[string]string, names []string, runs map[string]compactRun, ids map[string]uint32, keys []string) []string {
	refs := make(map[string]int)
	calls := make(map[string]int)
	for _, src := range files {
		for _, name := range sequenceRef.FindAllString(src, -1) {
			refs[name]++
		}
		for _, m := range runSite.FindAllStringSubmatch(src, -1) {
			r, ok := catalog.runs[m[2]]
			block := m[1] != ""
			if ok && (r.pc != nil) == block && (m[3] != "") == block {
				calls[m[2]]++
			}
		}
	}
	input := make([]ir.RunCandidate, len(names))
	for i, name := range names {
		if catalog.WholeRuns == 0 || calls[name] == 0 || calls[name] != refs[name] {
			continue
		}
		r := catalog.runs[name]
		if linkedRun(r.ops) {
			continue
		}
		input[i] = runCandidate(r, calls[name], r.pc != nil && catalog.wholeLoops[*r.pc])
	}
	limit := catalog.WholeRuns
	if catalog.Placement != nil && catalog.Placement.NativeUnits > 0 {
		limit = len(input)
	}
	plans := ir.SelectWholeRuns(input, limit)
	if catalog.Semantic.Profit {
		keep := plans[:0]
		for _, plan := range plans {
			if plan.Cost(input).Worthwhile() {
				keep = append(keep, plan)
			}
		}
		plans = keep
	}
	if catalog.Placement != nil {
		if catalog.Placement.NativeUnits > 0 {
			hints := make([]ir.RunPriority, len(names))
			for i, name := range names {
				hints[i] = catalog.runPriority(runs[name], ids)
			}
			var stats ir.PlacementStats
			plans, stats = ir.PlaceWholeRuns(plans, input, hints, catalog.WholeRuns, catalog.Placement.NativeUnits)
			fmt.Fprintf(h, "#define SNESRECOMP_PLACEMENT_CANDIDATES %d\n#define SNESRECOMP_PLACEMENT_UNITS %d\n#define SNESRECOMP_PLACEMENT_STEPS %d\n#define SNESRECOMP_PLACEMENT_SECONDARY %d\n", stats.Candidates, stats.Units, stats.Steps, stats.Secondary)
		}
		catalog.allocateHandlers(h, names, keys, runs, ids, refs, plans)
	}
	if catalog.WholeRuns == 0 {
		return names
	}
	if catalog.WholeRunLocals || catalog.Semantic.Boundaries {
		h.WriteString("#define SNESRECOMP_COMPACT_WHOLE_RUN_LOCALS 1\n")
	}
	replacements := map[string]string{}
	for i, plan := range plans {
		first := names[plan.Runs[0]]
		// Pairing can join two records in the fallback stream. Retain that
		// identity for auditing, but emit each scoped body exactly once.
		var codes []uint32
		for _, op := range runs[first].ops {
			codes = append(codes, ids[op.key])
		}
		fn := catalog.writeWholeRun(h, c, i, plan, catalog.runs[first], codes)
		for _, n := range plan.Runs {
			values := input[n].Arguments()
			call := fn + "(cpu"
			for _, index := range plan.Parameters {
				call += fmt.Sprintf(", %du", values[index].Value)
			}
			replacements[names[n]] = call + ");"
		}
	}
	remaining := make([]string, 0, len(names))
	sites := 0
	for _, name := range names {
		if replacements[name] == "" {
			remaining = append(remaining, name)
		} else {
			sites += calls[name]
		}
	}
	fmt.Fprintf(h, "#define SNESRECOMP_COMPACT_WHOLE_RUNS %d\n#define SNESRECOMP_COMPACT_WHOLE_SITES %d\n", len(plans), sites)
	if sites == 0 {
		return names
	}
	for file, src := range files {
		files[file] = runSite.ReplaceAllStringFunc(src, func(s string) string {
			m := runSite.FindStringSubmatch(s)
			call := replacements[m[2]]
			if call == "" {
				return s
			}
			if m[1] == "" {
				return call
			}
			return "do { sr_compact_run_enter_block(cpu, " + m[3] + "); " + call + " } while (0);"
		})
	}
	return remaining
}
