package codegen

import (
	"fmt"
	"strings"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

func sentinelFixture(m, x uint8) ir.RoutineFlow {
	w := 2 - int(m)
	src, dst := ir.X, ir.Y
	a, b := ir.Value{ID: 1}, ir.Value{ID: 2}
	ret := ir.Return{}
	edge := func(i int, kind ir.EdgeKind) ir.FlowEdge {
		return ir.FlowEdge{Target: i, PC: 0x818100 + uint32(i), Kind: kind, M: m, X: x}
	}
	return ir.RoutineFlow{ComposedScalars: true, Blocks: []ir.FlowBlock{
		{PC: 0x818100, M: m, X: x, Instructions: [][]ir.Op{
			{ir.Read{Seg: ir.SegRef{Kind: ir.AbsoluteBank, Index: &src}, Width: w, Out: a}, ir.WriteReg{Reg: ir.A, Src: a}, ir.SetNZ{Src: a, Width: w}},
			{ir.ConstI{Value: 1<<uint(8*w) - 1, Width: w, Out: b}, ir.ReadReg{Reg: ir.A, Out: a}, ir.Alu{Kind: ir.Compare, LHS: a, RHS: b, Width: w}},
			{ir.CondBranch{Flag: ir.ZF, TakeIf: 1}}}, Exit: ir.FlowExit{Edges: []ir.FlowEdge{edge(1, ir.FlowNext), edge(2, ir.FlowTaken)}}},
		{PC: 0x818101, M: m, X: x, Instructions: [][]ir.Op{
			{ir.ReadReg{Reg: ir.A, Out: a}, ir.Write{Seg: ir.SegRef{Kind: ir.AbsoluteBank, Index: &dst}, Width: w, Src: a}},
			{ir.IncReg{Reg: src, Delta: w}}, {ir.IncReg{Reg: dst, Delta: w}}, {ir.Goto{}}}, Exit: ir.FlowExit{Edges: []ir.FlowEdge{edge(0, ir.FlowJump)}}},
		{PC: 0x818102, M: m, X: x, Instructions: [][]ir.Op{{ret}}, Exit: ir.FlowExit{Frame: ir.CallerFrame, Return: &ret}},
	}}
}

// Compare against the ordinary operations, including stale packed P.
// Simulate both guest return images. A failed guard after either push
// must restore every byte and leave the original state for sr_call_row.
func TestProofCopyExecution(t *testing.T) {
	for _, mode := range []string{"proofs", "shared-calls"} {
		t.Run(mode, func(t *testing.T) { checkProofCopyExecution(t, mode) })
	}
}

func checkProofCopyExecution(t *testing.T, mode string) {
	c := NewCompactCatalog()
	c.Semantic, _ = ParseSemanticOptions(mode)
	var program strings.Builder
	program.WriteString(checkedCPU)
	for m := uint8(0); m < 2; m++ {
		for x := uint8(0); x < 2; x++ {
			f := sentinelFixture(m, x)
			s := f.CallProofFlow().SummarizeCalls(false)
			if s == nil || !s.Graph.CopyGuard || f.SummarizeCalls(false) != nil {
				t.Fatal("copy", m, x)
			}
			pc, target := uint32(0x818000), uint32(0x818100)
			op := ir.Call{SourcePC: &pc, Target: &target, EntryM: m, EntryX: x}
			ret := ir.Return{}
			outer := ir.RoutineFlow{Blocks: []ir.FlowBlock{
				{PC: pc, M: m, X: x, Instructions: [][]ir.Op{{op}}, Exit: ir.FlowExit{Call: &op, Frame: ir.CalleeFrame, Edges: []ir.FlowEdge{{PC: pc + 3, Target: 1, M: m, X: x, Kind: ir.FlowResume}}}},
				{PC: pc + 3, M: m, X: x, Instructions: [][]ir.Op{{ret}}, Exit: ir.FlowExit{Return: &ret, Frame: ir.CallerFrame}},
			}}
			nested := outer.CallProofFlow().ComposeNested(func(uint32, uint8, uint8) *ir.LeafSummary { return s })
			if nested == nil || !nested.Graph.CopyGuard || nested.Graph.ExtraBytes != 2 {
				t.Fatal("nested copy")
			}
			name := c.leafHelper(nested)
			if name == "" {
				t.Fatal("no helper")
			}
			// No fast retry can undo an arbitrary preceding store.
			outer.Blocks[0].Instructions = [][]ir.Op{{ir.IncMem{Seg: ir.SegRef{Kind: ir.Direct}, Width: 1, Delta: 1}}, {op}}
			if outer.CallProofFlow().ComposeNested(func(uint32, uint8, uint8) *ir.LeafSummary { return s }) != nil {
				t.Fatal("observable write before preflight")
			}
			fmt.Fprintf(&program, "static void check%d%d(void){ const unsigned m=%d,x=%d,w=2-m;\n", m, x, m, x)
			program.WriteString(`
    static uint8 mem[0x20000], expected[0x20000];
    DispatchEntry target={.pc24=0x818000u};
    SrRowCallSite site={&target,0x81a023u};
    for (int i=0;i<13;i++){
        CpuState s={0}; s.ram=mem; s.S=0x1ff; s.m_flag=m; s.x_flag=x;
        s.A=0xabcd; s.X=0x20; s.Y=0x70; s.P=0x39; s._flag_V=1;
        memset(mem,0x12,sizeof mem);
        if (i==1) s.DB=0x7e;
        if (i==2) s.DB=0x7f;
        if (i==3) s.DB=0x80;
        if (i==5) s.DB=0x40;
        if (i==6) s.Y=s.X+1;
        if (i==7) s.Y=0x1fc;
        if (i==8) s.X=0x1fff;
        if (i==9) s.Y=0x1ffe;
        if (i==10) s.X=x?254:0xfffe;
        if (i==11) s.Y=x?254:0xfffe;
        unsigned base=s.DB==0x7f?0x10000:0, n=i==4?0:4*w;
        for(unsigned k=0;k<n;k++) mem[base+s.X+k]=(uint8)(k+1);
        if(i!=12)memset(mem+base+s.X+n,0xff,w);
        memcpy(expected,mem,sizeof mem);
        CpuState before;memcpy(&before,&s,sizeof s);
        fallback=0;g_sr_current_guest_block=0;
        int out=` + name + `(&s,s.S,&site);
        if(i>=5){
            assert(out==42 && fallback==1 && !g_sr_current_guest_block);
            assert(!memcmp(expected,mem,sizeof mem) && !memcmp(&s,&before,sizeof s));
            continue;
        }
        assert(out==-1 && !fallback && s.host_return_valid && s.S==0x1ff);
        assert(g_sr_current_guest_block==0x818003);
        expected[0x1fc]=2;expected[0x1fd]=0x80;
        expected[0x1fe]=0x25;expected[0x1ff]=0xa0;
        memcpy(expected+base+before.Y,expected+base+before.X,n);
        assert(!memcmp(mem,expected,sizeof mem));
        assert(s.X==before.X+n && s.Y==before.Y+n);
        assert(s.A==(m?0xabff:0xffff) && s._flag_Z && s._flag_C && !s._flag_N && s._flag_V);
        CpuState *cpu=&before;
`)
			// The last LDA and CMP determine packed P and all arithmetic flags.
			for _, ins := range s.Graph.Nodes[0].Body {
				program.WriteString("{\n")
				for _, op := range ins {
					lines, err := EmitOperation(nil, op)
					if err != nil {
						t.Fatal(err)
					}
					program.WriteString(strings.Join(lines, "\n") + "\n")
				}
				program.WriteString("}\n")
			}
			program.WriteString("assert(s.P==before.P && s.A==before.A);\n}}\n")
		}
	}
	program.WriteString("int main(void){ check00();check01();check10();check11();return 0;}\n")
	compileLocality(t, c, program.String(), false)
}

func TestProofCopyShape(t *testing.T) {
	for i, mutate := range []func(*ir.RoutineFlow){
		func(f *ir.RoutineFlow) { f.Blocks[1].Instructions[2][0] = ir.IncReg{Reg: ir.Y, Delta: 1} },
		func(f *ir.RoutineFlow) { f.Blocks[0].Instructions[2][0] = ir.CondBranch{Flag: ir.ZF, TakeIf: 0} },
		func(f *ir.RoutineFlow) {
			f.Blocks[0].Instructions[0][0] = ir.Read{Seg: ir.SegRef{Kind: ir.AbsoluteBank}, SitePC: 4, Width: 2}
		},
		func(f *ir.RoutineFlow) { f.Blocks[1].Exit.Edges[0].Target = 1 },
		func(f *ir.RoutineFlow) { f.Blocks[2].Instructions[0][0] = ir.Return{Interrupt: true} },
	} {
		f := sentinelFixture(0, 0)
		mutate(&f)
		if f.CallProofFlow().SummarizeCalls(false) != nil {
			t.Fatalf("bad copy %d", i)
		}
	}
}

// Save two index words across a nested narrow call. The child saves an
// accumulator byte under both return images and changes the flags. Compare
// against the ordinary instruction emitter, including all stale stack bytes.
func TestProofRegisterStackAndWidths(t *testing.T) {
	for _, mode := range []string{"proofs", "shared-calls"} {
		t.Run(mode, func(t *testing.T) { checkProofRegisterStackAndWidths(t, mode) })
	}
}

func checkProofRegisterStackAndWidths(t *testing.T, mode string) {
	zero, one := uint8(0), uint8(1)
	pc, target := uint32(0x818008), uint32(0x818110)
	call := ir.Call{SourcePC: &pc, Target: &target, EntryM: 1, EntryX: 1}
	ret := ir.Return{}
	before := [][]ir.Op{{ir.PushReg{Reg: ir.Y, StaticX: &zero}}, {ir.PushReg{Reg: ir.X, StaticX: &zero}}, {ir.SepFlags{Mask: 0x30}}}
	after := [][]ir.Op{{ir.RepFlags{Mask: 0x30}}, {ir.PullReg{Reg: ir.X, StaticX: &zero}}, {ir.PullReg{Reg: ir.Y, StaticX: &zero}}}
	inner := [][]ir.Op{{ir.PushReg{Reg: ir.A, StaticM: &one}}, {ir.IncReg{Reg: ir.A, Delta: 1}}, {ir.PullReg{Reg: ir.A, StaticM: &one}}}
	end := ir.FlowExit{Frame: ir.CallerFrame, Return: &ret}
	child := ir.RoutineFlow{Blocks: []ir.FlowBlock{{PC: target, M: 1, X: 1, Instructions: append(inner, []ir.Op{ret}), Exit: end}}}
	parent := ir.RoutineFlow{Blocks: []ir.FlowBlock{
		{PC: 0x818000, Instructions: append(before, []ir.Op{call}), Exit: ir.FlowExit{Frame: ir.CalleeFrame, Call: &call, Edges: []ir.FlowEdge{{Kind: ir.FlowResume, PC: pc + 3, M: 1, X: 1, Target: 1}}}},
		{PC: pc + 3, M: 1, X: 1, Instructions: append(after, []ir.Op{ret}), Exit: end},
	}}
	sub := child.CallProofFlow().SummarizeCalls(false)
	if sub == nil || !sub.Graph.RegisterStack {
		t.Fatal("stack child")
	}
	lookup := func(uint32, uint8, uint8) *ir.LeafSummary { return sub }
	s := parent.CallProofFlow().ComposeNested(lookup)
	if s == nil || !s.Graph.Status || s.Graph.ExtraBytes != 7 || s.Graph.Nodes[2].StackIn != 4 {
		t.Fatalf("stack layout %+v", s)
	}
	c := NewCompactCatalog()
	c.Semantic, _ = ParseSemanticOptions(mode)
	name := c.leafHelper(s)
	if name == "" {
		t.Fatal("no stack helper")
	}
	var ref strings.Builder
	emit := func(body [][]ir.Op) {
		for _, ins := range body {
			for _, op := range ins {
				lines, err := EmitOperation(nil, op)
				if err != nil {
					t.Fatal(err)
				}
				ref.WriteString(strings.Join(lines, "\n") + "\n")
			}
		}
	}
	emit(before)
	ref.WriteString("cpu->ram[cpu->S--]=0x80;cpu->ram[cpu->S--]=0x0a;\n")
	emit(inner)
	ref.WriteString("cpu->S+=2;\n")
	emit(after)
	compileLocality(t, c, checkedCPU+`
uint8 cpu_read8(CpuState *cpu,uint8 bank,uint16 addr){assert(!bank);return cpu->ram[addr];}
void cpu_write8(CpuState *cpu,uint8 bank,uint16 addr,uint8 val){assert(!bank);cpu->ram[addr]=val;}
uint16 cpu_read16(CpuState *cpu,uint8 bank,uint16 addr){assert(!bank);return cpu->ram[addr]|(cpu->ram[addr+1]<<8);}
void cpu_write16(CpuState *cpu,uint8 bank,uint16 addr,uint16 val){assert(!bank);cpu->ram[addr]=val;cpu->ram[addr+1]=val>>8;}
static void original(CpuState *cpu){
    cpu->ram[cpu->S--]=0xa0;cpu->ram[cpu->S--]=0x25;
`+ref.String()+`
    cpu->S+=2;
    cpu->host_return_valid=1;
}
int main(void){
    DispatchEntry target={.pc24=0x818000u};
    SrRowCallSite site={&target,0x81a023u};
    static uint8 a[0x20000],b[0x20000];
    for(int i=0;i<256;i++){
        CpuState s={0},other;
        s.ram=a;s.S=0x1ff;s.A=0xa000+i;s.X=0xa7ff;s.Y=i*257;
        s.P=i&~0x30;cpu_p_to_mirrors(&s);s.P^=0xc3;
        memcpy(&other,&s,sizeof s);other.ram=b;
        original(&other);
        assert(`+name+`(&s,s.S,&site)==-1);
        other.ram=a;
        assert(!memcmp(&other,&s,sizeof s)&&!memcmp(a,b,sizeof a));
    }
    CpuState bad={0};bad.ram=a;bad.S=8;
    assert(`+name+`(&bad,bad.S,&site)==42 && !memcmp(a,b,sizeof a));
    return 0;
}
`, false)
}

func TestProofFullBankAndRepeat(t *testing.T) {
	for _, mode := range []string{"proofs", "shared-calls"} {
		t.Run(mode, func(t *testing.T) { checkProofFullBankAndRepeat(t, mode) })
	}
}

func checkProofFullBankAndRepeat(t *testing.T, mode string) {
	v, k := ir.Value{ID: 1}, ir.Value{ID: 2}
	x := ir.X
	ret := ir.Return{}
	f := ir.RoutineFlow{ComposedScalars: true, Blocks: []ir.FlowBlock{
		{PC: 1, Instructions: [][]ir.Op{{ir.ConstI{Width: 2, Out: v}, ir.WriteReg{Reg: ir.X, Src: v}}}, Exit: ir.FlowExit{Edges: []ir.FlowEdge{{Target: 1, PC: 2}}}},
		{PC: 2, Instructions: [][]ir.Op{
			{ir.ReadReg{Reg: ir.A, Out: v}, ir.Write{Seg: ir.SegRef{Kind: ir.AbsoluteBank, Offset: 0xfff0, Index: &x}, Width: 2, Src: v}},
			{ir.IncReg{Reg: ir.X, Delta: 2}},
			{ir.ConstI{Width: 2, Value: 16, Out: k}, ir.ReadReg{Reg: ir.X, Out: v}, ir.Alu{Kind: ir.Compare, Width: 2, LHS: v, RHS: k}},
			{ir.CondBranch{Flag: ir.ZF}}}, Exit: ir.FlowExit{Edges: []ir.FlowEdge{{PC: 3, Target: 2}, {Kind: ir.FlowTaken, PC: 2, Target: 1}}}},
		{PC: 3, Instructions: [][]ir.Op{{ir.IncMem{Seg: ir.SegRef{Kind: ir.Direct}, Width: 1, Delta: 1}}, {ret}}, Exit: ir.FlowExit{Frame: ir.CallerFrame, Return: &ret}},
	}}
	s := f.CallProofFlow().SummarizeCalls(false)
	if s == nil || !s.Memory.FullBank || s.Graph.Nodes[1].Repeat != 8 || !s.UsesRMW() {
		t.Fatalf("banked loop %+v", s)
	}
	c := NewCompactCatalog()
	c.Semantic, _ = ParseSemanticOptions(mode)
	name := c.leafHelper(s)
	if name == "" {
		t.Fatal("no loop helper")
	}
	compileLocality(t, c, checkedCPU+`
int main(void){
    DispatchEntry target={.pc24=1};
    SrRowCallSite site={&target,0x81a023u};
    static uint8 a[0x20000],b[0x20000];
    for(unsigned i=0;i<257;i++){
        CpuState s={0}; s.ram=a;s.DB=i==256?0x7e:i;
        s.S=0x1ff;s.D=i==256?0x2000:0x85;s.X=0x8432;s.A=0x1376;
        memset(a,0xff,sizeof a);memcpy(b,a,sizeof a);
        int out=`+name+`(&s,s.S,&site);
        if(i==0x7e || i==0x7f){
            assert(out==-1 && s.X==16 && s._flag_C && s._flag_Z && !s._flag_N);
            unsigned base=(i-0x7e)*65536;
            for(unsigned k=0xfff0;k<65536;k++) b[base+k]=k&1?0x13:0x76;
            b[0x1ff]=0xa0;b[0x1fe]=0x25;b[0x85]=0;
        }else assert(out==42 && s.X==0x8432);
        assert(!memcmp(a,b,sizeof a));
    }
    return 0;
}
`, false)
}
