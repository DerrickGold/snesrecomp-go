package emitter

import "github.com/DerrickGold/snesrecomp-go/internal/codegen"

// Trial rewrites have no effects on the emission counters, pattern census,
// or graph. SSA, operand windows and effects are rebuilt by each pass.
// CFG/liveness run only on the winning block. Never re-run selection or C
// emission in this loop.
type semanticRecorder interface{ NoteSemantic(string, uint32) }
type semanticEvent struct {
	kind string
	pc   uint32
}
type semanticTrial []semanticEvent

func (t *semanticTrial) NoteSemantic(kind string, pc uint32) {
	*t = append(*t, semanticEvent{kind, pc})
}

const maxSemanticRounds = 4

func irSize(code []instructionIR) int {
	n := 0
	for _, i := range code {
		n += len(i.ops)
	}
	return n
}

// Bound compile work by two orders and four rounds over a shrinking block.
// Forwarding can expose new fusion opportunities but may also obscure a
// mask or flags. Keep the original for both schedules and break ties in
// favor of search first. A round must remove at least one IR operation.
func convergeBlock(c *codegen.CompactCatalog, original []instructionIR) []instructionIR {
	if len(original) < 2 {
		return original
	}
	best, size := original, irSize(original)
	var events semanticTrial
	var rounds int
	for _, reverse := range []bool{false, true} {
		code, cost := original, irSize(original)
		var trial semanticTrial
		for round := 1; round <= maxSemanticRounds && len(code) > 1; round++ {
			next := code
			if !reverse && c.Semantic.SearchLogic {
				next = searchLogicBlock(&trial, next)
			}
			if reverse && (c.Semantic.Forward || c.Semantic.Proofs) {
				next = forwardSemanticBlock(&trial, next, c.Semantic.Proofs)
			}
			if c.Semantic.Fusion {
				next = fuseSemanticBlock(&trial, next)
			}
			if reverse && c.Semantic.SearchLogic {
				next = searchLogicBlock(&trial, next)
			}
			if !reverse && (c.Semantic.Forward || c.Semantic.Proofs) {
				next = forwardSemanticBlock(&trial, next, c.Semantic.Proofs)
			}
			n := irSize(next)
			if n >= cost {
				break
			}
			code, cost = next, n
			if n < size || n == size && len(next) < len(best) {
				best, size, events, rounds = next, n, trial, round
			}
		}
	}
	for _, e := range events {
		c.NoteSemantic(e.kind, e.pc)
	}
	if len(events) > 0 {
		c.NoteSemantic("SEMANTIC_ROUND", events[0].pc)
		if rounds > 1 {
			c.NoteSemantic("SEMANTIC_REVISIT", events[0].pc)
		}
	}
	return best
}
