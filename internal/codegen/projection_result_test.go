package codegen

import (
	"strings"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

func TestProjectionResultMachineState(t *testing.T) {
	a, v, sum := ir.Value{ID: 4}, ir.Value{ID: 7}, ir.Value{ID: 9}
	x := ir.X
	port := ir.DSP1ProjectionRead{Read: ir.Read{Seg: ir.SegRef{Kind: ir.AbsoluteBank, Offset: 0x6000}, Width: 2, Out: v}}
	store := func(off uint32, index *ir.Reg) []ir.Op {
		return []ir.Op{ir.ReadReg{Reg: ir.A, Out: a}, ir.Write{Seg: ir.SegRef{Kind: ir.Direct, Offset: off, Index: index}, Width: 2, Src: a}}
	}
	flow := ir.RoutineFlow{Blocks: []ir.FlowBlock{
		{PC: 0x809000, Instructions: [][]ir.Op{
			{ir.ConstI{Value: 0x7fff, Width: 2, Out: v}, ir.WriteReg{Reg: ir.A, Width: 2, Src: v}, ir.SetNZ{Src: v, Width: 2}},
			{ir.ReadReg{Reg: ir.A, Out: a}, port, ir.Alu{Kind: ir.Add, LHS: a, RHS: v, Width: 2, Out: &sum}, ir.WriteReg{Reg: ir.A, Width: 2, Src: sum}},
			store(0x10, nil), store(0x20, &x),
			{port, ir.WriteReg{Reg: ir.A, Width: 2, Src: v}, ir.SetNZ{Src: v, Width: 2}},
			store(0x12, nil), store(0x22, &x),
		}, Exit: ir.FlowExit{Edges: []ir.FlowEdge{{Kind: ir.FlowNext, PC: 0x809020, Target: 1}}}},
		{PC: 0x809020},
	}}
	p := flow.ProjectionResult(0)
	if p == nil {
		t.Fatal("missing typed projection result")
	}
	c := NewCompactCatalog()
	helper := c.ProjectionResultHelper(p)
	if helper == "" {
		t.Fatal("cannot emit projection helper")
	}
	// The mock device checks the CPU *and* the preceding stores at each
	// consume. Rejection must not publish a trace, a flag or a partial write.
	program := checkedCPU + strings.ReplaceAll(`
static CpuState *expected;
static int observed, reads;
int sr_unobserved_wram(unsigned math) {assert(!math);return !observed;}
uint16 sr_dsp1_project06_read(CpuState *cpu,uint8 bank,uint16 addr,unsigned width) {
    assert(cpu==expected && bank==cpu->DB && addr==0x6000 && width==2);
    assert(g_sr_current_guest_block==0x809000);
    assert(reads<2);
    if (reads++==0) {
        assert(cpu->A==0x7fff && !cpu->_flag_N && !cpu->_flag_Z && cpu->_flag_C && !(cpu->P&0x82));
        return 0;
    }
    assert(cpu->A==0x8000 && cpu->_flag_N && !cpu->_flag_Z && !cpu->_flag_C && cpu->_flag_V);
    assert(cpu->ram[0x12]==0 && cpu->ram[0x13]==0x80);
    assert(cpu->ram[0x1ffc]==0 && cpu->ram[0x1ffd]==0x80);
    return 0;
}
int main(void) {
    static uint8 ram[0x20000];
    for(int i=0;i<9;i++){
        CpuState c={0};
        expected=&c;
        c.X=0x1fda; c.D=2; c.DB=0x80; c.P=0x80; c._flag_N=c._flag_C=1;
        c.ram=ram; reads=0; observed=i==1; g_sr_current_guest_block=0;
        memset(ram,0x55,sizeof ram);
        if(i==2) c.X++;
        if(i==3) c.D++;
        if(i==4) c.DB=0x20;
        if(i==5) c._flag_D=1;
        if(i==6) c.emulation=1;
        if(i==7) c.x_flag=1;
        if(i==8) c.m_flag=1;
        CpuState original; memcpy(&original,&c,sizeof c);
        assert(HELPER(&c)==(i==0));
        if(i) {
            assert(!reads && !g_sr_current_guest_block && !memcmp(&original,&c,sizeof c));
            for(unsigned j=0;j<sizeof ram;j++) assert(ram[j]==0x55);
        }else {
            assert(reads==2 && !c.A && c._flag_Z && !c._flag_N && c._flag_V && !c._flag_C && (c.P&0x82)==2);
            assert(!ram[0x14] && !ram[0x15] && !ram[0x1ffe] && !ram[0x1fff]);
        }
    }
    return 0;
}
`, "HELPER", helper)
	compileLocality(t, c, program, false)
}
