package regen

import (
	"slices"

	"github.com/DerrickGold/snesrecomp-go/internal/decoder"
	"github.com/DerrickGold/snesrecomp-go/internal/graph"
)

// relocatedLoopPCs is a packing preference, never a reachability proof.
// Key the graph by complete decoder state so incompatible widths cannot
// create artificial cycles. Only explicit destination windows qualify.
// Native/packed selection is per PC, including its other entry widths.
func relocatedLoopPCs(g *decoder.Graph) []uint32 {
	ids := make(map[decoder.DecodeKey]int)
	var nodes []decoder.DecodeKey
	for _, k := range g.Order {
		if g.Code.Relocated(k.PC) {
			ids[k] = len(nodes)
			nodes = append(nodes, k)
		}
	}
	if len(nodes) == 0 {
		return nil
	}
	next := make([][]int, len(nodes))
	for i, k := range nodes {
		for _, edge := range g.Instructions[k].Successors {
			if j, ok := ids[edge]; ok {
				next[i] = append(next[i], j)
			}
		}
	}
	var pcs []uint32
	for _, part := range graph.Components(next) {
		if len(part) == 1 && !slices.Contains(next[part[0]], part[0]) {
			continue
		}
		for _, i := range part {
			pcs = append(pcs, nodes[i].PC)
		}
	}
	return pcs
}
