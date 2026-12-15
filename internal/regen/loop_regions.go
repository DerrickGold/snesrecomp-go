package regen

import (
	"encoding/json"
	"fmt"

	"github.com/DerrickGold/snesrecomp-go/internal/emitter"
	"github.com/DerrickGold/snesrecomp-go/internal/ir/regions"
)

// Freeze one graph from the surviving guest variants before compact selection.
// A later emission pass may wrap, outline or pack any of these same blocks.
func (repo *repository) loopRegions(results map[byte][]*emitter.FunctionResult) (*regions.Graph, error) {
	if !repo.inventoryLoops {
		return nil, nil
	}
	var units []*regions.Unit
	for _, bank := range repo.banks {
		for _, r := range results[bank.ID] {
			if r != nil && r.LoopUnit != nil {
				units = append(units, r.LoopUnit)
				r.LoopUnit = nil
			}
		}
	}
	repo.inventoryLoops = false
	g, err := regions.Discover(units)
	if err != nil {
		return nil, fmt.Errorf("loop region graph: %w", err)
	}
	return g, nil
}

func writeLoopRegions(path, source string, g *regions.Graph) error {
	g.SemanticSourceSHA256 = source
	g.DescribePatterns()
	data, err := json.Marshal(g)
	if err != nil {
		return err
	}
	_, err = writeIfChanged(path, string(data)+"\n")
	return err
}
