package regen

import (
	"sort"

	"github.com/DerrickGold/snesrecomp-go/internal/decoder"
	"github.com/DerrickGold/snesrecomp-go/internal/emitter"
	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// Never create a variant, replace a hook or grant an indirect jump a closed
// domain. The planner only links exact public bodies surviving width pruning.
func (repo *repository) planThreaded(results map[byte][]*emitter.FunctionResult, jobs int) int {
	var graphs []*decoder.Graph
	returns := map[ir.HandlerKey]*ir.ThreadedReturn{}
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
			if r.IndexedReturn != nil && r.IndexedReturn.Key == key {
				returns[key] = r.IndexedReturn
			}
		}
	}
	var links []ir.HandlerLink
	jumps, calls := decoder.ScriptTransitions(repo.image, graphs, repo.allDataRegions, jobs)
	positions := make(map[ir.HandlerKey]map[uint16]bool)
	note := func(v decoder.Variant, x uint16) {
		key := ir.HandlerKey(v)
		if routines[key] == nil {
			return
		}
		if positions[key] == nil {
			positions[key] = map[uint16]bool{}
		}
		positions[key][x] = true
	}
	candidates := map[uint32]map[ir.HandlerKey]bool{}
	for l := range calls {
		note(l.Target, l.Next)
		k := ir.HandlerKey(l.Target)
		if returns[k] != nil {
			if candidates[l.Site.Address] == nil {
				candidates[l.Site.Address] = map[ir.HandlerKey]bool{}
			}
			candidates[l.Site.Address][k] = true
		}
	}
	repo.indexedReturns = map[uint32][]*ir.ThreadedReturn{}
	for pc, targets := range candidates {
		if len(targets) > 4 {
			continue
		}
		var list []*ir.ThreadedReturn
		for k := range targets {
			list = append(list, returns[k])
		}
		sort.Slice(list, func(i, j int) bool {
			a, b := list[i].Key, list[j].Key
			if a.Address != b.Address {
				return a.Address < b.Address
			}
			return 2*a.M+a.X < 2*b.M+b.X
		})
		repo.indexedReturns[pc] = list
	}
	for l := range jumps {
		note(l.Handler, l.Position)
		note(l.Target, l.Next)
		links = append(links, ir.HandlerLink{
			Handler: ir.HandlerKey(l.Handler), Site: ir.HandlerKey(l.Site), Target: ir.HandlerKey(l.Target),
			Position: l.Position, Next: l.Next})
	}
	repo.threadedPrefixes = map[ir.HandlerKey]bool{}
	for key, pos := range positions {
		if len(pos) >= 2 {
			repo.threadedPrefixes[key] = true
		}
	}
	repo.threadedPlans = ir.PlanThreadedRegions(routines, links)
	return len(links)
}
