package codegen

import (
	"fmt"
	"strings"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// Use nonsequential original labels so a resume by node ordinal cannot pass.
// The increment is observable exactly once even if a later check fails.
func threadedPrefixFlow(m, x uint8) ir.RoutineFlow {
	f := ir.RoutineFlow{Entry: 2, Blocks: make([]ir.FlowBlock, 5)}
	for i := range f.Blocks {
		f.Blocks[i] = ir.FlowBlock{PC: 0x818000 + uint32(16*i), M: m, X: x}
	}
	edge := func(target int, kind ir.EdgeKind) ir.FlowEdge {
		return ir.FlowEdge{Kind: kind, Target: target, PC: f.Blocks[target].PC, M: m, X: x}
	}
	v, k, sum := ir.Value{ID: 7}, ir.Value{ID: 3}, ir.Value{ID: 13}
	rx, ry := ir.X, ir.Y
	aw, xw := 2-int(m), 2-int(x)
	f.Blocks[2].Instructions = [][]ir.Op{
		{ir.IncMem{Seg: ir.SegRef{Kind: ir.Direct, Offset: 1}, Width: aw, Delta: 1}},
		{ir.IncReg{Reg: ir.Y, Delta: 1}},
	}
	f.Blocks[2].Exit.Edges = []ir.FlowEdge{edge(4, ir.FlowNext)}
	f.Blocks[4].Instructions = [][]ir.Op{
		{ir.Read{Seg: ir.SegRef{Kind: ir.Direct, Offset: 3}, Width: xw, Out: v}, ir.WriteReg{Reg: ir.X, Src: v}, ir.SetNZ{Src: v, Width: xw}},
		{ir.Read{Seg: ir.SegRef{Kind: ir.AbsoluteBank, Offset: 0x1ffd, Index: &rx}, Width: aw, Out: v}, ir.WriteReg{Reg: ir.A, Src: v}, ir.SetNZ{Src: v, Width: aw}},
		{ir.CondBranch{Flag: ir.ZF, TakeIf: 1}},
	}
	f.Blocks[4].Exit.Edges = []ir.FlowEdge{edge(1, ir.FlowNext), edge(3, ir.FlowTaken)}
	f.Blocks[1].Instructions = [][]ir.Op{
		{ir.ReadReg{Reg: ir.A, Out: v}, ir.Write{Seg: ir.SegRef{Kind: ir.Direct, Offset: 6}, Src: v, Width: aw}},
		{ir.ReadReg{Reg: ir.A, Out: v}, ir.ConstI{Value: 1, Width: aw, Out: k}, ir.Alu{Kind: ir.Add, Width: aw, LHS: v, RHS: k, Out: &sum}, ir.WriteReg{Reg: ir.A, Src: sum}},
		{ir.ReadReg{Reg: ir.A, Out: v}, ir.Write{Seg: ir.SegRef{Kind: ir.AbsoluteBank, Offset: 0x1fec, Index: &ry}, Src: v, Width: aw}},
	}
	f.Blocks[1].Exit.Edges = []ir.FlowEdge{edge(0, ir.FlowNext)}
	return f
}

func TestThreadedPrefixMachineState(t *testing.T) {
	c := NewCompactCatalog()
	var checks strings.Builder
	for mode := range uint8(4) {
		m, x := mode>>1, mode&1
		p := threadedPrefixFlow(m, x).ThreadedPrefix()
		if p == nil || !p.Binary || len(p.Nodes) != 3 || !p.Nodes[0].Preflight || p.Nodes[1].Preflight || !p.Nodes[2].Preflight {
			t.Fatalf("M%dX%d: missing the mixed guard paths %+v", m, x, p)
		}
		name := c.ThreadedPrefixHelper(p, m, x)
		if name == "" {
			t.Fatalf("M%dX%d: no helper", m, x)
		}
		fmt.Fprintf(&checks, "test(%d, %s);\n", mode, name)
	}
	program := checkedCPU + `
#include <stdio.h>
static int observed;
int sr_unobserved_wram(unsigned math) { assert(!math); return !observed; }

static void test(int mode, int (*fn)(CpuState *)) {
    static uint8 ram[0x20000], expected[0x20000];
    enum { success, taken, bad_index, bad_bank, bad_store, watch, decimal, wrong_m, wrong_x, emulation, bad_d, high_x };
    for (int scenario=success; scenario<=high_x; ++scenario) {
        if (scenario==high_x && !(mode&1)) continue;
        memset(ram,0x5e,sizeof ram);
        ram[1]=0xff; ram[2]=1;
        ram[3]=1; ram[4]=0;
        ram[0x1ffe]=0xff; ram[0x1fff]=0x7f;
        CpuState c={0};
        c.ram=ram; c.m_flag=mode>>1; c.x_flag=mode&1;
        c.A=0xabcd; c.X=5; c.Y=7; c._flag_Z=1; c.P=(mode<<4)|2;
        observed=scenario==watch;
        if (scenario==taken) ram[0x1ffe]=ram[0x1fff]=0;
        if (scenario==bad_index) ram[3]=ram[4]=0x80;
        if (scenario==bad_bank) c.DB=0x40;
        if (scenario==bad_store) c.Y=18+c.m_flag;
        if (scenario==decimal) c._flag_D=1;
        if (scenario==wrong_m) c.m_flag^=1;
        if (scenario==wrong_x) c.x_flag^=1;
        if (scenario==emulation) c.emulation=1;
        if (scenario==bad_d) c.D=0x1fff;
        if (scenario==high_x) c.X=0x105;
        g_sr_current_guest_block=0;
        CpuState want; memcpy(&want,&c,sizeof c);
        memcpy(expected,ram,sizeof ram);
        int resume=2;
        uint32 last=0;
        if (scenario<watch) {
            // A rejected indexed read discards LDX and its flags, while
            // preserving the earlier INC and INY.
            expected[1]=0;
            if (!want.m_flag) expected[2]=2;
            ++want.Y; want._flag_Z=0;
            resume=4; last=0x818020;
        }
        if (scenario==success || scenario==taken || scenario==bad_store) {
            // LDA updates both packed P and scalar NZ. A final store
            // crossing the mirror boundary must cancel even the first STA.
            want.X=1;
            want.A=want.m_flag ? 0xabff : 0x7fff;
            want._flag_N=want.m_flag;
            want.P=(mode<<4)|(want.m_flag ? 0x80 : 0);
            resume=1; last=0x818040;
        }
        if (scenario==taken) {
            want.A=want.m_flag ? 0xab00 : 0;
            want._flag_Z=1; want._flag_N=0; want.P=(mode<<4)|2;
            resume=3;
        }
        if (scenario==success) {
            expected[6]=0xff; expected[0x1ff4]=0;
            if (!want.m_flag) { expected[7]=0x7f; expected[0x1ff5]=0x80; }
            want.A=want.m_flag ? 0xab00 : 0x8000;
            want._flag_C=want._flag_Z=want.m_flag;
            want._flag_V=want._flag_N=!want.m_flag;
            resume=0; last=0x818010;
        }
        fprintf(stderr,"mode %d scenario %d\n",mode,scenario);
        assert(fn(&c)==resume);
        assert(g_sr_current_guest_block==last);
        assert(!memcmp(&c,&want,sizeof c));
        assert(!memcmp(ram,expected,sizeof ram));
    }
}
int main(void) {
` + checks.String() + "return 0;\n}"
	for _, threaded := range []bool{false, true} {
		compileLocality(t, c, program, threaded)
	}
}
