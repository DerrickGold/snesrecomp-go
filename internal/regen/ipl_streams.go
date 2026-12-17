package regen

import (
	"github.com/DerrickGold/snesrecomp-go/internal/decoder"
	"github.com/DerrickGold/snesrecomp-go/internal/ir"
	"github.com/DerrickGold/snesrecomp-go/internal/ir/regions"
)

func selectIPLStreams(g *regions.Graph) map[ir.HandlerKey]map[decoder.DecodeKey]regions.IPLStream {
	return selectDeviceStreams(g, (*regions.DeviceLoop).IPL)
}

func selectWordStreams(g *regions.Graph) map[ir.HandlerKey]map[decoder.DecodeKey]regions.WordStream {
	return selectDeviceStreams(g, func(d *regions.DeviceLoop, _ uint32) (regions.WordStream, bool) {
		return d.Word(g)
	})
}

// Never export a plan as a PC-only fact. Two callers can decode a shared
// tail with different widths, hooks, or saved status. A contradictory
// transaction at the same scoped edge invalidates the edge for all plans.
// Check every context, including those rejected by this protocol.
func selectDeviceStreams[T comparable](g *regions.Graph, prove func(*regions.DeviceLoop, uint32) (T, bool)) map[ir.HandlerKey]map[decoder.DecodeKey]T {
	out := make(map[ir.HandlerKey]map[decoder.DecodeKey]T)
	if g == nil || g.Algorithms == nil {
		return out
	}
	type scope struct {
		owner ir.HandlerKey
		poll  decoder.DecodeKey
	}
	blocked := map[scope]bool{}
	for _, cycle := range g.Algorithms.DeviceLoops {
		if cycle == nil || cycle.Poll < 0 || cycle.Poll >= len(g.Nodes) {
			return nil
		}
		n := &g.Nodes[cycle.Poll]
		if n.Owner < 0 || n.Owner >= len(g.Nodes) {
			return nil
		}
		owner := g.Nodes[n.Owner].Start
		key := decoder.DecodeKey{PC: n.Start.Address, M: n.Start.M, X: n.Start.X, PStack: n.PStack, PDepth: n.PDepth}
		site := scope{owner, key}
		plan, valid := prove(cycle, key.PC)
		if prev, ok := out[owner][key]; !valid || blocked[site] || (ok && prev != plan) {
			delete(out[owner], key)
			if len(out[owner]) == 0 {
				delete(out, owner)
			}
			blocked[site] = true
			continue
		}
		if out[owner] == nil {
			out[owner] = make(map[decoder.DecodeKey]T)
		}
		out[owner][key] = plan
	}
	return out
}
