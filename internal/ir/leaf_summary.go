package ir

// LeafSummary is a conditional effect summary. Only valid after the call
// route, widths, stack and WRAM guards are checked. Stack bytes written by
// JSR/JSL are separate from the callee's own effects.
type LeafSummary struct {
	status          bool // width transitions seen during one path proof
	Long            bool
	M, X            uint8
	Inputs, Outputs ContinuationState
	Memory          WRAMBlock
	Body            [][]Op
	Graph           *LeafGraph // nil for a straight-line summary
}

// SummarizeLeaf deliberately requires one entry, one straight-line path,
// and a literal RTS/RTL. No speculative traversal of unknown edges.
func (f RoutineFlow) SummarizeLeaf() *LeafSummary {
	// Only a graph can check stack depth and stage changing widths.
	if f.Entry != 0 || len(f.Blocks) != 1 || f.callProofs && f.needsStaging() {
		return nil
	}
	b := f.Blocks[0]
	e := b.Exit
	n := len(b.Instructions)
	if e.Frame != CallerFrame || e.Call != nil || e.Opaque || len(e.Edges) != 0 || e.Return == nil || n == 0 || n > 21 ||
		b.M > 1 || b.X > 1 || len(b.Instructions[n-1]) != 1 {
		return nil
	}
	ret, ok := b.Instructions[n-1][0].(Return)
	if !ok || ret.OwnFrameWord || ret.Interrupt || ret != *e.Return {
		return nil
	}
	s := &LeafSummary{Long: ret.Long, M: b.M, X: b.X, Body: b.Instructions[:n-1]}
	s.Memory.Body = n - 1
	cursor := wramCursor{indexMode: s.X}
	if !f.appendLeafBody(s, &cursor, s.Body) {
		return nil
	}
	return s
}

// Append in execution order, with one cursor and one definition set per
// path. A write to an index in a predecessor can kill an address proof.
func (f RoutineFlow) appendLeafBody(s *LeafSummary, cursor *wramCursor, body [][]Op) bool {
	for _, ins := range body {
		if stack, ok := CallStackOp(ins); f.callProofs && ok {
			read, write := stack.effects()
			s.Inputs |= read &^ s.Outputs
			s.Outputs |= write
			if stack.Pull {
				s.Memory.Reads++
				if stack.Reg != A {
					cursor.forgetIndices()
				}
			} else {
				s.Memory.Writes++
			}
			continue
		}
		if f.callProofs && isWidthChange(ins) {
			s.status = true
			_, cursor.indexMode = advanceWidths(ins, 0, cursor.indexMode)
			s.Inputs |= modeInputs &^ s.Outputs
			s.Outputs |= modeOutputs
			cursor.forgetIndices()
			continue
		}
		reads, ok := f.scalarInstruction(ins, true)
		if !ok {
			return false
		}
		if f.callProofs {
			if !cursor.proveAccess(&s.Memory, ins, reads) {
				return false
			}
		} else if !cursor.append(&s.Memory, ins, reads) {
			return false
		}
		for _, raw := range ins {
			e, ok := scalarEffects(raw)
			if !ok || e.modifyMemory && !f.callProofs {
				return false
			}
			inputs := e.read | e.index
			if e.decimal {
				inputs |= ChangedP
			}
			s.Inputs |= inputs &^ s.Outputs
			s.Outputs |= e.write
		}
	}
	return true
}
