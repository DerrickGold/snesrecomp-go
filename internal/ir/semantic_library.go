package ir

// SemanticPair allows one typed operation for two dependent instructions.
// Reuse the same SSA proof for the combined body. Never turn unresolved
// memory into WRAM here, or drop a bus operation or intermediate flag.
func SemanticPair(a, b []Op) (body []Op, key string, cost int) {
	if len(a)+len(b) > 8 {
		return nil, "", 0
	}
	left, right := localInstruction(a, false), localInstruction(b, false)
	if len(left) == 0 || len(right) == 0 {
		return nil, "", 0
	}
	var written, read ContinuationState
	for _, step := range left {
		written |= step.Write
	}
	for _, step := range right {
		read |= step.Read
	}
	if read&written&^ChangedP == 0 {
		return nil, "", 0
	}
	ops := append(append([]Op(nil), a...), b...)
	if _, ok := decisionInstruction(ops, true); !ok {
		return nil, "", 0
	}
	template, ok := BindTemplate(ops)
	if !ok || len(template.Bindings) > 3 {
		return nil, "", 0
	}
	// Static selection units. Penalize memory and large arithmetic so
	// that a single expensive combination cannot absorb the entire budget.
	cost = 2 + len(ops) + len(template.Bindings)
	for _, raw := range ops {
		switch op := raw.(type) {
		case Read, Write:
			cost += 3
		case Alu:
			if op.Kind == Add || op.Kind == Sub {
				cost += 6
			}
		}
	}
	return ops, OperationKey(template.Ops), cost
}

// StatePair replaces the register reload at the start of a consumer with
// the producer's SSA value. Keep the actual register write in place for
// memory observers. A dynamic or narrow write permits only byte consumers.
func StatePair(a, b []Op) ([]Op, string, int) {
	if len(a) < 2 || len(b) < 2 || len(a)+len(b) > 8 {
		return nil, "", 0
	}
	end := len(a) - 1
	if _, ok := a[end].(SetNZ); ok {
		end--
	}
	store, ok := a[end].(WriteReg)
	read, valid := b[0].(ReadReg)
	if !ok || !valid || store.Reg != read.Reg {
		return nil, "", 0
	}
	ops, key, cost := SemanticPair(a, b)
	if key == "" {
		return nil, "", 0
	}
	tail, ok := replaceRead(b[1:], read.Out, store.Src, store.Width != 2)
	if !ok {
		return nil, "", 0
	}
	ops = append(ops[:len(a)], tail...)
	if _, valid := decisionInstruction(ops, true); !valid {
		return nil, "", 0
	}
	return ops, "state/" + key, cost
}
