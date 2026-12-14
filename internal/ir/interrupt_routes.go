package ir

// InterruptRoutes describes call sites in the current function only. Reaching
// an interrupt does not establish a width, or grant ownership of a return
// frame. Both the public entry and every selected callee can have other uses.
type InterruptRoutes struct {
	Direct   map[uint32]uint32 // ordinary JSR/JSL site -> callee
	Phases   map[uint32]uint16 // indexed JSR site -> table base
	Pointers map[int]uint16    // block -> low bank-zero word read by JMP (abs)
	Handlers []uint32          // independently emitted targets of local phase tables
}

// InterruptTransfers follows local continuations and phase bodies. Open
// transfers remain open. A selector here is only a potential specialization:
// the emitter must independently verify the decoded table convention.
func (f RoutineFlow) InterruptTransfers() InterruptRoutes {
	var plan InterruptRoutes
	if f.Entry < 0 || f.Entry >= len(f.Blocks) {
		return plan
	}
	seen := make([]bool, len(f.Blocks))
	work := []int{f.Entry}
	for len(work) > 0 {
		i := work[len(work)-1]
		work = work[:len(work)-1]
		if seen[i] {
			continue
		}
		seen[i] = true
		b := f.Blocks[i]
		x := b.Exit
		phase := false
		if n := len(b.Instructions); n > 0 && len(b.Instructions[n-1]) == 1 {
			switch op := b.Instructions[n-1][0].(type) {
			case Call:
				call := x.Call
				if call == nil || op.SourcePC == nil || call.SourcePC == nil || *call.SourcePC != *op.SourcePC ||
					x.Frame != CalleeFrame || call.Indirect != op.Indirect || call.Long != op.Long ||
					len(x.Edges) == 0 || x.Edges[0].Kind != FlowResume {
					break
				}
				site := *op.SourcePC
				if !op.Indirect && !x.Opaque && op.Target != nil && call.Target != nil && *call.Target == *op.Target &&
					op.TableBase == nil && call.TableBase == nil && len(x.Edges) == 1 {
					if plan.Direct == nil {
						plan.Direct = make(map[uint32]uint32)
					}
					plan.Direct[site] = *op.Target
				} else if op.Indirect && !op.Long && op.Target == nil && call.Target == nil &&
					op.TableBase != nil && call.TableBase != nil && *op.TableBase == *call.TableBase && len(x.Edges) > 1 {
					phase = true
					for _, e := range x.Edges[1:] {
						if e.Kind != FlowDispatch {
							phase = false
							break
						}
					}
					if !phase {
						break
					}
					if plan.Phases == nil {
						plan.Phases = make(map[uint32]uint16)
					}
					plan.Phases[site] = *op.TableBase
				}
			case IndirectGoto:
				s := op.Seg
				if s.Kind == AbsoluteIndirect && s.Offset < 0x1fff && s.Index == nil && s.AddressParameter == nil &&
					(s.Bank == nil || *s.Bank == 0) {
					if plan.Pointers == nil {
						plan.Pointers = make(map[int]uint16)
					}
					plan.Pointers[i] = uint16(s.Offset)
				}
			}
		}
		for _, e := range x.Edges {
			if e.Kind == FlowDispatch {
				if !phase {
					continue
				}
				plan.Handlers = append(plan.Handlers, e.PC)
			}
			if e.Target < 0 || e.Target >= len(f.Blocks) {
				continue
			}
			dst := f.Blocks[e.Target]
			if dst.PC == e.PC && dst.M == e.M && dst.X == e.X && !seen[e.Target] {
				work = append(work, e.Target)
			}
		}
	}
	return plan
}
