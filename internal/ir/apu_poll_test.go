package ir

import "testing"

func TestAccumulatorPollProof(t *testing.T) {
	bank, index := byte(0xbf), X
	read := Read{Seg: SegRef{Kind: Long, Bank: &bank, Offset: 0x2142}, Width: 2, Out: Value{1}}
	a := ReadReg{Reg: A, Out: Value{2}}
	cmp := Alu{Kind: Compare, Width: 2, LHS: a.Out, RHS: read.Out}
	br := []Op{CondBranch{Flag: ZF, TakeIf: 1}}
	if got, ok := AccumulatorPoll([]Op{read, a, cmp}, br); !ok || got != read {
		t.Fatal("declined word poll")
	}
	for name, mutate := range map[string]func(*Read, *ReadReg, *Alu){
		"indexed":         func(r *Read, _ *ReadReg, _ *Alu) { r.Seg.Index = &index },
		"partial flags":   func(_ *Read, _ *ReadReg, c *Alu) { c.Omit = 1 },
		"mixed width":     func(r *Read, _ *ReadReg, _ *Alu) { r.Width = 1 },
		"observed":        func(r *Read, _ *ReadReg, _ *Alu) { r.SitePC = 0x808000 },
		"missing bank":    func(r *Read, _ *ReadReg, _ *Alu) { r.Seg.Bank = nil },
		"opposite order":  func(_ *Read, _ *ReadReg, c *Alu) { c.LHS, c.RHS = c.RHS, c.LHS },
		"different value": func(_ *Read, r *ReadReg, _ *Alu) { r.Out = Value{3} },
		"alias":           func(r *Read, a *ReadReg, c *Alu) { a.Out = r.Out; c.LHS = r.Out },
	} {
		r, v, c := read, a, cmp
		mutate(&r, &v, &c)
		if _, ok := AccumulatorPoll([]Op{r, v, c}, br); ok {
			t.Error(name)
		}
	}
	if _, ok := AccumulatorPoll([]Op{read, a, cmp, Write{}}, br); ok {
		t.Error("extra store")
	}
}
