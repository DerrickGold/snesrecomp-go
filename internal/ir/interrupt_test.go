package ir

import "testing"

func TestInterruptEdges(t *testing.T) {
	m, x := uint8(1), uint8(0)
	push := func(r Reg) []Op { return []Op{PushReg{Reg: r, StaticM: &m, StaticX: &x}} }
	pull := func(r Reg) []Op { return []Op{PullReg{Reg: r, StaticM: &m, StaticX: &x}} }
	ret := Return{Long: true, Interrupt: true}
	done := FlowBlock{PC: 0x8110, Instructions: [][]Op{pull(DB), pull(X), pull(A), {ret}}, Exit: FlowExit{Frame: InterruptFrame, Opaque: true, Return: &ret}}
	f := RoutineFlow{Blocks: []FlowBlock{
		{PC: 0x8000, Instructions: [][]Op{push(A), push(X), push(DB), {CondBranch{Flag: ZF}}},
			Exit: FlowExit{Edges: []FlowEdge{{Target: 1, PC: 0x8100}, {Target: 2, PC: 0x8110, Kind: FlowTaken}}}},
		{PC: 0x8100, Instructions: [][]Op{{Goto{}}}, Exit: FlowExit{Edges: []FlowEdge{{Target: 2, PC: 0x8110, Kind: FlowJump}}}},
		done,
	}}
	plan := f.PlanInterrupt(HardwareVector)
	if !plan.Paired || plan.Saves.Bytes != 4 || plan.Restores[2].Bytes != 4 || !plan.Restores[2].RTI {
		t.Fatalf("shared epilogue: %+v", plan)
	}
	f.Blocks[1].Exit.Edges[0].Target = -1
	plan = f.PlanInterrupt(HardwareVector)
	if plan.Paired || plan.Saves.Bytes != 4 || len(plan.Restores) != 1 {
		t.Fatalf("open edge should retain only local transforms: %+v", plan)
	}
	f.Blocks[1].Exit.Edges[0].Target = 2
	f.Blocks[2].Instructions[1] = pull(Y)
	if f.PlanInterrupt(HardwareVector).Paired {
		t.Fatal("different saved and restored registers were paired")
	}
	f.Blocks[2].Instructions[1] = pull(X)
	f.Blocks[2].Instructions[2] = []Op{PullReg{Reg: A}}
	if p := f.PlanInterrupt(HardwareVector); p.Paired || len(p.Restores) != 0 {
		t.Fatal("live-width pull combined")
	}
	f.Blocks[2].Instructions[2] = pull(A)
	f.Blocks[2].Instructions[1] = []Op{struct{}{}}
	if p := f.PlanInterrupt(NoInterrupt); len(p.Restores) != 0 {
		t.Fatal("crossed an unknown operation")
	}
	f.Blocks[2].Instructions[1] = pull(X)
	if p := f.PlanInterrupt(NoInterrupt); p.Paired || p.Saves.Bytes != 0 || p.Restores[2].Bytes != 4 {
		t.Fatalf("standalone RTI tail: %+v", p)
	}
	ret.Interrupt = false
	f.Blocks[2].Instructions[3] = []Op{ret}
	f.Blocks[2].Exit = FlowExit{Frame: CallerFrame, Return: &ret}
	if p := f.PlanInterrupt(CalledHandler); len(p.Restores) != 0 {
		t.Fatal("RTL without final PLP cannot drop NZ writes")
	}
	if p := f.PlanInterrupt(NoInterrupt); len(p.Restores) != 0 {
		t.Fatal("ordinary RTL mistaken for RTI")
	}
}

func TestInterruptSaveBoundaries(t *testing.T) {
	w := uint8(0)
	a := []Op{PushReg{Reg: A, StaticM: &w}}
	b := []Op{PushReg{Reg: PB}}
	plb := []Op{PullReg{Reg: DB}}
	run, regs := interruptSaves([][]Op{{PushReg{Reg: P}}, {RepFlags{Mask: 0x30}}, a, b, plb, a, a, {SepFlags{Mask: 0x30}}})
	if run.Start != 2 || run.Bytes != 6 || len(run.Stack) != 5 || len(regs) != 4 {
		t.Fatalf("width change or transient bank push: %+v", run)
	}
	for _, in := range [][][]Op{{a, b}, {a, b, plb}, {a, b, plb, b}, {a, {PushReg{Reg: A}}, a}, {a, {struct{}{}}, a}} {
		if r, _ := interruptSaves(in); r.Bytes != 2 || len(r.Stack) != 1 {
			t.Fatalf("crossed unsafe push: %+v", r)
		}
	}
	var long [][]Op
	for len(long) < maxInterruptOps-2 {
		long = append(long, a)
	}
	r, _ := interruptSaves(append(long, b, plb, a))
	if len(r.Stack) != maxInterruptOps-2 {
		t.Fatal("partial bank pair crossed the specialization limit")
	}
}
