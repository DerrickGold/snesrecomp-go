package regen

// These hints describe affinity in the known graph. Unassigned entries and
// open transfers remain live. A loader must keep a route for every target.
type regionPlacement struct {
	Groups     []regionPlacementGroup `json:"groups"`
	Shared     []uint32               `json:"shared_or_pinned_entries,omitempty"`
	Unassigned []uint32               `json:"unassigned_entries,omitempty"`
}

type regionPlacementGroup struct {
	Name          string   `json:"name"`
	Entries       []uint32 `json:"entries"`
	Inbound       []uint32 `json:"known_entry_points"`
	Outbound      []uint32 `json:"known_external_targets,omitempty"`
	Variants      int      `json:"lowered_variants"`
	VariantBlocks int      `json:"variant_blocks"`
	OpenTransfers int      `json:"open_transfers"`
}

func suggestRegionPlacement(report regionReport, addresses []uint32, ids map[uint32]int, successors, components [][]int, open []int, members map[uint32][]string, canonicalPC func(uint32) uint32) *regionPlacement {
	hints := &regionPlacement{}
	groupIDs := make(map[string]int, len(report.Groups))
	for _, group := range report.Groups {
		groupIDs[group.Name] = len(hints.Groups)
		hints.Groups = append(hints.Groups, regionPlacementGroup{Name: group.Name, Entries: []uint32{}, Inbound: []uint32{}})
	}
	const (
		unassigned = -1
		shared     = -2
	)
	owners := make([]int, len(addresses))
	for id, pc := range addresses {
		switch len(members[pc]) {
		case 0:
			owners[id] = unassigned
		case 1:
			owners[id] = groupIDs[members[pc][0]]
		default:
			owners[id] = shared
		}
	}
	lookup := func(pc uint32) (int, bool) {
		if id, ok := ids[pc]; ok {
			return id, true
		}
		id, ok := ids[canonicalPC(pc)]
		return id, ok
	}
	for _, vector := range report.VectorRoots {
		if id, ok := lookup(vector.PC); ok {
			owners[id] = shared
		}
	}
	// A cycle that crosses ownership can re-enter routines that would
	// otherwise be evicted while one of their callers is still executing.
	// Keep the entire component out of the exclusive candidates.
	for _, component := range components {
		owner := owners[component[0]]
		for _, id := range component[1:] {
			if owners[id] != owner {
				owner = shared
				break
			}
		}
		for _, id := range component {
			owners[id] = owner
		}
	}
	inbound := make([]map[uint32]bool, len(hints.Groups))
	outbound := make([]map[uint32]bool, len(hints.Groups))
	for index, group := range report.Groups {
		inbound[index], outbound[index] = make(map[uint32]bool), make(map[uint32]bool)
		for _, root := range group.Roots {
			if id, ok := lookup(root); ok && owners[id] == index {
				inbound[index][addresses[id]] = true
			}
		}
	}
	for id, pc := range addresses {
		owner := owners[id]
		switch owner {
		case shared:
			hints.Shared = append(hints.Shared, pc)
		case unassigned:
			hints.Unassigned = append(hints.Unassigned, pc)
		default:
			group := &hints.Groups[owner]
			group.Entries = append(group.Entries, pc)
			group.OpenTransfers += open[id]
		}
		for _, target := range successors[id] {
			other := owners[target]
			if owner == other {
				continue
			}
			if owner >= 0 {
				outbound[owner][addresses[target]] = true
			}
			if other >= 0 {
				inbound[other][addresses[target]] = true
			}
		}
	}
	for _, routine := range report.Routines {
		if owner := owners[ids[routine.PC]]; owner >= 0 && routine.Inventory != nil {
			group := &hints.Groups[owner]
			group.Variants++
			group.VariantBlocks += len(routine.Inventory.Blocks)
		}
	}
	for index := range hints.Groups {
		hints.Groups[index].Inbound = sortedPCs(inbound[index])
		hints.Groups[index].Outbound = sortedPCs(outbound[index])
	}
	return hints
}
