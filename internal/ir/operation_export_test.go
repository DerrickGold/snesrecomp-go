package ir

// Test-only access to the actual internal proofs. These are instruction gates,
// before a graph's entry count, benefit, layout and code budgets are applied.
type AuditChecks struct {
	Decision, WRAM, Commit, Local, Width, NZ bool
}

// AuditBlock keeps all operations under the same entry facts. In particular,
// a first instruction that writes X can invalidate the next indexed access.
func AuditBlock(code [][]Op, m, x uint8) (bool, bool) {
	branch := []Op{CondBranch{Flag: C, TakeIf: 1}}
	f := RoutineFlow{ComposedScalars: true, Blocks: []FlowBlock{
		{M: m, X: x, Instructions: append(code[:len(code):len(code)], branch), Exit: FlowExit{Edges: []FlowEdge{
			{Kind: FlowNext, Target: 1, PC: 1, M: m, X: x}, {Kind: FlowTaken, Target: 2, PC: 2, M: m, X: x},
		}}},
		{PC: 1, M: m, X: x}, {PC: 2, M: m, X: x},
	}}
	_, decision := f.decisionBlock(0)
	_, memory := f.wramBlock(0)
	return decision, memory
}

func AuditInstruction(body []Op, m, x uint8) AuditChecks {
	decision, memory := AuditBlock([][]Op{body}, m, x)
	_, commit := continuationChanges([][]Op{body})
	local := len(body) > 0 && len(localInstruction(body, false)) == len(body)
	s := CompactState{m: 2 - int(m), x: 2 - int(x)}
	s.specialize(append([]Op(nil), body...), true)
	marker := SetNZ{Src: Value{ID: 501}, Width: 1}
	ins := [][]Op{{marker}, body, {marker}}
	removeOverwrittenNZ(ins, true)
	return AuditChecks{decision, memory, commit, local, s.m > 0 && s.x > 0, len(ins[0]) == 0}
}
