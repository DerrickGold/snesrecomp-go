package codegen

import (
	"strings"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
	"github.com/DerrickGold/snesrecomp-go/internal/ir/regions"
)

func TestRecoveryGeneratedCode(t *testing.T) {
	c := NewCompactCatalog()
	c.Semantic.RegionState = true
	x := ir.X
	inc := func(delta int) []ir.Op { return []ir.Op{ir.IncReg{Reg: x, Delta: delta}} }
	bump := func(offset uint32, index *ir.Reg) []ir.Op {
		return []ir.Op{ir.IncMem{Seg: ir.SegRef{Kind: ir.Direct, Offset: offset, Index: index}, Width: 1, Delta: 1}}
	}
	emit := func(p *regions.StatePlan) string {
		p.Root.Address, p.End.Address = 0x8000, 0x8010
		p.Inputs = ir.ChangedX | ir.ChangedP | ir.ChangedN | ir.ChangedZ | ir.ChangedC
		p.Outputs = p.Inputs
		for i := range p.Blocks {
			p.Blocks[i].Widths = make([]uint8, len(p.Blocks[i].Body))
		}
		p.PlanAddresses()
		name, err := c.RegionHelper(p)
		if err != nil {
			t.Fatal(err)
		}
		return name + "("
	}
	// Even when a callee aborts after a store and writes to the guest
	// stack, effects before the caller checkpoint must survive exactly once.
	call := &regions.StatePlan{Recovery: &regions.RecoveryPlan{Restarts: map[int]int{1: 2}}, MaxDepth: 1,
		Exits: make([]regions.StateExit, 3), StackBytes: 2, UndoWords: 2,
		Blocks: []regions.StateNode{
			{Body: [][]ir.Op{inc(1), bump(0x60, nil)}, Next: 1, Taken: regions.Leave - 2, Branch: &ir.CondBranch{Flag: ir.C, TakeIf: 1}},
			{Body: [][]ir.Op{inc(1)}, PC: 0x8004, Last: 0x8005, CallBytes: 2, Next: 2},
			{Body: [][]ir.Op{bump(0x61, nil)}, Depth: 1, StackIn: 2, StackOut: 2, Branch: &ir.CondBranch{Flag: ir.ZF, TakeIf: 0}, Taken: regions.Retry, Next: 3},
			{Return: true, Depth: 1, StackIn: 2, StackOut: 2, Next: regions.Leave},
		}}
	affine := func(delta int, narrow uint8, next int) *regions.StatePlan {
		return &regions.StatePlan{Root: ir.HandlerKey{X: narrow}, Recovery: &regions.RecoveryPlan{}, UndoWords: 1,
			Blocks: []regions.StateNode{{Body: [][]ir.Op{inc(delta), bump(0, &x)}, Next: next}}}
	}
	loop := affine(1, 0, 0)
	up, down := affine(1, 1, regions.Leave), affine(-1, 1, regions.Leave)
	src := strings.NewReplacer("CALL(", emit(call), "LOOP(", emit(loop), "UP(", emit(up), "DOWN(", emit(down)).Replace(checkedCPU + `
int sr_unobserved_wram(unsigned math) { return 1; }
int main(void) {
    static uint8 mem[0x20000];
    CpuState cpu={.ram=mem,.S=0x1ff,.X=4};
    mem[0x1ff]=0xaa; mem[0x1fe]=0xbb;
    assert(CALL(&cpu,cpu.S)==2);
    assert(cpu.X==5 && mem[0x60]==1 && !mem[0x61] && !cpu.host_return_valid);
    assert(mem[0x1ff]==0xaa && mem[0x1fe]==0xbb);
    cpu._flag_C=1;
    assert(CALL(&cpu,cpu.S)==3);
    assert(cpu.X==6 && mem[0x60]==2 && !mem[0x61] && !cpu.host_return_valid);
    cpu._flag_C=0; mem[0x61]=0xff;
    assert(CALL(&cpu,cpu.S)==1);
    assert(cpu.X==8 && mem[0x60]==3 && !mem[0x61] && cpu.host_return_valid);
    assert(mem[0x1ff]==0x80 && mem[0x1fe]==7);
    cpu.X=0x1ffd;
    assert(!LOOP(&cpu,cpu.S));
    assert(cpu.X==0x1fff && mem[0x1ffe]==1 && mem[0x1fff]==1 && mem[0x2000]==0);
    cpu.X=0xffff;
    assert(!LOOP(&cpu,cpu.S) && cpu.X==0xffff && !mem[0]);
    cpu.x_flag=1; cpu.X=255;
    assert(!UP(&cpu,cpu.S) && cpu.X==255 && !mem[0]);
    cpu.X=0;
    assert(!DOWN(&cpu,cpu.S) && !cpu.X && !mem[255]);
    assert(UP(&cpu,cpu.S)==1 && cpu.X==1 && mem[1]==1);
    assert(DOWN(&cpu,cpu.S)==1 && !cpu.X && mem[0]==1);
    return 0;
}`)
	if !loop.Addresses.Affine || len(loop.Addresses.Iteration) != 1 || !up.Addresses.NoRetry || !down.Addresses.NoRetry {
		t.Fatal("missing preflight")
	}
	gates := 0
	for name := range c.helpers {
		if strings.HasPrefix(name, "sr_compact_region_gate_") {
			gates++
		}
	}
	if gates != 3 {
		t.Fatalf("expected 3 machine contracts for 4 regions, got %d", gates)
	}
	for _, threaded := range []bool{false, true} {
		compileLocality(t, c, src, threaded)
	}
}

