package regen

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// NativeCachePlan is a pre-emission pass over the discovery graph. It only
// ranks optional hot PCs. Keep mandatory roots in the port's configuration.
func NativeCachePlan(reportPath, recordPath string, limits ir.CacheLimits) (ir.CachePlan, error) {
	var empty ir.CachePlan
	var records []ir.CacheRecord
	var report regionReport
	for _, input := range []struct {
		path string
		dst  any
	}{{reportPath, &report}, {recordPath, &records}} {
		data, err := os.ReadFile(input.path)
		if err != nil {
			return empty, err
		}
		if err := json.Unmarshal(data, input.dst); err != nil {
			return empty, fmt.Errorf("%s: %w", input.path, err)
		}
	}
	if report.Version != 1 || len(report.Routines) == 0 {
		return empty, fmt.Errorf("expected a v1 region report")
	}
	needed := map[uint32]bool{}
	for _, r := range records {
		if r.Candidate {
			needed[r.PC] = false
		}
	}
	graph := ir.CacheGraph{Calls: map[uint32][]uint32{}, Callers: map[uint32]int{}}
	seen := map[[2]uint32]bool{}
	for _, r := range report.Routines {
		inv := r.Inventory
		if inv == nil {
			continue
		}
		var unlocated []uint32
		for _, ref := range inv.References {
			if ref.Kind != "call" {
				continue
			}
			if ref.FromBlock == nil {
				// Earlier reports have only the call instruction PC. It need
				// not be the start of a block, so retain the old upper bound.
				unlocated = append(unlocated, ref.To)
			} else {
				idx := *ref.FromBlock
				if idx < 0 || idx >= len(inv.Blocks) {
					return empty, fmt.Errorf("invalid call block in routine %06X", r.PC)
				}
				pc := inv.Blocks[idx].PC
				// Packed neighbours of a candidate can call out of its loop too.
				graph.Calls[pc] = append(graph.Calls[pc], ref.To)
			}
			key := [2]uint32{ref.From, ref.To}
			if !seen[key] {
				graph.Callers[ref.To]++
				seen[key] = true
			}
		}
		for _, b := range inv.Blocks {
			if _, ok := needed[b.PC]; ok {
				needed[b.PC] = true
				graph.Calls[b.PC] = append(graph.Calls[b.PC], unlocated...)
			}
		}
		for _, loop := range inv.Loops {
			var pcs []uint32
			for _, idx := range loop.Blocks {
				if idx < 0 || idx >= len(inv.Blocks) {
					return empty, fmt.Errorf("invalid loop in routine %06X", r.PC)
				}
				pcs = append(pcs, inv.Blocks[idx].PC)
			}
			graph.Loops = append(graph.Loops, pcs)
		}
	}
	for _, r := range records {
		if r.Candidate && !needed[r.PC] {
			return empty, fmt.Errorf("candidate %06X absent from region graph", r.PC)
		}
	}
	return ir.PlanNativeCache(graph, records, limits)
}
