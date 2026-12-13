package codegen

import "github.com/DerrickGold/snesrecomp-go/internal/ir"

// Freeze each bottom-up round before publishing it. Recursive components
// have no complete starting proof and retain their original call paths.
func ComposeNested(summaries map[Variant]*ir.LeafSummary, flows map[Variant]*ir.RoutineFlow) map[Variant]ir.NestedFailure {
	for len(flows) > 0 {
		next := map[Variant]*ir.LeafSummary{}
		failures := map[Variant]ir.NestedFailure{}
		for v, f := range flows {
			s, reason := f.AnalyzeNested(func(pc uint32, m, x uint8) *ir.LeafSummary { return summaries[Variant{pc, m, x}] })
			if s != nil {
				next[v] = s
			} else {
				failures[v] = reason
			}
		}
		if len(next) == 0 {
			return failures
		}
		for v, s := range next {
			summaries[v] = s
			delete(flows, v)
		}
	}
	return nil
}

// NestedCensus follows failed calls to the first actual obstacle. Count
// callers and distinct endpoints separately so a popular callee cannot
// look like hundreds of unrelated missing capabilities.
func NestedCensus(failed map[Variant]ir.NestedFailure, obstacles map[Variant]string) (direct, terminal, unique map[string]int) {
	direct = map[string]int{}
	terminal = map[string]int{}
	unique = map[string]int{}
	ends := map[Variant]bool{}
	for start, why := range failed {
		direct[why.Reason]++
		current := start
		visited := map[Variant]bool{}
		reason := ""
		for {
			if visited[current] {
				reason = "call-cycle"
				break
			}
			visited[current] = true
			entry, ok := failed[current]
			if !ok {
				reason = obstacles[current]
				if reason == "" {
					reason = "no-exact-variant"
				}
				break
			}
			if entry.Child == nil {
				reason = entry.Reason
				if reason == "parent-graph" && obstacles[current] != "" {
					reason = "parent-" + obstacles[current]
				}
				break
			}
			op := entry.Child
			current = Variant{*op.Target, op.EntryM, op.EntryX}
		}
		terminal[reason]++
		if !ends[current] {
			ends[current] = true
			unique[reason]++
		}
	}
	return
}
