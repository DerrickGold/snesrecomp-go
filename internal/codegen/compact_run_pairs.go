package codegen

import "sort"

// combinePackedRunPairs shares recurring adjacent instruction shapes across
// records, without changing the order of operand reads or effects within a run.
func combinePackedRunPairs(names []string, runs map[string]compactRun) map[string]compactRun {
	const minPairOccurrences = 16
	const maxPairHandlers = 48

	type pair [2]string
	counts := make(map[pair]int)
	for _, name := range names {
		ops := runs[name].ops
		if linkedRun(ops) {
			continue
		}
		for i := 1; i < len(ops); i++ {
			counts[pair{ops[i-1].key, ops[i].key}]++
		}
	}
	candidates := make([]pair, 0, len(counts))
	for p, count := range counts {
		if count >= minPairOccurrences {
			candidates = append(candidates, p)
		}
	}
	sort.Slice(candidates, func(i, j int) bool {
		a, b := candidates[i], candidates[j]
		if counts[a] != counts[b] {
			return counts[a] > counts[b]
		}
		if a[0] != b[0] {
			return a[0] < b[0]
		}
		return a[1] < b[1]
	})
	keys := make(map[pair]string)
	for _, p := range candidates[:min(maxPairHandlers, len(candidates))] {
		keys[p] = compactSymbol("run_pair", p[0]+" "+p[1])
	}
	combined := make(map[string]compactRun, len(names))
	for _, name := range names {
		run := runs[name]
		if linkedRun(run.ops) {
			combined[name] = run
			continue
		}
		ops := make([]CompactRunOp, 0, len(run.ops))
		for i := 0; i < len(run.ops); i++ {
			first := run.ops[i]
			if i+1 < len(run.ops) {
				second := run.ops[i+1]
				if key := keys[pair{first.key, second.key}]; key != "" {
					args := make([]compactRunArg, 0, len(first.args)+len(second.args))
					args = append(args, first.args...)
					args = append(args, second.args...)
					ops = append(ops, CompactRunOp{key: key, args: args, pair: &[2]CompactRunOp{first, second}})
					i++
					continue
				}
			}
			ops = append(ops, first)
		}
		combined[name] = compactRun{ops: ops, pc: run.pc}
	}
	return combined
}
