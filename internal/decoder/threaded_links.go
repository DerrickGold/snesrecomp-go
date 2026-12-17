package decoder

import "github.com/DerrickGold/snesrecomp-go/internal/rom"

// ScriptLink is evidence, never a closed dispatch or an additional root.
// Position and Next are the actual X values, before adding the table base.
type ScriptLink struct {
	Handler, Site, Target Variant
	Position, Next        uint16
}

// ScriptLinks runs the same bounded ROM walk on the surviving graphs. Keep
// its conditional stack facts out of discovery, ordinary call preservation,
// and the discovery cache. Only generated live-target guards may use them.
func ScriptLinks(image rom.Image, graphs []*Graph, regions []DataRegion, jobs int) map[ScriptLink]struct{} {
	links, _ := ScriptTransitions(image, graphs, regions, jobs)
	return links
}

// ScriptTransitions separates calls, which create an activation, from
// jumps. Calls may select bodies for specialization but never join regions.
func ScriptTransitions(image rom.Image, graphs []*Graph, regions []DataRegion, jobs int) (links, calls map[ScriptLink]struct{}) {
	cache := NewDiscoveryCache()
	scripts := ScanThreadedScripts(image, graphs, regions, jobs, cache)
	links, calls = make(map[ScriptLink]struct{}), make(map[ScriptLink]struct{})
	indexedDispatchWalk(image, graphs, regions, scripts, jobs, cache, links, calls)
	return links, calls
}

// savedIndex finds a single dominating, width-matched register push through
// branch joins. Do not forward the register value into generated operations:
// a store (including one through an index) may alias the saved word. Both
// the real pull and the live indirect read remain authoritative.
func (t *indexTracer) savedIndex(pull DecodeKey, budget int) *indexNode {
	unknown := indexUnknownNode("stack")
	if pull == t.g.Entry || budget <= 0 {
		return unknown
	}
	d := t.g.Instructions[pull]
	if d == nil || d.Instruction == nil {
		return unknown
	}
	reg := d.Instruction.Mnemonic[2:]
	if reg == "A" && pull.M != 0 || reg != "A" && pull.X != 0 {
		return unknown
	}
	var push DecodeKey
	found := false
	// The first stack operation must be the same push on every path.
	// Memoize diamonds and reject loops, calls, status/stack changes and
	// other pushes/pulls rather than guessing frame depths.
	const (
		visiting = 1
		done     = 2
	)
	seen := map[DecodeKey]int{}
	var visit func(DecodeKey) bool
	visit = func(k DecodeKey) bool {
		if seen[k] != 0 {
			return seen[k] == done
		}
		if len(seen) >= scriptWalkInsnLimit {
			return false
		}
		seen[k] = visiting
		d := t.g.Instructions[k]
		if d == nil || d.Instruction == nil || k.M != pull.M || k.X != pull.X {
			return false
		}
		switch d.Instruction.Mnemonic {
		case "PHA", "PHX", "PHY":
			if d.Instruction.Mnemonic[2:] != reg || found && k != push {
				return false
			}
			push, found = k, true
		case "PHP", "PHB", "PHD", "PHK", "PEA", "PEI", "PER", "PLA", "PLX", "PLY", "PLB", "PLD", "PLP",
			"JSL", "JSR", "RTS", "RTL", "RTI", "TXS", "TCS", "XCE", "REP", "SEP", "COP", "BRK", "WAI", "STP":
			return false
		default:
			if k == t.g.Entry || len(t.pred[k]) == 0 {
				return false
			}
			for _, p := range t.pred[k] {
				if !visit(p) {
					return false
				}
			}
		}
		seen[k] = done
		return true
	}
	// A script handler can save its cursor, call an indexed child and
	// immediately restore X. Consider only the ordinary, same-width
	// resume. This predicts the next handler, never the callback target
	// or the value of the real PLX. A callee may overwrite the saved X.
	preds := t.pred[pull]
	if reg == "X" && len(preds) == 1 && preds[0] != t.g.Entry {
		call := preds[0]
		resume := call
		resume.PC = Address24(byte(call.PC>>16), uint16(call.PC+3))
		if d := t.g.Instructions[call]; resume == pull && d != nil && d.Instruction != nil &&
			d.Instruction.Opcode == 0xfc && d.Instruction.DispatchOpen && len(d.Instruction.DispatchEntries) == 0 {
			preds = t.pred[call]
		}
	}
	for _, p := range preds {
		if !visit(p) {
			return unknown
		}
	}
	if !found {
		return unknown
	}
	return t.before(push, reg, budget-1)
}
