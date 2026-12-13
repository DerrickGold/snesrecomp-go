package codegen

import (
	"fmt"
	"strings"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

func TestCallbackMachineState(t *testing.T) {
	c := NewCompactCatalog()
	var checks strings.Builder
	for mode := 0; mode < 4; mode++ {
		m, x := uint8(mode>>1), uint8(mode&1)
		pc, tab := uint32(0x818100), uint16(0x1234)
		y := ir.Y
		v := ir.Value{ID: 37}
		width := 2 - int(m)
		// Test an early exit, a store followed by an indexed read, and a
		// callback which can replace all inputs used on the next iteration.
		left := [][]ir.Op{{ir.IncReg{Reg: ir.X, Delta: -1}}}
		right := [][]ir.Op{
			{ir.ReadReg{Reg: ir.A, Out: v}, ir.Write{Seg: ir.SegRef{Kind: ir.Direct, Offset: 7}, Src: v, Width: width}},
			{ir.Read{Seg: ir.SegRef{Kind: ir.AbsoluteBank, Offset: 0x1ffe, Index: &y}, Width: 2, Out: v}, ir.WriteReg{Reg: ir.A, Src: v, Width: 2}},
		}
		guards := ir.WRAMBlock{CheckDB: true, Guards: []ir.WRAMGuard{{Direct: true, Limit: uint32(0x2000 - 7 - width)}, {Index: ir.Y, Limit: 0}}}
		plan := ir.PlanRegionState([]ir.StateBlock{{Body: left, Flag: ir.ZF, Next: []int{1}}, {Body: right, Guards: guards.Guards}}, false)
		p := &ir.CallbackLoop{M: m, X: x, State: plan, Nodes: []ir.CallbackNode{
			{PC: pc - 2, Body: left, Preflight: true, Branch: &ir.CondBranch{Flag: ir.ZF, TakeIf: 1}, Next: []int{1, -1}},
			{PC: pc, Body: right, Preflight: true, Memory: guards, Call: &ir.Call{Indirect: true, SourcePC: &pc, TableBase: &tab}, Resume: [4]int{-2, -3, -4, -5}},
		}}
		p.Nodes[1].Resume[mode] = 0
		name := c.CallbackHelper(p)
		if name == "" {
			t.Fatal("unavailable callback")
		}
		v.ID = 200
		right[0] = []ir.Op{ir.ReadReg{Reg: ir.A, Out: v}, ir.Write{Seg: ir.SegRef{Kind: ir.Direct, Offset: 7}, Src: v, Width: width}}
		if c.CallbackHelper(p) != name {
			t.Fatal("temporary identities leaked into helper")
		}
		fmt.Fprintf(&checks, "test(%d, %s);\n", mode, name)
	}
	program := checkedCPU + `
static int calls, scenario;
int sr_call_indexed(CpuState *c, uint16 entry, uint32 pc, uint16 table) {
    ++calls;
    assert(entry==0x1ff && pc==0x818100 && table==0x1234);
    assert(g_sr_current_guest_block==pc && c->A==0x1234 && !c->_flag_Z && c->X);
    c->A=0xc100+calls;
    c->D=16*calls;
    if(scenario==1)c->DB=0x40;
    if(scenario==2)c->Y=1;
    if(scenario==3)c->x_flag^=1;
    if(scenario==4)return 0x4001;
    if(scenario==5)c->X=3;
    return -1;
}
static void test(int mode,int (*fn)(CpuState*,uint16)) {
    static uint8 ram[0x20000];
    for(scenario=0;scenario<=7;scenario++){
        memset(ram,0,sizeof ram);
        ram[0x1ffe]=0x34;ram[0x1fff]=0x12;
        CpuState c={0};c.ram=ram;c.m_flag=mode>>1;c.x_flag=mode&1;c.X=3;c.A=0xabcd;
        if(scenario==6)c.Y=1;
        if(scenario==7)c.D=0x1ff9;
        CpuState original;memcpy(&original,&c,sizeof c);
        calls=0;
        int exit=fn(&c,0x1ff);
        if(scenario>=6) {
            assert(exit==-1 && !calls && !memcmp(&c,&original,sizeof c) && !ram[7] && !ram[0x2000]);
            continue;
        }
        assert(ram[7]==0xcd && ram[8]==((mode&2)?0:0xab));
        if(scenario==0) {
            assert(exit==-2 && calls==2 && !c.X && c._flag_Z && c.A==0xc102 && ram[23]==1);
            assert(g_sr_current_guest_block==0x8180fe);
        }else if(scenario==5){
            assert(exit==-1 && calls==32 && c.X==3 && c.A==0xc120);
        }else{
            assert(calls==1 && c.X==2 && c.A==0xc101 && ram[23]==0);
            assert(exit==(scenario==3?-3-(mode^1):scenario==4?0x4001:-1));
        }
    }
}
int main(void){
` + checks.String() + "return 0;\n}"
	for _, threaded := range []bool{false, true} {
		compileLocality(t, c, program, threaded)
	}
}

func TestCallbackPassSelection(t *testing.T) {
	for _, name := range []string{"", "shared-calls", "callbacks"} {
		o, err := ParseSemanticOptions(name)
		if err != nil || o.Callbacks != (name == "callbacks") || o.Callbacks && (!o.Nested || !o.SharedCalls || !o.Proofs) {
			t.Fatalf("unexpected options %q %+v %v", name, o, err)
		}
	}
}
