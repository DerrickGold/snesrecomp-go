package ir

// EntryBody returns the instruction prefix before a verified local transfer.
// Unlike PackedBody this permits a plain fall-through across a mode change,
// and a body emptied by liveness. Every retained successor is a real label.
func (f RoutineFlow) EntryBody(i int) (int, bool) {
	if i < 0 || i >= len(f.Blocks) {
		return 0, false
	}
	if n, ok := f.PackedBody(i); ok {
		return n, true
	}
	b := f.Blocks[i]
	e := b.Exit
	if b.M > 1 || b.X > 1 || e.Frame != NoFrame || e.Opaque || e.Call != nil || e.Return != nil || len(e.Edges) != 1 {
		return 0, false
	}
	a := e.Edges[0]
	if a.Kind != FlowNext || a.Target < 0 || a.Target >= len(f.Blocks) || a.M > 1 || a.X > 1 {
		return 0, false
	}
	dst := f.Blocks[a.Target]
	return len(b.Instructions), a.PC == dst.PC && a.M == dst.M && a.X == dst.X
}

// Only synchronous state changes with no hook, bus, stack or external
// control effect are invisible to latest-PC consumers. Physical WRAM uses
// direct array access in compact shipping builds. Reject unknown operations.
func entryTransparent(body [][]Op) bool {
	for _, ins := range body {
		if len(ins) == 0 {
			return false
		}
		for _, raw := range ins {
			switch op := raw.(type) {
			case Nop, RepFlags, SepFlags, ExchangeAccumulatorBytes:
			case Read:
				if op.Seg.Kind != WorkRAM || !decisionRead(op) {
					return false
				}
			case Write:
				if op.Seg.Kind != WorkRAM || !decisionRead(Read{Seg: op.Seg, Width: op.Width}) {
					return false
				}
			default:
				e, ok := scalarEffects(raw)
				if !ok || e.bus || e.modifyMemory {
					return false
				}
			}
		}
	}
	return true
}

// RedundantEntries proves that the current PC is overwritten on *all*
// paths before an observer. Start at entries that must publish and walk
// backwards. A cycle of transparent blocks cannot prove its own exit.
// A false lowering witness always pins the corresponding entry.
func (f RoutineFlow) RedundantEntries(ordinary []bool) []bool {
	n := len(f.Blocks)
	if len(ordinary) != n {
		return nil
	}
	prev := make([][]int, n)
	remaining := make([]int, n)
	var queue []int
	for i, b := range f.Blocks {
		count, local := f.EntryBody(i)
		if !ordinary[i] || !local || !entryTransparent(b.Instructions[:count]) {
			queue = append(queue, i)
			continue
		}
		remaining[i] = len(b.Exit.Edges)
		for _, edge := range b.Exit.Edges {
			prev[edge.Target] = append(prev[edge.Target], i)
		}
	}
	skip := make([]bool, n)
	for len(queue) > 0 {
		i := queue[0]
		queue = queue[1:]
		for _, p := range prev[i] {
			remaining[p]--
			if remaining[p] == 0 {
				skip[p] = true
				queue = append(queue, p)
			}
		}
	}
	return skip
}
