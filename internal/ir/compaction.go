package ir

// ShapeFacts is a local dependency summary, not permission to move a
// memory access. Instruction boundaries define separate SSA namespaces.
type ShapeFacts struct {
	Reads, Writes ContinuationState
	Weight        int
}

// MacroWeight is the original native macro cost model. Keep policy separate
// from legality: unsupported operations have zero weight, not zero effects.
func MacroWeight(ops []Op) int {
	n := 0
	for _, raw := range ops {
		switch raw.(type) {
		case Read, Write:
			n += 2
		case Alu, Shift:
			n += 3
		case SetNZ:
			n++
		}
	}
	return n
}

func shapeFacts(ins []Op) (ShapeFacts, bool) {
	steps := localInstruction(ins, false)
	if len(steps) == 0 {
		return ShapeFacts{}, false
	}
	f := ShapeFacts{Weight: MacroWeight(ins)}
	for _, step := range steps {
		f.Reads |= step.Read
		f.Writes |= step.Write
	}
	return f, true
}

func (f ShapeFacts) feeds(other ShapeFacts) bool { return f.Writes&other.Reads&^ChangedP != 0 }

// CompactWindow is shared by native helper discovery and packed pairing.
// Keep the original operation order and all observable writes. A dependency
// is a reason to share a sequence, never a reason to elide a bus operation.
const CompactWindow = 5

func CompactSequence(code [][]Op) (Template, int, bool) {
	if len(code) < 2 || len(code) > CompactWindow {
		return Template{}, 0, false
	}
	var prior ShapeFacts
	var ops []Op
	for i, ins := range code {
		f, ok := shapeFacts(ins)
		if !ok || i > 0 && !prior.feeds(f) || len(ops)+len(ins) > 16 {
			return Template{}, 0, false
		}
		// Restrict the first version to scalar addressing with no relocation
		// parameters, site-sensitive reads, implicit stack or arithmetic shifts
		// with their own C scope.
		if _, ok := decisionInstruction(ins, true); !ok {
			return Template{}, 0, false
		}
		prior.Writes |= f.Writes
		prior.Weight += f.Weight
		ops = append(ops, canonicalFrom(ins, 1+i*8)...)
	}
	if prior.Weight < 2 {
		return Template{}, 0, false
	}
	template, ok := BindTemplate(ops)
	if !ok || len(template.Bindings) > 3 {
		return Template{}, 0, false
	}
	return template, prior.Weight, true
}
