package emitter

import (
	"slices"

	"github.com/DerrickGold/snesrecomp-go/internal/cfg"
	"github.com/DerrickGold/snesrecomp-go/internal/decoder"
	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// RegionInventory retains analysis data from the lowered guest flow. The
// graph describes known guest paths and does not replace emitted dispatch.
type RegionInventory struct {
	Entry                    int              `json:"entry"`
	Blocks                   []RegionBlock    `json:"blocks"`
	Loops                    []ir.Loop        `json:"loops,omitempty"`
	References               []RegionTransfer `json:"references,omitempty"`
	ClosedRoutineFingerprint string           `json:"closed_routine_fingerprint,omitempty"`
	OpenSites                []RegionBoundary `json:"open_sites,omitempty"`
}

type RegionBlock struct {
	CopyLoop   *ir.CopyLoop   `json:"copy_loop,omitempty"`
	BlockMoves []ir.BlockMove `json:"block_moves,omitempty"`
	PC         uint32         `json:"pc"`
	M          uint8          `json:"m"`
	X          uint8          `json:"x"`
	Successors []int          `json:"successors,omitempty"`
	PStack     uint32         `json:"p_stack,omitempty"`
	PDepth     uint8          `json:"p_depth,omitempty"`
	Wait       *ir.Wait       `json:"wait,omitempty"`
}

type RegionTransfer struct {
	// From identifies the instruction. Retain its local block index as well:
	// one PC can have multiple width and saved-status contexts. Optional
	// fields distinguish zero from absent data in older reports.
	FromBlock *int   `json:"from_block,omitempty"`
	TargetM   *uint8 `json:"target_m,omitempty"`
	TargetX   *uint8 `json:"target_x,omitempty"`
	From      uint32 `json:"from"`
	To        uint32 `json:"to"`
	Kind      string `json:"kind"`
}

type RegionBoundary struct {
	PC   uint32 `json:"pc"`
	Kind string `json:"kind"`
}

func inventoryRegions(flow ir.RoutineFlow, order []decoder.DecodeKey, decoded *cfg.Graph, nativeEntry bool) *RegionInventory {
	inventory := &RegionInventory{Entry: flow.Entry, Blocks: make([]RegionBlock, len(flow.Blocks)), Loops: ir.FindLoops(flow)}
	if !nativeEntry {
		inventory.ClosedRoutineFingerprint = ir.ClosedRoutineFingerprint(flow)
	}
	for index, block := range flow.Blocks {
		key := order[index]
		record := RegionBlock{PC: block.PC, M: block.M, X: block.X, PStack: key.PStack, PDepth: key.PDepth}
		decodedBlock := decoded.Blocks[key]
		last := decodedBlock.Last().Instruction
		for _, edge := range block.Exit.Edges {
			if edge.Target >= 0 {
				record.Successors = append(record.Successors, edge.Target)
			} else if !slices.Contains(last.DispatchEntries, edge.PC) {
				inventory.References = append(inventory.References, RegionTransfer{
					From: last.Address, To: edge.PC, Kind: "external_successor",
					FromBlock: &index, TargetM: &edge.M, TargetX: &edge.X,
				})
			}
		}
		for _, item := range decodedBlock.Instructions {
			instruction := item.Instruction
			if instruction.DispatchOpen || instruction.NativeReturnTable != nil {
				inventory.OpenSites = append(inventory.OpenSites, RegionBoundary{instruction.Address, "open_dispatch"})
			}
			for _, target := range instruction.DispatchEntries {
				inventory.References = append(inventory.References, RegionTransfer{
					From: instruction.Address, To: target, Kind: "dispatch", FromBlock: &index,
				})
			}
		}
		if call := block.Exit.Call; call != nil && call.Target != nil && !call.Indirect {
			inventory.References = append(inventory.References, RegionTransfer{
				From: last.Address, To: *call.Target, Kind: "call",
				FromBlock: &index, TargetM: &call.EntryM, TargetX: &call.EntryX,
			})
		}
		if block.Exit.Opaque || (len(block.Exit.Edges) == 0 && block.Exit.Return == nil) {
			inventory.OpenSites = append(inventory.OpenSites, RegionBoundary{last.Address, "opaque_exit"})
		}
		if wait, ok := ir.ClassifyWait(flow, index); ok {
			record.Wait = &wait
		}
		if copyLoop, ok := ir.ClassifyCopyLoop(flow, index); ok {
			record.CopyLoop = &copyLoop
		}
		for _, instruction := range block.Instructions {
			for _, op := range instruction {
				if move, ok := op.(ir.BlockMove); ok {
					record.BlockMoves = append(record.BlockMoves, move)
				}
			}
		}
		inventory.Blocks[index] = record
	}
	return inventory
}
