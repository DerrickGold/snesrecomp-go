package codegen

import (
	"fmt"
	"strings"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// Exercise an actual multi-column family in C. The entry shape, WRAM
// offset, constant, and observable final PC must all follow the caller.
func TestSharedCallFamily(t *testing.T) {
	c := NewCompactCatalog()
	c.Semantic, _ = ParseSemanticOptions("shared-calls")
	var program strings.Builder
	program.WriteString(checkedCPU)
	program.WriteString(`
int main(void) {
    static uint8 mem[0x20000], empty[0x20000];
    DispatchEntry dst={.pc24=0x818000u};
    SrRowCallSite site={&dst,0x81a023u};
`)
	var first string
	for i, val := range []uint32{0x42, 0x10, 0xfb, 0x32} {
		m, x := uint8(i>>1), uint8(i&1)
		index := ir.X
		v := ir.Value{ID: 1}
		off, end := uint32(10+i), 0x818010+uint32(i)*3
		ret := ir.Return{}
		f := ir.RoutineFlow{Blocks: []ir.FlowBlock{
			{PC: 0x818000, M: m, X: x, Instructions: [][]ir.Op{
				{ir.ConstI{Width: 1, Value: val, Out: v}, ir.Write{Seg: ir.SegRef{Kind: ir.Direct, Index: &index, Offset: off}, Width: 1, Src: v}}},
				Exit: ir.FlowExit{Edges: []ir.FlowEdge{{Target: 1, PC: end, Kind: ir.FlowNext, M: m, X: x}}}},
			{PC: end, M: m, X: x, Instructions: [][]ir.Op{{ret}}, Exit: ir.FlowExit{Frame: ir.CallerFrame, Return: &ret}},
		}}
		s := f.CallProofFlow().SummarizeCalls(false)
		if s == nil || s.Graph == nil {
			t.Fatal("missing graph", m, x)
		}
		name := c.leafHelper(s)
		if i == 0 {
			first = name
		}
		fmt.Fprintf(&program, `
    for(int fail=0;fail<7;fail++) {
        CpuState s={0}, before;
        memset(mem,0,sizeof mem);
        s.ram=mem;s.S=0x1ff;s.X=3;s.m_flag=%d;s.x_flag=%d;s.D=0x1fff-3-%d;
        if(fail==1)s.D++;
        if(fail==2)s.m_flag^=1;
        if(fail==3)s.x_flag^=1;
        if(fail==4)s.S=2;
        g_tailcall_context_valid=fail==5;
        g_recomp_stack_top=fail==6?kRuntimeRecompStackCapacity:1;
        g_sr_current_guest_block=0;fallback=0;
        memcpy(&before,&s,sizeof s);
        int rc=%s(&s,s.S,&site);
        if(!fail) {
            assert(rc==-1 && !fallback && s.host_return_valid);
            assert(mem[0x1fff]==%d && mem[0x1fe]==0x25 && mem[0x1ff]==0xa0);
            assert(g_sr_current_guest_block==%d && s.S==0x1ff);
        } else {
            assert(rc==42 && fallback==1 && !memcmp(&s,&before,sizeof s));
            assert(!memcmp(mem,empty,sizeof mem) && !g_sr_current_guest_block);
        }
    }
`, m, x, off, name, val, end)
	}
	h, _ := c.Sources(nil)
	if !strings.Contains(h, "SHARED_CALL_MEMBERS 4\n") || !strings.Contains(h, "SHARED_CALL_FAMILIES 1\n") || !strings.Contains(h, "_data[];") {
		t.Fatal("no multi-column family", h)
	}
	h, _ = c.Sources(map[string]bool{first: true})
	if !strings.Contains(h, "SHARED_CALL_MEMBERS 0\n") || strings.Contains(h, "_data[];") {
		t.Fatal("unreferenced helpers retained", h)
	}
	compileLocality(t, c, program.String()+"return 0;}\n", false)
}

func TestSharedCallExit(t *testing.T) {
	c := NewCompactCatalog()
	c.Semantic, _ = ParseSemanticOptions("shared-calls")
	c.DirectRoutes = true
	ctx := NewContext()
	ctx.Compact, ctx.StripEntryNames = c, true
	pc, target := uint32(0x81810a), uint32(0x818210)
	op := ir.Call{SourcePC: &pc, Target: &target}
	ordinary := strings.Join(ctx.compactCall(op, target, "Stub"), "\n")
	c.LeafEffects = map[Variant]*ir.LeafSummary{{target, 0, 0}: {}}
	checked := strings.Join(ctx.compactCall(op, target, "Stub"), "\n")
	if checked == ordinary || !strings.Contains(ordinary, "sr_compact_propagate") || !strings.Contains(checked, "sr_compact_propagate") {
		t.Fatal("missing shared return path", ordinary, checked)
	}
	program := strings.Replace(checkedCPU, "return 42;", "return cpu->A ? -1 : 42;", 1)
	compileLocality(t, c, program+`
#define STUB(name) RecompReturn name(CpuState *cpu){ return (RecompReturn)0; }
STUB(Stub_M0X0) STUB(Stub_M0X1) STUB(Stub_M1X0) STUB(Stub_M1X1)
static int run(CpuState *cpu, int checked) {
    uint16 _entry_s=cpu->S;
    if (checked) { `+checked+` } else { `+ordinary+` }
    return -5;
}
int main(void) {
    static uint8 mem[0x20000];
    CpuState s={0};s.ram=mem;s.S=0x1ff;s.emulation=1;
    for(int i=0;i<2;i++){
        g_recomp_stack_top=3;s.A=1;
        assert(run(&s,i)==-5 && g_recomp_stack_top==3);
        s.A=0;
        assert(run(&s,i)==42 && g_recomp_stack_top==2);
    }
    s.emulation=0;
    assert(run(&s,1)==-5 && g_recomp_stack_top==2 && fallback==4);
    return 0;
}
`, false)
}
