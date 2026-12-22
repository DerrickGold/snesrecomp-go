package ir

import "testing"

// The resume address stays in the bank. The wrapper form does not cover a
// call that ends there, whichever block is offered as its continuation.
func TestInterruptCallBankEnd(t *testing.T) {
	target := uint32(0x818000)
	accepts := func(pc, next uint32) bool {
		call := Call{Long: true, Target: &target, SourcePC: &pc}
		ret := Return{Long: true, Interrupt: true}
		f := RoutineFlow{Blocks: []FlowBlock{
			{PC: pc, Instructions: [][]Op{{call}}, Exit: FlowExit{Call: &call, Frame: CalleeFrame, Edges: []FlowEdge{{Target: 1, PC: next, Kind: FlowResume}}}},
			{PC: next, Instructions: [][]Op{{ret}}, Exit: FlowExit{Frame: InterruptFrame, Opaque: true, Return: &ret}},
		}}
		got, ok := f.InterruptCall()
		return ok && got == target
	}
	if !accepts(0x8000, 0x8004) || !accepts(0xfffb, 0xffff) {
		t.Error("lost an ordinary wrapper")
	}
	if accepts(0x8000, 0x8003) || accepts(0xfffc, 0) || accepts(0x80fffd, 0x800001) {
		t.Error("accepted another continuation")
	}
}

func TestLiveWidthWrite(t *testing.T) {
	for _, tc := range []struct {
		op   Op
		want Reg
	}{
		{IncReg{Reg: A, Delta: 1}, A},
		{IncReg{Reg: X, Delta: 1}, X},
		{WriteReg{Reg: Y}, Y},
		{WriteReg{Reg: A, Width: 1}, ""},
		{WriteReg{Reg: X, Width: 2}, ""},
		{WriteReg{Reg: D}, ""},
		{Transfer{Source: X, Destination: A}, A},
		{Transfer{Source: A, Destination: Y}, Y},
		{Transfer{Source: S, Destination: A}, ""},
		{Transfer{Source: D, Destination: A}, ""},
		{Transfer{Source: X, Destination: S}, ""},
		{SetNZ{Width: 1}, ""},
	} {
		if got := liveWidthWrite(tc.op); got != tc.want {
			t.Errorf("%#v: %q", tc.op, got)
		}
	}
}

// Only an upper bound may reach the address proof. A decrement gives it up
// even for a known constant, and an increment drops the entry register.
func TestClockBoundSteps(t *testing.T) {
	v := Value{ID: 1}
	x := X
	load := []Op{ConstI{Value: 0x10, Width: 2, Out: v}, WriteReg{Reg: X, Src: v}, SetNZ{Src: v, Width: 2}}
	read := []Op{Read{Seg: SegRef{Kind: AbsoluteBank, Offset: 0x1fee, Index: &x}, Width: 1, Out: v}}
	for _, tc := range []struct {
		name  string
		code  [][]Op
		exact bool
	}{
		{"constant", [][]Op{load}, false},
		{"increment", [][]Op{load, {IncReg{Reg: X, Delta: 1}}}, false},
		{"above the mirror", [][]Op{load, {IncReg{Reg: X, Delta: 1}}, {IncReg{Reg: X, Delta: 1}}}, true},
		{"decrement", [][]Op{load, {IncReg{Reg: X, Delta: -1}}}, true},
		{"read-modify-write", [][]Op{load, {BitSetMem{Seg: SegRef{Kind: Direct}, Width: 1}}}, true},
	} {
		p := NewClockProof()
		for _, ins := range tc.code {
			p.Observe(ins, 0, 0, false)
		}
		if p.Observe(read, 0, 0, true); p.Exact != tc.exact {
			t.Errorf("%s: exact %t", tc.name, p.Exact)
		}
	}
}
