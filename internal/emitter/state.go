package emitter

import (
	"github.com/DerrickGold/snesrecomp-go/internal/cfg"
	"github.com/DerrickGold/snesrecomp-go/internal/codegen"
	"github.com/DerrickGold/snesrecomp-go/internal/decoder"
	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// Inspect the original guest records, including PCs hidden by composition.
// Leave every dispatch, poll and hook boundary fully observable.
func pruneCPUState(c *codegen.CompactCatalog, order []decoder.DecodeKey, g *cfg.Graph, lowered map[decoder.DecodeKey][]instructionIR, shuttles map[decoder.DecodeKey]*returnWordShuttle, opt FunctionOptions) {
	f := lowerFlow(order, g, lowered, shuttles)
	blocked := stateBarriers(f, order, g, shuttles, opt)
	applyState(c, f, order, lowered, blocked)
}

func stateBarriers(f ir.RoutineFlow, order []decoder.DecodeKey, g *cfg.Graph, shuttles map[decoder.DecodeKey]*returnWordShuttle, opt FunctionOptions) []bool {
	blocked := make([]bool, len(order))
	for i, key := range order {
		b := g.Blocks[key]
		if shuttles[key] != nil || f.Blocks[i].Exit.Opaque {
			blocked[i] = true
			continue
		}
		for _, p := range b.Instructions {
			pc := uint16(p.Instruction.Address)
			if _, ok := opt.Decode.HLEEntryPCs[pc]; ok || opt.HLEDispatch[pc] != "" || opt.Decode.HLEDispatch[pc] != "" {
				blocked[i] = true
				break
			}
		}
		if taken := successor(b.Successors, 1); taken != nil && (memoryPollWait(b, *taken) != "" || apuUploadPoll(b, *taken) != "" || apuPortZeroPoll(b, *taken) != "" || apuPortComparePoll(b, *taken) != "") {
			blocked[i] = true
		}
	}
	return blocked
}

func applyState(c *codegen.CompactCatalog, f ir.RoutineFlow, order []decoder.DecodeKey, lowered map[decoder.DecodeKey][]instructionIR, blocked []bool) {
	for i, steps := range f.PruneState(blocked, c.Semantic.Profit) {
		if len(steps) == 0 {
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
				if c.Semantic.Profit && step.Changed && len(step.Ops) > 0 {
					key, cost := ir.StateTemplate(step.Ops)
					if key == "" || !c.UsePattern(key, cost, pc) {
						c.NoteSemantic("STATE_TEMPLATE_REJECT", pc)
						step.Changed = false
					}
				}
				if step.Changed {
					kind := "STATE_NATIVE"
					if c.PackBlock(key.PC) {
						kind = "STATE_PACKABLE"
					}
					c.NoteSemantic(kind, pc)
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
		if c.Semantic.Boundaries {
			out = joinStatePairs(c, out, c.PackBlock(key.PC))
		}
		lowered[key] = out
	}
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

// Run before packed/native selection. Keep decoder metadata and instruction
// boundaries intact for every surviving operation, including runtime calls.
func eliminateGraphState(c *codegen.CompactCatalog, order []decoder.DecodeKey, g *cfg.Graph, lowered map[decoder.DecodeKey][]instructionIR, shuttles map[decoder.DecodeKey]*returnWordShuttle, opt FunctionOptions) []ir.StateFacts {
	f := lowerFlow(order, g, lowered, shuttles)
	// A rejected template still reads its inputs. Make the selection here
	// so the next round can see only the rewrites that actually survived.
	var accept func(int, int, []ir.Op) bool
	if c.Semantic.Profit {
		accept = func(i, j int, ops []ir.Op) bool {
			key, cost := ir.StateTemplate(ops)
			return key != "" && c.UsePattern(key, cost, lowered[order[i]][j].decoded.Instruction.Address)
		}
	}
	edits, facts := f.EliminateState(stateBarriers(f, order, g, shuttles, opt), accept)
	for i, steps := range edits {
		if len(steps) == 0 {
			continue
		}
		key := order[i]
		code := lowered[key]
		out := code[:0]
		for j, ins := range code {
			if j < len(steps) && steps[j].Changed {
				step := steps[j]
				c.NoteSemantic("GRAPH_STATE", ins.decoded.Instruction.Address)
				if len(step.Ops) == 0 {
					continue
				}
				ins.ops = step.Ops
			}
			out = append(out, ins)
		}
		lowered[key] = out
	}
	return facts
}
