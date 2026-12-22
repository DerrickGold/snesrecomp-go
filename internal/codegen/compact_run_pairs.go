package codegen

import (
	"github.com/DerrickGold/snesrecomp-go/internal/ir"
	pricing "github.com/DerrickGold/snesrecomp-go/internal/ir/cost"
	"sort"
)

type handlerPair [2]string

// combinePackedRunPairs shares recurring adjacent instruction shapes across
// records, without changing the order of operand reads or effects within a run.
func combinePackedRunPairs(names []string, runs map[string]compactRun) map[string]compactRun {
	const minPairOccurrences = 16
	const maxPairHandlers = 48

	counts := make(map[handlerPair]int)
	for _, name := range names {
		ops := runs[name].ops
		if linkedRun(ops) {
			continue
		}
		for i := 1; i < len(ops); i++ {
			counts[handlerPair{ops[i-1].key, ops[i].key}]++
		}
	}
	candidates := make([]handlerPair, 0, len(counts))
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
	keys := make(map[handlerPair]string)
	for _, p := range candidates[:min(maxPairHandlers, len(candidates))] {
		keys[p] = compactSymbol("run_pair", p[0]+" "+p[1])
	}
	return applyRunPairs(names, runs, keys)
}

func applyRunPairs(names []string, runs map[string]compactRun, keys map[handlerPair]string) map[string]compactRun {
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
				if key := keys[handlerPair{first.key, second.key}]; key != "" {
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

// A combined handler saves one dispatch ID per occurrence. Its original
// handlers may still be live. Charge the full new body and argument reads,
// and count disjoint uses again after resolving overlaps. This is a size
// estimate. Handler IDs and operand widths are assigned after selection.
func compactSemanticPairs(names []string, runs map[string]compactRun) (map[string]compactRun, int) {
	const maxHandlers = 12
	type candidate struct {
		pair               handlerPair
		count, cost, score int
	}
	byKey := map[handlerPair]*candidate{}
	for _, name := range names {
		ops := runs[name].ops
		if linkedRun(ops) {
			continue
		}
		for i := 1; i < len(ops); i++ {
			a, b := ops[i-1], ops[i]
			if a.enters != 0 || b.enters != 0 || a.pair != nil || b.pair != nil || a.addressMode != 0 || b.addressMode != 0 || len(a.typed) == 0 || len(b.typed) == 0 {
				continue
			}
			key := handlerPair{a.key, b.key}
			p := byKey[key]
			if p == nil {
				p = &candidate{pair: key}
				byKey[key] = p
			}
			p.count++
		}
	}
	// Validate only recurring pairs. Price conservatively across all
	// representatives. Keys refer to lowered templates, never to PC samples.
	for _, name := range names {
		ops := runs[name].ops
		if linkedRun(ops) {
			continue
		}
		for i := 1; i < len(ops); i++ {
			a, b := ops[i-1], ops[i]
			p := byKey[handlerPair{a.key, b.key}]
			if p == nil || p.count < 32 || p.cost < 0 {
				continue
			}
			t, weight, ok := ir.CompactSequence([][]ir.Op{a.typed, b.typed})
			if !ok || a.enters != 0 || b.enters != 0 || a.pair != nil || b.pair != nil || a.addressMode != 0 || b.addressMode != 0 {
				p.cost = -1
				continue
			}
			p.cost = max(p.cost, 16+4*(weight+len(t.Ops))+8*(len(a.args)+len(b.args)))
		}
	}
	var ranked []*candidate
	for _, p := range byKey {
		p.score = pricing.Shared(p.count, 1, 0, p.cost)
		if p.cost > 0 && p.score > 0 {
			ranked = append(ranked, p)
		}
	}
	sort.Slice(ranked, func(i, j int) bool {
		a, b := ranked[i], ranked[j]
		if a.score != b.score {
			return a.score > b.score
		}
		if a.pair[0] != b.pair[0] {
			return a.pair[0] < b.pair[0]
		}
		return a.pair[1] < b.pair[1]
	})
	chosen := map[handlerPair]string{}
	for _, p := range ranked[:min(len(ranked), maxHandlers)] {
		chosen[p.pair] = compactSymbol("run_pair", p.pair[0]+" "+p.pair[1])
	}
	for len(chosen) > 0 {
		used := map[handlerPair]int{}
		for _, name := range names {
			ops := runs[name].ops
			if linkedRun(ops) {
				continue
			}
			for i := 1; i < len(ops); i++ {
				k := handlerPair{ops[i-1].key, ops[i].key}
				if chosen[k] != "" {
					used[k]++
					i++
				}
			}
		}
		total := 0
		before := len(chosen)
		for k := range chosen {
			if pricing.Shared(used[k], 1, 0, byKey[k].cost) <= 0 {
				delete(chosen, k)
			} else {
				total += used[k]
			}
		}
		if len(chosen) == before {
			return applyRunPairs(names, runs, chosen), total
		}
	}
	return runs, 0
}
