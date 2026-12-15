package codegen

import (
	"strings"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
	"github.com/DerrickGold/snesrecomp-go/internal/ir/regions"
)

func TestTraversalFlags(t *testing.T) {
	for _, flag := range []string{"region-exits", "region-traversal", "region-lookups", "region-memory"} {
		o, err := ParseSemanticOptions(flag)
		if err != nil || !o.RegionState || !o.RegionExits || !o.RegionAddresses || o.RegionTraversal != (flag != "region-exits") || o.RegionLookups != (flag == "region-lookups" || flag == "region-memory") || o.RegionMemory != (flag == "region-memory") {
			t.Fatalf("%s: %+v %v", flag, o, err)
		}
	}
}

func TestTraversalMapperAndStack(t *testing.T) {
	key := func(pc uint32) ir.HandlerKey { return ir.HandlerKey{Address: pc} }
	pc, target, ret := uint32(0x8000), uint32(0x9000), uint32(0x9007)
	call := ir.Call{SourcePC: &pc, Target: &target}
	done := ir.Return{SourcePC: &ret}
	x, v := ir.X, ir.Value{ID: 1}
	loop := &regions.Unit{Key: key(pc), Blocks: []regions.Block{
		{Start: key(pc), Last: key(pc), Body: [][]ir.Op{{call}}, Exit: ir.FlowExit{Frame: ir.CalleeFrame, Call: &call, Edges: []ir.FlowEdge{{Kind: ir.FlowResume, PC: pc + 3, Target: 1}}}},
		{Start: key(pc + 3), Last: key(pc + 4), Body: [][]ir.Op{{ir.IncReg{Reg: ir.X, Delta: 1}}, {ir.CondBranch{Flag: ir.ZF, TakeIf: 0}}}, Exit: ir.FlowExit{Edges: []ir.FlowEdge{{Kind: ir.FlowNext, PC: pc + 6, Target: 2}, {Kind: ir.FlowTaken, PC: pc, Target: 0}}}},
		{Start: key(pc + 6), Last: key(pc + 6), Body: [][]ir.Op{{done}}, Exit: ir.FlowExit{Frame: ir.CallerFrame, Return: &done}},
	}}
	leaf := &regions.Unit{Key: key(target), Blocks: []regions.Block{
		{Start: key(target), Last: key(ret), Body: [][]ir.Op{
			{ir.Read{Seg: ir.SegRef{Kind: ir.AbsoluteBank, Index: &x, Offset: 0xfffc}, Width: 2, Out: v}, ir.WriteReg{Reg: ir.A, Src: v}, ir.SetNZ{Src: v, Width: 2}},
			{ir.ReadReg{Reg: ir.A, Out: v}, ir.Write{Seg: ir.SegRef{Kind: ir.Direct, Offset: 4}, Width: 2, Src: v}},
			{done}}, Exit: ir.FlowExit{Frame: ir.CallerFrame, Return: &done}},
	}}
	g, err := regions.Discover([]*regions.Unit{loop, leaf})
	if err != nil {
		t.Fatal(err)
	}
	plans := g.TraversalPlans(false)[loop.Key]
	if len(plans) != 1 || plans[0].Traversal == nil || len(plans[0].Traversal.Iteration) != 1 {
		t.Fatalf("no dynamic bounds: %+v", g.Loops)
	}
	c := NewCompactCatalog()
	name, err := c.RegionHelper(plans[0])
	if err != nil {
		t.Fatal(err)
	}
	src := strings.ReplaceAll(checkedCPU+`
static int reads;
int sr_unobserved_wram(unsigned math) { return 1; }
uint16 cpu_read16(CpuState *cpu, uint8 bank, uint16 addr) {
    assert(bank==0x81 && addr==0xfffc+reads); ++reads; return 0xab00+reads;
}
int main(void) {
    static uint8 mem[0x20000], prior[0x20000];
    CpuState c={.S=0x1ff,.ram=mem,.DB=0x81,.X=3};
    CpuState before=c;
    assert(!EXEC(&c,c.S) && !memcmp(&before,&c,sizeof c));
    assert(!reads && !memcmp(mem,prior,sizeof mem));
    c.X=0; c.D=0x1fa;
    assert(!EXEC(&c,c.S) && !reads && !memcmp(mem,prior,sizeof mem));
    c.D=0;
    /* The next header at X=3 cannot read a whole word. Resume with
       three committed iterations and no repeated mapper access. */
    assert(!EXEC(&c,c.S) && reads==3 && c.X==3 && c.A==0xab03);
    assert(mem[4]==3 && mem[5]==0xab && mem[0x1ff]==0x80 && mem[0x1fe]==2);
    c.X=2; c.DB=0x7f;
    mem[0x1fffe]=0x45; mem[0x1ffff]=0x23;
    assert(!EXEC(&c,c.S) && reads==3 && c.A==0x2345 && c.X==3);
    c.X=2; c.DB=0x7e; mem[0xfffe]=0x99;
    assert(!EXEC(&c,c.S) && reads==3 && c.A==0x99 && c.X==3);
    return 0;
}`, "EXEC(", name+"(")
	for _, threaded := range []bool{false, true} {
		compileLocality(t, c, src, threaded)
	}
}

