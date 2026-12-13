package ir

// NestedFailure records the first failed proof, without changing eligibility.
// A missing child can itself have an unresolved call, so retain its exact
// variant for a second, transitive census after the last fixed-point round.
type NestedFailure struct {
	Reason string
	Child  *Call
}

func rejected(reason string) (*LeafSummary, NestedFailure) {
	return nil, NestedFailure{Reason: reason}
}

// SummaryObstacle describes a structural obstacle in an unproved callee.
// It is diagnostic only. Never infer safety from the absence of one obstacle.
// Report a single reason per flow so counts can be added without duplication.
func (f RoutineFlow) SummaryObstacle() string {
	if f.Entry < 0 || f.Entry >= len(f.Blocks) {
		return "no-entry"
	}
	entry := f.Blocks[f.Entry]
	if len(f.Blocks) > 4*maxLeafBlocks {
		return "graph-budget"
	}
	allowRead := decisionRead
	if f.callProofs {
		allowRead = callRead
	}
	blocks, steps := 0, 0
	for _, b := range f.Blocks {
		if !f.callProofs && (b.M != entry.M || b.X != entry.X) {
			continue
		}
		blocks++
		if blocks > maxLeafBlocks {
			return "graph-budget"
		}
	}
	for _, b := range f.Blocks {
		if !f.callProofs && (b.M != entry.M || b.X != entry.X) {
			continue
		}
		if b.Exit.Opaque {
			return "opaque-control"
		}
		for _, ins := range b.Instructions {
			if len(ins) == 0 {
				return "unknown-op"
			}
			if _, stack := CallStackOp(ins); f.callProofs && (stack || isWidthChange(ins)) {
				continue
			}
			if len(ins) == 1 {
				switch ins[0].(type) {
				case CondBranch, Goto, Return, Call:
					continue
				}
			}
			steps++
			if steps > maxLeafSteps {
				return "step-budget"
			}
			for _, raw := range ins {
				switch op := raw.(type) {
				case Push, Pull, PushReg, PullReg, PushEffectiveAddress:
					return "stack"
				case RepFlags, SepFlags, ExchangeCarryEmulation:
					return "status"
				case IncMem:
					if f.callProofs && decisionRead(Read{Seg: op.Seg, Width: op.Width}) {
						continue
					}
					return "read-modify-write"
				case BitSetMem, BitClearMem:
					return "read-modify-write"
				case Read:
					if !allowRead(op) {
						return memoryObstacle(op.Seg, op.SitePC != 0 || op.SiteParameter != nil)
					}
				case Write:
					if !allowRead(Read{Seg: op.Seg, Width: op.Width}) {
						return memoryObstacle(op.Seg, false)
					}
				}
			}
			if _, ok := f.scalarInstruction(ins, true); !ok {
				return "unsupported-scalar"
			}
		}
		for _, e := range b.Exit.Edges {
			if f.callProofs && b.Exit.Call != nil && e.Target == -1 {
				continue
			}
			if e.Target < 0 || e.Target >= len(f.Blocks) {
				return "external-edge"
			}
			if !f.callProofs && b.Exit.Call == nil && (e.M != b.M || e.X != b.X) {
				return "width-change"
			}
		}
	}
	// These secondary classifications describe a shape, never a proof.
	// M/X alternatives already excluded by a complete child are omitted.
	seen := make([]uint8, len(f.Blocks))
	var cycle func(int) bool
	cycle = func(i int) bool {
		if seen[i] != 0 {
			return seen[i] == 1
		}
		seen[i] = 1
		for _, edge := range f.Blocks[i].Exit.Edges {
			if edge.Target >= 0 && edge.Target < len(f.Blocks) && (f.callProofs || edge.M == entry.M && edge.X == entry.X) && cycle(edge.Target) {
				return true
			}
		}
		seen[i] = 2
		return false
	}
	if cycle(f.Entry) {
		return "cycle"
	}
	for i, b := range f.Blocks {
		if b.M == entry.M && b.X == entry.X && seen[i] == 0 {
			return "unreached-block"
		}
	}
	return "path-or-guard"
}

func memoryObstacle(seg SegRef, site bool) string {
	switch {
	case site:
		return "site-sensitive-read"
	case seg.Kind == AbsoluteBank:
		return "absolute-unproven"
	case seg.Kind == Long:
		return "long-unproven"
	case seg.Kind == Stack:
		return "stack"
	default:
		return "other-address"
	}
}
