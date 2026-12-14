package regen

import (
	"github.com/DerrickGold/snesrecomp-go/internal/decoder"
	"github.com/DerrickGold/snesrecomp-go/internal/emitter"
	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// Never create a variant, replace a hook or grant an indirect jump a closed
// domain. The planner only links exact public bodies surviving width pruning.
func (repo *repository) planThreaded(results map[byte][]*emitter.FunctionResult, jobs int) int {
	var graphs []*decoder.Graph
	routines := make(map[ir.HandlerKey]*ir.ThreadedRoutine)
	for _, bank := range repo.banks {
		for i, r := range results[bank.ID] {
			if r == nil || r.Graph == nil {
				continue
			}
			graphs = append(graphs, r.Graph)
			if r.ThreadedRoutine == nil {
				continue
			}
			e := bank.Config.Entries[i]
			if len(entryHLEObligations(bank.Config, e.Start)) != 0 {
				continue
			}
			key := ir.HandlerKey(entryVariant(bank.ID, e))
			routines[key] = r.ThreadedRoutine
		}
	}
	var links []ir.HandlerLink
	for l := range decoder.ScriptLinks(repo.image, graphs, repo.allDataRegions, jobs) {
		links = append(links, ir.HandlerLink{
			Handler: ir.HandlerKey(l.Handler), Site: ir.HandlerKey(l.Site), Target: ir.HandlerKey(l.Target),
			Position: l.Position, Next: l.Next})
	}
	repo.threadedPlans = ir.PlanThreadedRegions(routines, links)
	return len(links)
}
