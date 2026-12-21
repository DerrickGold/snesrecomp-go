package emitter

import (
	"github.com/DerrickGold/snesrecomp-go/internal/codegen"
	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// Apply these after width/flag tuning and before the shared flow and both
// backends. Never coalesce through a block entry or return-word shuttle.
func optimizeSemanticBlock(c *codegen.CompactCatalog, code []instructionIR) []instructionIR {
	if c.Semantic.Rounds {
		code = convergeBlock(c, code)
		if c.Semantic.Library {
			code = shareSemanticPairs(c, code)
		}
		return code
	}
	if c.Semantic.SearchLogic {
		code = searchLogicBlock(c, code)
	}
	if c.Semantic.Fusion {
		code = fuseSemanticBlock(c, code)
	}
	if c.Semantic.Library {
		code = shareSemanticPairs(c, code)
	}
	if c.Semantic.Forward || c.Semantic.Proofs {
		code = forwardSemanticBlock(c, code, c.Semantic.Proofs)
	}
	return code
}

func fuseSemanticBlock(c semanticRecorder, code []instructionIR) []instructionIR {
	out := make([]instructionIR, 0, len(code))
	for _, cur := range code {
		// Reduce the new seam after each success. Every rewrite consumes two
		// instructions, so there is no convergence or pass-count heuristic.
		for len(out) > 0 && !dispatchBoundary(cur) && !dispatchBoundary(out[len(out)-1]) {
			prev := out[len(out)-1]
			ops, kind := ir.FuseSemantic(prev.ops, cur.ops)
			if kind == "" {
				break
			}
			c.NoteSemantic(kind, prev.decoded.Instruction.Address)
			prev.ops = ops
			cur = prev
			out = out[:len(out)-1]
		}
		out = append(out, cur)
	}
	return out
}

// The existing native operand helpers and packed handler dictionary now
// each see a single operation. They retain their usual sharing policies.
func shareSemanticPairs(c *codegen.CompactCatalog, code []instructionIR) []instructionIR {
	out := make([]instructionIR, 0, len(code))
	for i := 0; i < len(code); i++ {
		cur := code[i]
		if i+1 < len(code) && !dispatchBoundary(cur) && !dispatchBoundary(code[i+1]) {
			ops, key, cost := ir.SemanticPair(cur.ops, code[i+1].ops)
			pc := cur.decoded.Instruction.Address
			if key != "" && c.UsePattern(key, cost, pc) {
				c.NoteSemantic("PAIRED", pc)
				cur.ops = ops
				i++
			}
		}
		out = append(out, cur)
	}
	return out
}

func forwardSemanticBlock(c semanticRecorder, code []instructionIR, physical bool) []instructionIR {
	out := make([]instructionIR, 0, len(code))
	for len(code) > 0 {
		var span [][]ir.Op
		for _, i := range code {
			if len(span) == 5 || dispatchBoundary(i) {
				break
			}
			span = append(span, i.ops)
		}
		cur := code[0]
		var ops []ir.Op
		var n int
		if physical {
			ops, n = ir.ForwardPhysical(span)
		} else {
			ops, n = ir.ForwardWRAM(span, false)
		}
		if n == 0 {
			n = 1
		} else {
			cur.ops = ops
			c.NoteSemantic("FORWARD", cur.decoded.Instruction.Address)
		}
		out = append(out, cur)
		code = code[n:]
	}
	return out
}

func searchLogicBlock(c semanticRecorder, code []instructionIR) []instructionIR {
	out := make([]instructionIR, 0, len(code))
	for len(code) > 0 {
		var ops [ir.LogicLimit][]ir.Op
		n := 0
		for _, ins := range code {
			if n == len(ops) || dispatchBoundary(ins) {
				break
			}
			ops[n] = ins.ops
			n++
		}
		repl, take := ir.SearchLogic(ops[:n])
		if take == 0 {
			out = append(out, code[0])
			code = code[1:]
			continue
		}
		c.NoteSemantic("SEARCH_LOGIC", code[0].decoded.Instruction.Address)
		for i, newOps := range repl {
			ins := code[i]
			ins.ops = newOps
			out = append(out, ins)
		}
		code = code[take:]
	}
	return out
}
