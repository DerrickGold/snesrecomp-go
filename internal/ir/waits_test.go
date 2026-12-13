package ir

import "testing"

func TestClassifyWait(t *testing.T) {
	backedge := []FlowEdge{{Kind: FlowNext, Target: 1}, {Kind: FlowTaken, Target: 0}}
	branch := CondBranch{Flag: ZF}
	bank := byte(0)
	address := SegRef{Kind: Long, Bank: &bank, Offset: 0x2140}
	value := Value{ID: 1}
	tests := []struct {
		name  string
		body  [][]Op
		exit  FlowExit
		kind  WaitKind
		reg   Reg
		delta int
	}{
		{"8- or 16-bit X", [][]Op{{IncReg{Reg: X, Delta: -1}}, {branch}},
			FlowExit{Edges: backedge}, RegisterCountdown, X, -1},
		{"increment A with padding", [][]Op{{Nop{}}, {IncReg{Reg: A, Delta: 1}}, {branch}},
			FlowExit{Edges: backedge}, RegisterCountdown, A, 1},
		{"two counters", [][]Op{{IncReg{Reg: X, Delta: -1}}, {IncReg{Reg: Y, Delta: -1}}, {branch}},
			FlowExit{Edges: backedge}, "", "", 0},
		{"countdown with a write", [][]Op{{Write{Seg: address, Width: 1}}, {IncReg{Reg: X, Delta: -1}}, {branch}},
			FlowExit{Edges: backedge}, "", "", 0},
		{"different branch condition", [][]Op{{IncReg{Reg: X, Delta: -1}}, {CondBranch{Flag: ZF, TakeIf: 1}}},
			FlowExit{Edges: backedge}, "", "", 0},
		{"opaque backedge", [][]Op{{IncReg{Reg: X, Delta: -1}}, {branch}},
			FlowExit{Edges: backedge, Opaque: true}, "", "", 0},
		{"MMIO read", [][]Op{{Read{Seg: address, Width: 1, Out: value}, SetNZ{Src: value, Width: 1}}, {branch}},
			FlowExit{Edges: backedge}, ReadPoll, "", 0},
		{"interrupt wait", [][]Op{{Stop{Wait: true}}}, FlowExit{Opaque: true},
			InterruptWait, "", 0},
		{"processor stop", [][]Op{{Stop{}}}, FlowExit{Opaque: true},
			"", "", 0},
		{"endless spin", [][]Op{{Nop{}}, {Goto{}}}, FlowExit{Edges: []FlowEdge{{Kind: FlowJump, Target: 0}}},
			IdleSpin, "", 0},
		{"forward jump", [][]Op{{Goto{}}}, FlowExit{Edges: []FlowEdge{{Kind: FlowJump, Target: 1}}},
			"", "", 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			for _, width := range []uint8{0, 1} {
				flow := RoutineFlow{Blocks: []FlowBlock{{M: width, X: width, Instructions: tc.body, Exit: tc.exit}, {}}}
				wait, ok := ClassifyWait(flow, 0)
				if ok != (tc.kind != "") || wait.Kind != tc.kind || wait.Counter != tc.reg || wait.Delta != tc.delta {
					t.Fatalf("width %d: got %+v, %t, want %q %q %d", width, wait, ok, tc.kind, tc.reg, tc.delta)
				}
				if tc.kind == ReadPoll && (wait.Read == nil || *wait.Read != address || wait.Width != 1) {
					t.Fatalf("poll lost its bus address or width: %+v", wait)
				}
			}
		})
	}
}

func TestClassifySplitWait(t *testing.T) {
	flow := RoutineFlow{Blocks: []FlowBlock{
		{Instructions: [][]Op{{IncReg{Reg: Y, Delta: -1}}, {Goto{}}},
			Exit: FlowExit{Edges: []FlowEdge{{Kind: FlowJump, Target: 1}}}},
		{Instructions: [][]Op{{CondBranch{Flag: ZF}}},
			Exit: FlowExit{Edges: []FlowEdge{{Kind: FlowNext, Target: 2}, {Kind: FlowTaken, Target: 0}}}},
		{},
	}}
	wait, ok := ClassifyWait(flow, 1)
	if !ok || wait.Kind != RegisterCountdown || wait.Counter != Y || wait.Delta != -1 {
		t.Fatalf("split countdown not recognised: %+v", wait)
	}

	flow.Blocks[1].Exit.Edges[0].Target = 0
	if _, ok := ClassifyWait(flow, 1); ok {
		t.Fatal("a countdown must have a path out of the loop")
	}

	flow.Blocks[1].Exit.Edges[0].Target = 2
	flow.Blocks[0].Exit.Edges[0].Target = 0 // The taken path never returns to the latch.
	if _, ok := ClassifyWait(flow, 1); ok {
		t.Fatal("another cycle cannot implement this countdown")
	}
}
