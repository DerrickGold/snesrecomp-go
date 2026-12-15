package codegen

import (
	"strings"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
	"github.com/DerrickGold/snesrecomp-go/internal/ir/regions"
)

func TestScatterHelper(t *testing.T) {
	x, y, wide := ir.X, ir.Y, uint8(0)
	v, w, result := ir.Value{ID: 1}, ir.Value{ID: 2}, ir.Value{ID: 3}
	slot := ir.SegRef{Kind: ir.AbsoluteBank, Offset: 0x600}
	load := func(seg ir.SegRef, r ir.Reg) []ir.Op {
		return []ir.Op{ir.Read{Seg: seg, Width: 2, Out: v}, ir.WriteReg{Reg: r, Src: v}, ir.SetNZ{Src: v, Width: 2}}
	}
	store := func(seg ir.SegRef) []ir.Op {
		return []ir.Op{ir.ReadReg{Reg: ir.A, Out: v}, ir.Write{Seg: seg, Width: 2, Src: v}}
	}
	compare := func(value uint32) []ir.Op {
		return []ir.Op{ir.ConstI{Value: value, Width: 2, Out: v}, ir.ReadReg{Reg: ir.A, Out: w}, ir.Alu{Kind: ir.Compare, LHS: w, RHS: v, Width: 2}}
	}
	row := load(ir.SegRef{Kind: ir.AbsoluteBank, Index: &y}, ir.A)
	out := store(ir.SegRef{Kind: ir.AbsoluteBank, Offset: 0x400, Index: &x})
	key := func(pc uint32) ir.HandlerKey { return ir.HandlerKey{Address: pc} }
	donePC := uint32(0x9053)
	done := ir.Return{SourcePC: &donePC}
	loop := &regions.Unit{Key: key(0x9000), Blocks: []regions.Block{
		{Start: key(0x9000), Last: key(0x9008), Body: [][]ir.Op{row, store(ir.SegRef{Kind: ir.Direct, Offset: 8}), compare(0x1235), {ir.CondBranch{Flag: ir.C, TakeIf: 1}}},
			Exit: ir.FlowExit{Edges: []ir.FlowEdge{{Kind: ir.FlowNext, PC: 0x9020, Target: 1}, {Kind: ir.FlowTaken, PC: 0xa000, Target: -1}}}},
		{Start: key(0x9020), Last: key(0x904e), Body: [][]ir.Op{
			out, {ir.PushReg{Reg: x, StaticX: &wide}}, load(slot, x), store(ir.SegRef{Kind: ir.AbsoluteBank, Offset: 0x500, Index: &x}), {ir.PullReg{Reg: x, StaticX: &wide}},
			{ir.IncReg{Reg: x, Delta: 1}}, out, {ir.IncReg{Reg: x, Delta: 2}}, {ir.IncMem{Seg: slot, Width: 2, Delta: 1}},
			{ir.Transfer{Source: y, Destination: ir.A}}, {ir.SetFlag{Flag: ir.C}},
			{ir.ConstI{Value: 2, Width: 2, Out: v}, ir.ReadReg{Reg: ir.A, Out: w}, ir.Alu{Kind: ir.Add, LHS: w, RHS: v, Out: &result, Width: 2}, ir.WriteReg{Reg: ir.A, Src: result}},
			{ir.Transfer{Source: ir.A, Destination: y}}, row, compare(0x2345), {ir.CondBranch{Flag: ir.ZF, TakeIf: 1}}},
			Exit: ir.FlowExit{Edges: []ir.FlowEdge{{Kind: ir.FlowNext, PC: 0x9050, Target: 2}, {Kind: ir.FlowTaken, PC: donePC, Target: 3}}}},
		{Start: key(0x9050), Last: key(0x9050), Body: [][]ir.Op{{ir.Goto{}}}, Exit: ir.FlowExit{Edges: []ir.FlowEdge{{Kind: ir.FlowJump, PC: 0x9000, Target: 0}}}},
		{Start: key(donePC), Last: key(donePC), Body: [][]ir.Op{{done}}, Exit: ir.FlowExit{Frame: ir.CallerFrame, Return: &done}},
	}}
	g, err := regions.Discover([]*regions.Unit{loop})
	if err != nil {
		t.Fatal(err)
	}
	plans := g.AlgorithmPlans()[loop.Key]
	if len(plans) != 1 || plans[0].Scatter == nil {
		t.Fatalf("expected scatter plan, got %+v", plans)
	}
	c := NewCompactCatalog()
	name, err := c.RegionHelper(plans[0])
	if err != nil {
		t.Fatal(err)
	}
	src := strings.ReplaceAll(checkedCPU+`
static uint16 rows[]={0x345,0x346,0x2345};
static unsigned observed,reads,spans;
#if SNESRECOMP_ROM_PAGING && SNESRECOMP_HAS_ROM_SPAN
static unsigned fail_span;
int sr_bus_read_rom_span(uint8 bank,uint16 addr,void *dest,uint32 length){
    assert(bank==1 && addr>=0x9000 && addr<=0x9002 && !(addr&1) && length==4);
    if (++spans == fail_span) return 0;
    uint8 *out=dest;
    for (unsigned i=0;i<4;i++) {
        uint16 val=rows[(addr-0x9000+i)/2];
        out[i]=(uint8)(val >> (8*(i&1)));
    }
    return 1;
}
#endif
int sr_unobserved_wram(unsigned math){return !observed;}
uint16 cpu_read16(CpuState*c, uint8 bank,uint16 addr){
    assert(bank==1 && addr>=0x9000 && addr<=0x9004 && !(addr&1));
    reads++;
    return rows[(addr-0x9000)/2];
}
int main(void){
    static uint8 mem[0x20000],backup[0x20000];
    CpuState initial={.S=0x1000,.D=0x20,.DB=1,.X=30,.Y=0x9000,.P=0xc3,._flag_V=1,.ram=mem};
    mem[0x600]=2;
    memcpy(backup,mem,sizeof mem);
    for(int i=0;i<9;i++){
        CpuState c=initial;
        switch(i){
            case 0:c.S=0x602;break;
            case 1:c.D=0x400;break;
            case 2:c.X=254;break;
            case 3:c.Y=0xfffe;break;
            case 4:c.DB=0x7e;break;
            case 5:c._flag_D=1;break;
            case 6:c.m_flag=1;break;
            case 7:observed=1;break;
            case 8:observed=0;mem[0x600]=255;break;
        }
        CpuState before=c;
        assert(!SCATTER(&c,c.S) && !memcmp(&c,&before,sizeof c) && !reads && !spans);
        mem[0x600]=2;
        assert(!memcmp(mem,backup,sizeof mem));
    }
    CpuState c=initial;
    assert(SCATTER(&c,c.S));
    assert(c.X==36 && c.Y==0x9004 && c.A==0x2345 && c.P==0x40);
    assert(c._flag_Z && c._flag_C && !c._flag_N && !c._flag_V);
    assert(g_sr_current_guest_block==0x9020 && c.S==0x1000 && sr_read_wram16(&c,0xfff)==33);
    assert(sr_read_wram16(&c,0x28)==0x346 && sr_read_wram16(&c,0x600)==4);
    assert(mem[0x41e]==0x45 && mem[0x41f]==0x45 && mem[0x420]==3);
    assert(mem[0x502]==0x45 && mem[0x503]==0x46 && mem[0x504]==3);

#if SNESRECOMP_ROM_PAGING && SNESRECOMP_HAS_ROM_SPAN
    assert(spans==2 && !reads);
    memcpy(mem,backup,sizeof mem);
    c=initial;
    fail_span=spans+1;
    assert(!SCATTER(&c,c.S) && !memcmp(&c,&initial,sizeof c) && !memcmp(mem,backup,sizeof mem));
    fail_span=spans+2;
    assert(!SCATTER(&c,c.S) && c.X==33 && c.Y==0x9002 && c.A==0x346 && !reads);
    assert(sr_read_wram16(&c,0x600)==3 && sr_read_wram16(&c,0x28)==0x345);
#else
    assert(!spans && reads==4);
#endif
    /* The rejected row attempted a page store before its branch. It
       must remain entirely uncommitted for the ordinary branch path. */
    memcpy(mem,backup,sizeof mem);
    c=initial;
    rows[1]=0x8000;
    assert(!SCATTER(&c,c.S));
    assert(c.X==33 && c.Y==0x9002 && c.A==0x8000 && c.P==0xc0);
    assert(!c._flag_Z && c._flag_C && !c._flag_N && !c._flag_V);
    assert(g_sr_current_guest_block==0x9050 && sr_read_wram16(&c,0xfff)==30);
    assert(sr_read_wram16(&c,0x28)==0x345 && sr_read_wram16(&c,0x600)==3);
    memcpy(backup,mem,sizeof mem);
    CpuState before=c;
    assert(!SCATTER(&c,c.S) && !memcmp(&c,&before,sizeof c) && !memcmp(backup,mem,sizeof mem));
    return 0;
}
`, "SCATTER(", name+"(")
	for _, config := range []string{"", "#define SNESRECOMP_ROM_PAGING 1\n#define SNESRECOMP_HAS_ROM_SPAN 0\n", "#define SNESRECOMP_ROM_PAGING 1\n"} {
		for _, threaded := range []bool{false, true} {
			compileLocality(t, c, config+src, threaded)
		}
	}
}
