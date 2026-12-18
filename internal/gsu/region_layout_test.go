package gsu

import "testing"

func TestLocalTransferPlacement(t *testing.T) {
	// One voted link still cannot connect two disjoint ranges.
	slots := map[uint32]bool{1: true, 3: true}
	links := []layoutEdge{{chunkEdge{1, 3}, true}}
	if _, _, cuts := mergeRegions(slots, links, true); cuts != 1 {
		t.Fatal("one link became two during placement")
	}
	// Eight chunks fit. Prefer keeping the relative branch over the
	// absolute transfer when they compete for that last chunk.
	slots = make(map[uint32]bool)
	links = nil
	for i := uint32(1); i <= 9; i++ {
		slots[i] = true
		if i > 1 {
			links = append(links, layoutEdge{chunkEdge{i - 1, i}, i > 2})
		}
	}
	for range 8 {
		_, owners, cuts := mergeRegions(slots, links, true)
		if cuts != 1 || owners[1] == owners[2] || owners[2] != owners[9] {
			t.Fatalf("expected short transfers together, got %v and %d cuts", owners, cuts)
		}
	}
}
