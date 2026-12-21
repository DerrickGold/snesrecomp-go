package emitter

import (
	"github.com/DerrickGold/snesrecomp-go/internal/cfg"
	"github.com/DerrickGold/snesrecomp-go/internal/codegen"
	"github.com/DerrickGold/snesrecomp-go/internal/decoder"
	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

func containsHook(b *cfg.Block, opt FunctionOptions) bool {
	for _, p := range b.Instructions {
		pc := uint16(p.Instruction.Address)
		if _, ok := opt.Decode.HLEEntryPCs[pc]; ok || opt.HLEDispatch[pc] != "" || opt.Decode.HLEDispatch[pc] != "" {
			return true
		}
	}
	return false
}

func statePoll(g *cfg.Graph, b *cfg.Block, taken decoder.DecodeKey) bool {
	return memoryPollWait(g, b, taken) != "" || apuUploadPoll(b, taken) != "" || apuPortZeroPoll(b, taken) != "" || apuPortComparePoll(b, taken) != "" ||
		accumulatorWait(b, taken)
}

// Inspect the original guest records, including PCs hidden by composition.
// Leave every dispatch, poll and hook boundary fully observable.
func stateBarriers(f ir.RoutineFlow, order []decoder.DecodeKey, g *cfg.Graph, shuttles map[decoder.DecodeKey]*returnWordShuttle, opt FunctionOptions) []bool {
	blocked := make([]bool, len(order))
	for i, key := range order {
		b := g.Blocks[key]
		if shuttles[key] != nil || f.Blocks[i].Exit.Opaque {
			blocked[i] = true
			continue
		}
		if containsHook(b, opt) {
			blocked[i] = true
			continue
		}
		if taken := successor(b.Successors, 1); taken != nil && statePoll(g, b, *taken) {
			blocked[i] = true
		}
	}
	return blocked
}

// A full region must not bypass a hook. Scalar liveness can nevertheless
// remove private writes on the guest side of an exact call boundary.
// Do this only for the original entry after its predicate has declined,
// or a final dispatch which is itself a full observer in the IR.
func localHookState(blocked []bool, f ir.RoutineFlow, order []decoder.DecodeKey, g *cfg.Graph, shuttles map[decoder.DecodeKey]*returnWordShuttle, opt FunctionOptions) {
	for i, key := range order {
		if !blocked[i] || shuttles[key] != nil {
			continue
		}
		b := g.Blocks[key]
		if len(b.Instructions) == 0 || !containsHook(b, opt) {
			continue
		}
		if taken := successor(b.Successors, 1); taken != nil && statePoll(g, b, *taken) {
			continue
		}
		allow := false
		for j, p := range b.Instructions {
			pc := uint16(p.Instruction.Address)
			_, entry := opt.Decode.HLEEntryPCs[pc]
			dispatch := opt.HLEDispatch[pc] != "" || opt.Decode.HLEDispatch[pc] != ""
			if !entry && !dispatch {
				continue
			}
			// Re-entry and a second interception require independent proofs.
			if allow || entry == dispatch {
				allow = false
				break
			}
			if entry {
				allow = key == g.Entry && j == 0 && len(b.Predecessors) == 0 &&
					opt.HLEFunctionIf.Function != "" && !f.Blocks[i].Exit.Opaque
			} else {
				code := f.Blocks[i].Instructions
				if j == len(b.Instructions)-1 && f.Blocks[i].Exit.Opaque &&
					len(code) > 0 && len(code[len(code)-1]) == 1 {
					_, allow = code[len(code)-1][0].(ir.IndirectGoto)
				}
			}
			if !allow {
				break
			}
		}
		if allow {
			blocked[i] = false
		}
	}
}

// Keep instruction slots and block exits intact through the last liveness
// round. Compacting an erased fallthrough early turns it into an opaque
// empty block for PackedBody and hides dead producers from its predecessors.
func applyState(c *codegen.CompactCatalog, f ir.RoutineFlow, order []decoder.DecodeKey, lowered map[decoder.DecodeKey][]instructionIR, blocked []bool, graph bool) []ir.StateFacts {
	var accept func(int, int, []ir.Op) bool
	if c.Semantic.Profit {
		accept = func(i, j int, ops []ir.Op) bool {
			key, cost := ir.StateTemplate(ops)
			pc := lowered[order[i]][j].decoded.Instruction.Address
			if key != "" && c.UsePattern(key, cost, pc) {
				return true
			}
			c.NoteSemantic("STATE_TEMPLATE_REJECT", pc)
			return false
		}
	}
	var edits [][]ir.StateRewrite
	var facts []ir.StateFacts
	if graph {
		edits, facts = f.OptimizeState(blocked, c.Semantic.Profit, accept)
	} else {
		edits = f.PruneStateOnce(blocked, c.Semantic.Profit, accept)
	}
	for i, steps := range edits {
		if blocked[i] || (len(steps) == 0 && !c.Semantic.Boundaries) {
			continue
		}
		key := order[i]
		block := lowered[key]
		out := block[:0]
		for j, ins := range block {
			if j < len(steps) {
				step := steps[j]
				pc := ins.decoded.Instruction.Address
				if step.Rejected {
					c.NoteSemantic("STATE_REJECT", pc)
				}
				if step.Changed {
					if c.Semantic.Live && step.First {
						kind := "STATE_NATIVE"
						if c.PackBlock(key.PC) {
							kind = "STATE_PACKABLE"
						}
						c.NoteSemantic(kind, pc)
					}
					if graph && (!c.Semantic.Live || step.Cascade) {
						c.NoteSemantic("GRAPH_STATE", pc)
					}
					if step.Cross {
						c.NoteSemantic("STATE_CROSS", pc)
					}
					if len(step.Ops) == 0 {
						c.NoteSemantic("STATE_ERASE", pc)
						continue
					}
					ins.ops = step.Ops
				}
			}
			out = append(out, ins)
		}
		// State pairing is a lowering choice. Do not feed fused records
		// back into the liveness proof or let them hide observer boundaries.
		if c.Semantic.Boundaries {
			out = joinStatePairs(c, out, c.PackBlock(key.PC))
		}
		lowered[key] = out
	}
	return facts
}

// Keep the original ownership and block entry metadata. Pair selection
// comes from the ROM-wide template inventory, never from recorded calls.
func joinStatePairs(c *codegen.CompactCatalog, block []instructionIR, packed bool) []instructionIR {
	out := block[:0]
	for i := 0; i < len(block); i++ {
		cur := block[i]
		if i+1 < len(block) && !dispatchBoundary(cur) && !dispatchBoundary(block[i+1]) {
			ops, key, cost := ir.StatePair(cur.ops, block[i+1].ops)
			pc := cur.decoded.Instruction.Address
			if key != "" && c.UsePattern(key, cost, pc) {
				kind := "STATE_PAIR_NATIVE"
				if packed {
					kind = "STATE_PAIR_PACKABLE"
				}
				c.NoteSemantic(kind, pc)
				cur.ops = ops
				i++
			}
		}
		out = append(out, cur)
	}
	return out
}

func operationCount(lowered map[decoder.DecodeKey][]instructionIR) int {
	total := 0
	for _, block := range lowered {
		for _, ins := range block {
			total += len(ins.ops)
		}
	}
	return total
}
