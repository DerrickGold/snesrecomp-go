package regionfx

import (
	"math"
	"slices"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/cpu65816"
	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

func TestPhysicalEffects(t *testing.T) {
	var irq Effects
	irq.StackWrite = true
	irq.observe(ir.Write{Seg: ir.SegRef{Kind: ir.Long, Bank: new(byte(0x7e)), Offset: 0xffff}, Width: 2})
	irq.observe(ir.Write{Seg: ir.SegRef{Kind: ir.Long, Bank: new(byte(0x80)), Offset: 0x4203}, Width: 1})
	if !irq.Device || irq.Writes[0] != (Span{"wram", 0xffff, 0x10001}) {
		t.Fatalf("IRQ: %+v", irq)
	}
	for _, tc := range []struct {
		name string
		op   ir.Op
		want string
	}{
		{"next bank", ir.Read{Seg: ir.SegRef{Kind: ir.Long, Bank: new(byte(0x7f))}, Width: 1}, "possible-overlap"},
		{"adjacent", ir.Read{Seg: ir.SegRef{Kind: ir.WorkRAM, Offset: 0x10001}, Width: 1}, "disjoint"},
		{"stack mirror", ir.Read{Seg: ir.SegRef{Kind: ir.Long, Bank: new(byte(0x8c)), Offset: 0x1ffe}, Width: 2}, "possible-overlap"},
		{"math result", ir.Read{Seg: ir.SegRef{Kind: ir.Long, Bank: new(byte(0x10)), Offset: 0x4216}, Width: 2}, "possible-overlap"},
		{"math overflow", ir.Write{Seg: ir.SegRef{Kind: ir.Long, Bank: new(byte(0)), Offset: 0x4206}, Width: 2}, "unknown"},
		{"WRAM overflow", ir.Read{Seg: ir.SegRef{Kind: ir.Long, Bank: new(byte(0x7f)), Offset: 0xffff}, Width: 2}, "unknown"},
		{"index", ir.Read{Seg: ir.SegRef{Kind: ir.Long, Bank: new(byte(0x7e)), Offset: 0x2100, Index: new(ir.X)}, Width: 2}, "possible-overlap"},
		{"PEI", ir.PushEffectiveAddress{Seg: ir.SegRef{Kind: ir.DPIndirect}}, "unknown"},
		{"D", ir.IncMem{Seg: ir.SegRef{Kind: ir.Direct}, Width: 1}, "unknown"},
		{"DB", ir.Write{Seg: ir.SegRef{Kind: ir.AbsoluteBank, Offset: 0x4205}, Width: 1}, "unknown"},
		{"future", struct{}{}, "unknown"},
	} {
		var e Effects
		e.observe(tc.op)
		if got := MemoryOverlap(e, irq); got != tc.want || got != MemoryOverlap(irq, e) {
			t.Errorf("%s: %s %+v", tc.name, got, e)
		}
	}
	var a, b Effects
	a.observe(ir.Read{Seg: ir.SegRef{Kind: ir.WorkRAM, Offset: 0x80}, Width: 1})
	b.observe(ir.Read{Seg: ir.SegRef{Kind: ir.Long, Bank: new(byte(0)), Offset: 0x80}, Width: 1})
	if MemoryOverlap(a, b) != "disjoint" {
		t.Fatal("shared reads alone do not conflict")
	}
	b.observe(ir.IncMem{Seg: ir.SegRef{Kind: ir.WorkRAM, Offset: 0x80}, Width: 1})
	if MemoryOverlap(a, b) != "possible-overlap" {
		t.Fatal("missed read-modify-write")
	}
}

func TestCallClosure(t *testing.T) {
	key := func(pc uint32) *Key { return &Key{PC: pc} }
	unit := func(pc uint32, to uint32) Routine {
		term := Term{Call: key(to), Cost: Cost{Base: 1}}
		return Routine{Key: *key(pc), Terms: []Term{term}, returns: retShort}
	}
	a, b, c := unit(1, 2), unit(2, 3), unit(3, 2)
	b.Terms[0].local.ChangesI = true
	c.Terms[0].local.Wait = true
	c.Terms[0].local.Writes = []Span{{"wram", 7, 12}, {"wram", 1, 7}}
	r := Analyze([]Routine{c, a, b}, nil)
	for _, fn := range r.Routines {
		if !fn.Wait || !fn.ChangesI || !slices.Equal(fn.Writes, []Span{{"wram", 1, 12}}) || fn.Fixed != nil || !slices.Contains(fn.Unknown, "recursive-call") || fn.InterruptMemory != "unknown" {
			t.Fatalf("lost effect or trusted recursive path: %+v", fn)
		}
	}
	a, b = unit(1, 2), unit(2, 3)
	r = Analyze([]Routine{a, b}, nil)
	if !slices.Contains(r.Routines[0].Unknown, "missing-callee") || r.Routines[0].Fixed != nil {
		t.Fatal(r)
	}
	a, b = unit(1, 2), unit(2, 3)
	b.Terms[0].Call = nil
	b.Terms[0].Base = math.MaxUint64
	r = Analyze([]Routine{a, b}, nil)
	if r.Routines[0].Fixed != nil {
		t.Fatal("wrapped clock estimate")
	}
}

func TestIncompleteRegions(t *testing.T) {
	for _, tc := range []struct {
		name        string
		op          ir.Op
		instruction *cpu65816.Instruction
		hook        bool
		want        string
	}{
		{"external hook", ir.Nop{}, &cpu65816.Instruction{Opcode: 0xea, Length: 1}, true, "hook"},
		{"variable move", ir.BlockMove{}, &cpu65816.Instruction{Opcode: 0x54, Length: 3}, false, "block-move"},
		{"status", ir.PullReg{Reg: ir.P}, &cpu65816.Instruction{Opcode: 0x28, Length: 1}, false, "restored-status"},
		{"missing decode", ir.Nop{}, nil, false, "invalid-instruction"},
	} {
		block := ir.FlowBlock{Instructions: [][]ir.Op{{tc.op}, {ir.Return{}}}, Exit: ir.FlowExit{Return: &ir.Return{}}}
		raw := [][]*cpu65816.Instruction{{tc.instruction, {Opcode: 0x60, Length: 1}}}
		fn := Inspect(Key{}, ir.RoutineFlow{Blocks: []ir.FlowBlock{block}}, raw, []bool{tc.hook})
		result := Analyze([]Routine{fn}, nil).Routines[0]
		if result.Fixed != nil || !slices.Contains(result.Unknown, tc.want) || MemoryOverlap(result.Effects, Effects{}) != "unknown" {
			t.Errorf("%s incorrectly closed: %+v", tc.name, result)
		}
	}
}

func TestLoopExitCosts(t *testing.T) {
	terms := []Term{
		{Next: []int{1}, Cost: Cost{Base: 9, DirectPage: 6}},
		{Next: []int{0, 2}, TakenEdge: new(2), Cost: Cost{Base: 18, Taken: 6}},
		{},
	}
	loop := Loop{Entries: []int{0}, Blocks: []int{0, 1}}
	loop.price(terms, nil)
	if !loop.TakenOnExit || loop.PerLap == nil || *loop.PerLap != (Cost{Base: 27, DirectPage: 6, Taken: 6}) {
		t.Fatalf("lost exit charge: %+v", loop)
	}
	loop.PerLap = nil
	terms[0].Next = []int{1, 2}
	loop.price(terms, nil)
	if loop.PerLap != nil {
		t.Fatal("side exit cannot be charged a full lap")
	}
}

func TestStraightEdges(t *testing.T) {
	for _, test := range []string{"safe", "interrupt", "alias", "cycle", "call", "merge", "mode", "resume"} {
		r := Routine{Terms: []Term{{Key: Key{PC: 1}, linear: true, Next: []int{1}}, {Key: Key{PC: 2}}, {Key: Key{PC: 3}}}}
		rs := []Routine{r}
		switch test {
		case "interrupt":
			r.Terms[1].local.ChangesI = true
		case "alias":
			rs = append(rs, Routine{Terms: []Term{{Key: Key{PC: 2}}}})
		case "cycle":
			rs[0].Loops = []Loop{{Blocks: []int{1}}}
		case "call":
			r.Terms[1].Call = &Key{PC: 7}
		case "merge":
			r.Terms[2].Next = []int{1}
		case "mode":
			r.Terms[0].X = 1
		case "resume":
			r.Terms[0].linear = false
		}
		markStraightEdges(rs)
		if p := r.Terms[1].StraightFrom; (p != nil) != (test == "safe") || p != nil && *p != 0 {
			t.Fatal(test, p)
		}
	}
}

func TestStackTrafficAndPointer(t *testing.T) {
	for _, c := range []struct {
		op          ir.Op
		read, write bool
		unknown     string
	}{
		{ir.PushReg{Reg: ir.A}, false, true, ""},
		{ir.PullReg{Reg: ir.X}, true, false, ""},
		{ir.PushEffectiveAddress{Seg: ir.SegRef{Kind: ir.AbsoluteBank}}, false, true, ""},
		{ir.Return{}, true, false, ""},
		{ir.Transfer{Source: ir.X, Destination: ir.S}, false, false, "stack-pointer"},
		{ir.Transfer{Source: ir.A, Destination: ir.S}, false, false, "stack-pointer"},
		{ir.Transfer{Source: ir.S, Destination: ir.X}, false, false, ""},
		{ir.PullReg{Reg: ir.PB}, false, false, "unmodeled-op"},
	} {
		var e Effects
		e.observe(c.op)
		if e.StackRead != c.read || e.StackWrite != c.write || slices.Contains(e.Unknown, c.unknown) != (c.unknown != "") {
			t.Errorf("%T%+v: %+v", c.op, c.op, e)
		}
	}
}