func TestLookupChainBankCarry(t *testing.T) {
	v := ir.Value{ID: 1}
	y := ir.Y
	p := &regions.LookupPlan{LookupChain: regions.LookupChain{Bank: 0x7f, ExitDB: 0x82, DPBytes: 4},
		FinalPC: 0x8160, Guards: []uint32{3}, Blocks: []regions.LookupBlock{{Next: -1, Taken: -1, Body: [][]ir.Op{
			{ir.RepFlags{Mask: 0x30}},
			{ir.Read{Seg: ir.SegRef{Kind: ir.Direct, Offset: 2}, Width: 2, Out: v}, ir.WriteReg{Reg: y, Src: v}},
			{ir.Read{Seg: ir.SegRef{Kind: ir.DPIndirect, Index: &y}, Width: 2, Out: v}, ir.WriteReg{Reg: ir.A, Src: v}},
			{ir.SepFlags{Mask: 0x10}},
		}}}}
	c := NewCompactCatalog()
	name, err := c.LookupHelper(p)
	if err != nil {
		t.Fatal(err)
	}
	src := strings.ReplaceAll(checkedCPU+`
static int observed;
int sr_unobserved_wram(unsigned math){return !observed;}
int main(void){
    static uint8 mem[0x20000], backup[0x20000];
    CpuState c={.ram=mem,.S=0x1ff,.DB=0x99,.D=0x20,.X=0x4567,._flag_C=1};
    mem[0x20]=mem[0x21]=255; mem[0x23]=0x20;
    mem[0x1ffff]=0x11; mem[0]=0x22;
    memcpy(backup,mem,sizeof mem);
    CpuState before=c;
    assert(!EXEC(&c) && !memcmp(&before,&c,sizeof c) && !memcmp(mem,backup,sizeof mem));
    mem[0x23]=0; observed=1; assert(!EXEC(&c)); observed=0;
    c._flag_D=1; assert(!EXEC(&c)); c._flag_D=0;
    c.D=0x1fd; assert(!EXEC(&c)); c.D=0x20;
    assert(EXEC(&c) && c.X==0x67 && c.A==0x2211 && c._flag_C && c.P==1 && c.DB==0x82);
    assert(c.S==0x1ff && mem[0x1ff]==1 && mem[0x1fe]==0x82 && mem[0x1fd]==0x7f);
    assert(g_sr_current_guest_block==0x8160);
    return 0;
}`, "EXEC(", name+"(")
	for _, threaded := range []bool{false, true} {
		compileLocality(t, c, src, threaded)
	}
}