func TestFilteredCompactDependencies(t *testing.T) {
	c := NewCompactCatalog()
	leaf := c.helper("region_gate", "int", "void", "    return 1;")
	unused := c.helper("region_gate", "int", "void", "    return 2;")
	middle := c.helper("region_state", "int", "void", "    return "+leaf+"();", leaf)
	root := c.helper("region_state", "int", "void", "    return "+middle+"();", middle)
	live := map[string]bool{root: true}
	h, s := c.Sources(live)
	if len(live) != 1 || strings.Contains(h, unused) || strings.Contains(s, unused) {
		t.Fatal("retained unrelated support or mutated caller roots")
	}
	for _, name := range []string{root, middle, leaf} {
		if !strings.Contains(h, "int "+name+"(") || strings.Count(s, "NOINLINE int "+name+"(") != 1 {
			t.Fatalf("lost dependency %s", name)
		}
	}
}

// Exercise both sides of the ROM window through the full 16-bit index
// domain. The early RAM update must not run on a rejected later access.
func TestRegionDisplacementPreflight(t *testing.T) {
	c := NewCompactCatalog()
	c.Semantic.RegionState = true
	y := ir.Y
	k, l, r, v := ir.Value{ID: 1}, ir.Value{ID: 2}, ir.Value{ID: 3}, ir.Value{ID: 4}
	body := [][]ir.Op{
		{ir.IncMem{Seg: ir.SegRef{Kind: ir.Direct, Offset: 0x30}, Width: 1, Delta: 1}},
		{ir.Transfer{Source: y, Destination: ir.A}},
		{ir.SetFlag{Flag: ir.C, Value: 0}},
		{ir.ConstI{Value: 6, Width: 2, Out: k}, ir.ReadReg{Reg: ir.A, Out: l}, ir.Alu{Kind: ir.Add, LHS: l, RHS: k, Width: 2, Out: &r}, ir.WriteReg{Reg: ir.A, Src: r}},
		{ir.Transfer{Source: ir.A, Destination: y}},
		{ir.Read{Seg: ir.SegRef{Kind: ir.AbsoluteBank, Index: &y}, Width: 2, Out: v}, ir.WriteReg{Reg: ir.A, Src: v}},
	}
	p := &regions.StatePlan{Recovery: &regions.RecoveryPlan{}, Binary: true, CheckDB: true,
		Inputs: ir.ChangedY | ir.ChangedP, Outputs: ir.ChangedY | ir.ChangedA, UndoWords: 1,
		Blocks: []regions.StateNode{{Next: regions.Leave, Body: body, Widths: make([]uint8, len(body))}}}
	p.PlanAddresses()
	if !p.Addresses.NoRetry || !p.Addresses.Access(0, 5, 0).BusRead {
		t.Fatal(p.Addresses)
	}
	name, err := c.RegionHelper(p)
	if err != nil {
		t.Fatal(err)
	}
	src := strings.ReplaceAll(checkedCPU+`
int sr_unobserved_wram(unsigned math){ return 1; }
static unsigned reads;
uint16 cpu_read16(CpuState *cpu, uint8 bank, uint16 a) {
    assert(bank==0x80 && (a<0x1fff || (a>=0x8000 && a<0xffff)));
    reads++;
    return (uint16)(a ^ 0xa55a);
}
int main(void){
    static uint8 mem[0x20000];
    CpuState cpu={.DB=0x80,.ram=mem,.S=0x1ff};
    for (unsigned i=0; i<65536; i++) {
        unsigned addr=i+6;
        int ok=addr<0x1fff || (addr>=0x8000 && addr<0xffff);
        reads=mem[0x30]=0; cpu.Y=i; cpu.A=0xdeed;
        assert(STREAM(&cpu,cpu.S)==ok);
        assert(mem[0x30]==ok && reads==ok && cpu.Y==(ok ? addr : i));
        assert(cpu.A==(ok ? (addr^0xa55a) : 0xdeed));
    }
    reads=mem[0x30]=0; cpu.Y=0x8000; cpu._flag_D=1;
    assert(!STREAM(&cpu,cpu.S) && !mem[0x30] && !reads);
    return 0;
}
`, "STREAM(", name+"(")
	for _, threaded := range []bool{false, true} {
		compileLocality(t, c, src, threaded)
	}
}
