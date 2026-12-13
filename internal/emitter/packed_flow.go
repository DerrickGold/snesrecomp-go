package emitter

import (
	"fmt"

	"github.com/DerrickGold/snesrecomp-go/internal/codegen"
	"github.com/DerrickGold/snesrecomp-go/internal/decoder"
	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// Recheck actual control transfers after lowering. In particular, poll
// accelerators, guest wait hooks, return guards or synthetic dispatch edges
// must not disappear behind an apparently ordinary conditional branch.
func packLocalFlow(c *codegen.CompactCatalog, f ir.RoutineFlow, order []decoder.DecodeKey, lines map[decoder.DecodeKey][]string) []decoder.DecodeKey {
	return packFlowChecked(c, f, order, lines, nil, nil)
}

func packFlowChecked(c *codegen.CompactCatalog, f ir.RoutineFlow, order []decoder.DecodeKey, lines map[decoder.DecodeKey][]string, blocked []bool, skip []bool) []decoder.DecodeKey {
	if len(f.Blocks) != len(order) || blocked != nil && len(blocked) != len(order) {
		return order
	}
	labels := make(map[string]int, len(order))
	for i, k := range order {
		if _, ok := labels[label(k)]; ok {
			return order
		}
		labels[label(k)] = i
	}
	eligible := make([]bool, len(order))
	protected := make([]bool, len(order))
	copy(protected, blocked)
	payload := make([][]codegen.CompactRunOp, len(order))
	for i, k := range order {
		b := f.Blocks[i]
		body := lines[k]
		for _, line := range body {
			for _, m := range compactRegionGoto.FindAllStringSubmatch(line, -1) {
				dst, ok := labels[m[1]]
				if !ok {
					continue
				}
				known := false
				for _, a := range b.Exit.Edges {
					known = known || a.Target == dst
				}
				if !known {
					protected[dst] = true
				}
			}
		}
		if i+1 < len(order) && (len(body) == 0 || !compactRegionExit.MatchString("    "+body[len(body)-1])) {
			protected[i+1] = true
		}
		n, ok := f.PackedBody(i)
		if !ok || n == 0 || !c.PackBlock(b.PC) || blocked != nil && blocked[i] {
			continue
		}
		edges := b.Exit.Edges
		end := len(body) - len(edges)
		if end < 1 || !ordinaryDecisionOps(body[:end]) {
			continue
		}
		if !ordinaryTransfers(f, i, order, body) {
			continue
		}
		for _, ins := range b.Instructions[:n] {
			op, ok := c.BuildCompactRunOp(ins)
			if !ok {
				break
			}
			payload[i] = append(payload[i], op)
		}
		eligible[i] = len(payload[i]) == n
	}
	remove := map[decoder.DecodeKey]bool{}
	var paths []ir.PackedPath
	for _, path := range f.PackedPaths(eligible, protected) {
		call, ok := c.PackedGraphEntries(f, path, payload, skip)
		if !ok {
			continue
		}
		lines[order[path.Nodes[0]]] = []string{call, "goto " + label(order[path.Exit]) + "; /* packed local flow */"}
		if blocked != nil {
			paths = append(paths, path)
		}
		for _, i := range path.Nodes[1:] {
			if skip != nil && skip[i] {
				c.NoteSemantic("ENTRY_INTERIOR", order[i].PC)
			}
			remove[order[i]] = true
		}
	}
	if blocked != nil && c.Semantic.Chains {
		extendChains(c, f, order, lines, paths, protected, blocked, skip, remove)
	}
	if len(remove) == 0 {
		return order
	}
	kept := make([]decoder.DecodeKey, 0, len(order)-len(remove))
	for _, k := range order {
		if !remove[k] {
			kept = append(kept, k)
		}
	}
	return kept
}

func ordinaryTransfers(f ir.RoutineFlow, i int, order []decoder.DecodeKey, body []string) bool {
	n, ok := f.PackedBody(i)
	if !ok {
		return false
	}
	return exactTransferLines(f, i, order, body, n)
}

func exactTransferLines(f ir.RoutineFlow, i int, order []decoder.DecodeKey, body []string, n int) bool {
	b := f.Blocks[i]
	edges := b.Exit.Edges
	end := len(body) - len(edges)
	if end < 0 {
		return false
	}
	target := "goto " + label(order[edges[0].Target]) + ";"
	if len(edges) == 2 {
		br := b.Instructions[n][0].(ir.CondBranch)
		if body[end] != fmt.Sprintf("if (%s == %d) { goto %s; }", flagExpression(br.Flag), br.TakeIf, label(order[edges[1].Target])) {
			return false
		}
		target += " /* fall-through */"
	} else if edges[0].Kind == ir.FlowNext {
		target += " /* implicit fall-through */"
	}
	if body[len(body)-1] != target {
		return false
	}

	return true
}
