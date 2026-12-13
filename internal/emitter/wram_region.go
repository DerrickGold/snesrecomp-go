package emitter

import (
	"fmt"
	"strings"

	"github.com/DerrickGold/snesrecomp-go/internal/decoder"
	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// Admit the same regions for both experiments. The only difference is
// whether the scalar state survives a transfer to the region's root.
func planWRAMRegions(flow ir.RoutineFlow, order []decoder.DecodeKey, lines map[decoder.DecodeKey][]string, plans map[decoder.DecodeKey]decisionPlan, iterate bool) map[decoder.DecodeKey]decisionPlan {
	if len(order) != len(flow.Blocks) {
		return plans
	}
	return planCheckedRegions(flow, order, lines, plans, flow.WRAMRegions(), iterate)
}

func planCheckedRegions(flow ir.RoutineFlow, order []decoder.DecodeKey, lines map[decoder.DecodeKey][]string, plans map[decoder.DecodeKey]decisionPlan, regions []ir.WRAMRegion, iterate bool) map[decoder.DecodeKey]decisionPlan {
	if len(order) != len(flow.Blocks) {
		return plans
	}
next:
	for _, region := range regions {
		p := decisionPlan{commit: region.Commit, memory: region.Blocks, iterate: iterate && region.Cycle}
		p.score = region.Instructions + 3*len(region.Nodes) + region.Reads + region.Writes*2
		if region.Cycle {
			p.score += 100
		}
		for i, id := range region.Nodes {
			key := order[id]
			b := flow.Blocks[id]
			effect := region.Blocks[i]
			body := lines[key]
			n := len(body)
			if n == 0 {
				continue next
			}
			target := order[b.Exit.Edges[0].Target]
			targets := [2]decoder.DecodeKey{target, target}
			transfer := "goto " + label(target) + ";"
			switch effect.Terminal {
			case ir.FlowTaken:
				targets[1] = order[b.Exit.Edges[1].Target]
				branch := b.Instructions[effect.Body][0].(ir.CondBranch)
				if n < 2 || body[n-2] != fmt.Sprintf("if (%s == %d) { goto %s; }", flagExpression(branch.Flag), branch.TakeIf, label(targets[1])) {
					continue next
				}
				transfer += " /* fall-through */"
			case ir.FlowNext:
				transfer += " /* implicit fall-through */"
			case ir.FlowJump:
			default:
				continue next
			}
			if body[n-1] != transfer {
				continue next
			}
			n -= len(b.Exit.Edges)
			if n == 0 && effect.Body > 0 || !ordinaryDecisionOps(body[:n]) {
				continue next
			}
			p.steps = append(p.steps, decisionStep{key, b.Instructions, targets, strings.Join(emitBlockStatements(key, body), "\n") + "\n"})
		}
		if plans == nil {
			plans = make(map[decoder.DecodeKey]decisionPlan)
		}
		root := p.steps[0].key
		if p.score > plans[root].score {
			plans[root] = p
		}
	}
	return plans
}
