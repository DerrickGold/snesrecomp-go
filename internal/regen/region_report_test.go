package regen

import (
	"slices"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/emitter"
)

func TestRegionReportAppliesConditionsOnlyToNamedGroup(t *testing.T) {
	routines := []regionRoutine{
		{PC: 0x008000, Inventory: &emitter.RegionInventory{References: []emitter.RegionTransfer{
			{From: 0x008005, To: 0x008100, Kind: "dispatch"},
			{From: 0x008005, To: 0x008200, Kind: "dispatch"},
			{From: 0x008008, To: 0x808300, Kind: "call"},
			{From: 0x008009, To: 0x008400, Kind: "call"},
		}}},
		{PC: 0x008100, Boundary: "conditional_native_entry"},
		{PC: 0x008200, Inventory: &emitter.RegionInventory{References: []emitter.RegionTransfer{
			{From: 0x008204, To: 0x008000, Kind: "call"},
		}}},
		{PC: 0x008300},
	}
	report := buildRegionReport(routines, nil, []RegionRoot{
		{Group: "all", PC: 0x008000},
		{Group: "one", PC: 0x008000},
		{Group: "one", PC: 0x008500},
	}, []RegionDispatch{
		{Group: "one", Site: 0x008005, Target: 0x008100},
		{Group: "one", Site: 0x008010, Target: 0x008200},
	}, func(pc uint32) uint32 { return pc &^ 0x800000 })
	if len(report.Groups) != 2 || len(report.Groups[0].KnownEntries) != 4 {
		t.Fatalf("unconditional group lost an edge: %+v", report.Groups)
	}
	one := report.Groups[1]
	if len(one.KnownEntries) != 3 || one.KnownEntries[2] != 0x008300 ||
		len(one.MissingRoots) != 1 || len(one.UnusedDispatch) != 1 || one.ExcludedEdges != 1 || one.OpenTransfers != 2 {
		t.Fatalf("conditional group lost a call or hid a boundary: %+v", one)
	}
	if len(report.CyclicEntries) != 1 || len(report.CyclicEntries[0]) != 2 {
		t.Fatalf("expected a two-routine cycle: %v", report.CyclicEntries)
	}
}

func TestRegionPlacementKeepsSharedCyclesAndRecordsPageEntrances(t *testing.T) {
	routine := func(pc uint32, targets ...uint32) regionRoutine {
		inventory := &emitter.RegionInventory{Blocks: []emitter.RegionBlock{{PC: pc}}}
		for _, target := range targets {
			inventory.References = append(inventory.References, emitter.RegionTransfer{From: pc, To: target, Kind: "dispatch"})
		}
		return regionRoutine{PC: pc, Inventory: inventory}
	}
	routines := []regionRoutine{
		routine(1, 2, 3), routine(2, 1), routine(3, 4, 6), routine(4, 5),
		routine(5), routine(6), routine(7, 4), routine(8),
	}
	owner := uint32(5)
	routines = append(routines, regionRoutine{PC: 9, OwnerPC: &owner})
	routines[3].Inventory.OpenSites = []emitter.RegionBoundary{{PC: 4, Kind: "open_dispatch"}}
	report := buildRegionReport(routines, []RegionRoot{{Group: "irq", PC: 8}},
		[]RegionRoot{{Group: "a", PC: 1}, {Group: "b", PC: 6}, {Group: "b", PC: 9}},
		[]RegionDispatch{{Group: "a", Site: 1, Target: 3}}, func(pc uint32) uint32 { return pc })
	hints := report.Placement
	if !slices.Equal(hints.Shared, []uint32{1, 2, 5, 6, 8}) || !slices.Equal(hints.Unassigned, []uint32{7}) {
		t.Fatalf("unexpected shared or unassigned entries: %+v", hints)
	}
	a := hints.Groups[0]
	if !slices.Equal(a.Entries, []uint32{3, 4}) ||
		!slices.Equal(a.Inbound, []uint32{3, 4}) || !slices.Equal(a.Outbound, []uint32{5, 6}) ||
		a.Variants != 2 || a.VariantBlocks != 2 || a.OpenTransfers != 1 {
		t.Fatalf("unexpected exclusive group or edges: %+v", a)
	}
	b := hints.Groups[1]
	if !slices.Equal(b.Entries, []uint32{9}) || !slices.Equal(b.Outbound, []uint32{5}) {
		t.Fatalf("continuation lost the shared owner: %+v", b)
	}
}

func TestRegionSelectorsUseDistinctDecodedTargets(t *testing.T) {
	routines := []regionRoutine{{PC: 0x808000, Inventory: &emitter.RegionInventory{
		References: []emitter.RegionTransfer{
			{From: 0x808005, To: 0x808100, Kind: "dispatch"},
			{From: 0x808005, To: 0x008100, Kind: "dispatch"},
			{From: 0x808005, To: 0x808200, Kind: "dispatch"},
			{From: 0x808005, To: 0x808300, Kind: "call"},
		},
		OpenSites: []emitter.RegionBoundary{{PC: 0x808005, Kind: "open_dispatch"}},
	}}}
	reports, roots := regionSelectorRoots(routines, []uint32{0x008005, 0x808006},
		func(pc uint32) uint32 { return pc | 0x800000 })
	if len(reports) != 2 || !reports[0].Open || !slices.Equal(reports[0].Targets, []uint32{0x808100, 0x808200}) ||
		reports[1].Open || len(reports[1].Targets) != 0 {
		t.Fatalf("unexpected selector inventory: %+v", reports)
	}
	want := []RegionRoot{{Group: "dispatch-808005-to-808100", PC: 0x808100}, {Group: "dispatch-808005-to-808200", PC: 0x808200}}
	if !slices.Equal(roots, want) {
		t.Fatalf("unexpected selector groups: %+v", roots)
	}
}
