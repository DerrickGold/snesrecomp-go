package codegen

import (
	"strings"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
	"github.com/DerrickGold/snesrecomp-go/internal/ir/regions"
)

func memoryCycle(t *testing.T, body [][]ir.Op, flag ir.Reg) *regions.Graph {
	t.Helper()
	return memoryCycleWidths(t, body, flag, 0, 0)
}

func memoryCycleWidths(t *testing.T, body [][]ir.Op, flag ir.Reg, m, x uint8) *regions.Graph {
	t.Helper()
	key := func(pc uint32) ir.HandlerKey { return ir.HandlerKey{Address: pc, M: m, X: x} }
	ret := ir.Return{}
	body = append(body, []ir.Op{ir.CondBranch{Flag: flag}})
	u := &regions.Unit{Key: key(0x8000), Blocks: []regions.Block{
		{Start: key(0x8000), Last: key(0x8010), Body: body, Exit: ir.FlowExit{Edges: []ir.FlowEdge{
			{Kind: ir.FlowNext, PC: 0x8012, M: m, X: x, Target: 1}, {Kind: ir.FlowTaken, PC: 0x8000, M: m, X: x, Target: 0}}}},
		{Start: key(0x8012), Last: key(0x8012), Body: [][]ir.Op{{ret}}, Exit: ir.FlowExit{Frame: ir.CallerFrame, Return: &ret}},
	}}
	g, err := regions.Discover([]*regions.Unit{u})
	if err != nil {
		t.Fatal(err)
	}
	g.MemoryPlans(false)
	return g
}

func memoryHelper(t *testing.T, g *regions.Graph, program string) {
	t.Helper()
	if len(g.State) != 1 || g.State[0].Memory == nil || g.State[0].Addresses == nil || !g.State[0].Addresses.NoRetry || len(g.State[0].Traversal.Iteration) > 0 {
		t.Fatalf("expected complete cycle %+v", g.Loops)
	}
	c := NewCompactCatalog()
	name, err := c.RegionHelper(g.State[0])
	if err != nil {
		t.Fatal(err)
	}
	src := strings.ReplaceAll(checkedCPU+program, "EXEC(", name+"(")
	for _, threaded := range []bool{false, true} {
		compileLocality(t, c, src, threaded)
	}
}

func TestMemoryLoopPointers(t *testing.T) {
	y, v := ir.Y, ir.Value{ID: 1}
	g := memoryCycle(t, [][]ir.Op{
		{ir.Read{Seg: ir.SegRef{Kind: ir.DPIndirectLong, Offset: 4, Index: &y}, Width: 2, Out: v}, ir.WriteReg{Reg: ir.A, Src: v}, ir.SetNZ{Src: v, Width: 2}},
		{ir.ReadReg{Reg: ir.A, Out: v}, ir.Write{Seg: ir.SegRef{Kind: ir.DPIndirect, Offset: 8, Index: &y}, Width: 2, Src: v}},
		{ir.IncReg{Reg: y, Delta: -2}},
	}, ir.ZF)
	memoryHelper(t, g, `
static int observed;
uint16 cpu_read16(CpuState *cpu,uint8 bank,uint16 addr){
 assert((bank==0x81 && addr>=0x8000) || (bank==0x41 && addr<0x8000));return addr;
}
int sr_unobserved_wram(unsigned math){return !observed;}
int main(void){
 static uint8 mem[0x20000],backup[0x20000];
 CpuState c={.S=0x1ff,.D=0x20,.ram=mem,.DB=0x7e,.Y=8,._flag_V=1};
 mem[0x24]=0x42;mem[0x26]=0x7e;mem[0x28]=0x40;
 mem[0x4a]=0x67;mem[0x4b]=0x45;
 /* Redirecting any store through either pointer can rewrite the
    following iteration's address. Bail out before touching the data. */
 for(int i=0;i<7;i++){
   c.Y=i==0?7:8; c.DB=i==1?0x7f:0x7e;
   mem[0x28]=i==2?0x1c:i==3?0x22:0x40;
   mem[0x25]=i==4?0x21:0;mem[0x26]=i==4?0x81:0x7e; observed=i==5; c.D=i==6?0x1ffc:0x20;
   if(i==1){mem[0x28]=0xff;mem[0x29]=0xff;}else mem[0x29]=0;
   CpuState before=c;memcpy(backup,mem,sizeof mem);
   assert(!EXEC(&c,c.S)); assert(!memcmp(&c,&before,sizeof c) && !memcmp(mem,backup,sizeof mem));
 }
 c.D=0x20;
 assert(EXEC(&c,c.S)==1 && c.Y==0 && c.A==0x4567 && c._flag_Z && !c._flag_N && c._flag_V);
 /* Actual data overlap is legal, and each load sees the preceding store. */
 for(int i=0x42;i<=0x48;i+=2)assert(mem[i]==0x67 && mem[i+1]==0x45);
 c.Y=8; mem[0x25]=0xff;mem[0x24]=0xfe;mem[0x26]=0x81;
 assert(!EXEC(&c,c.S));
 mem[0x25]=0x80;mem[0x24]=0;
 assert(EXEC(&c,c.S) && c.Y==0 && c.A==0x8002 && mem[0x48]==8);
 /* The lower half is cartridge space in bank 41, including at 2100. */
 c.Y=8;mem[0x25]=0x21;mem[0x26]=0x41;
 assert(EXEC(&c,c.S) && c.Y==0 && c.A==0x2102 && mem[0x49]==0x21);
 return 0;
}`)
}

func TestMemoryLoopDualCursor(t *testing.T) {
	x, y := ir.X, ir.Y
	v, a := ir.Value{ID: 1}, ir.Value{ID: 2}
	bank, rom := uint8(0x7f), uint8(0x81)
	g := memoryCycle(t, [][]ir.Op{
		{ir.Read{Seg: ir.SegRef{Kind: ir.Long, Bank: &rom, Offset: 0xfff8, Index: &x}, Width: 2, Out: v}, ir.WriteReg{Reg: ir.A, Src: v}},
		{ir.ReadReg{Reg: ir.A, Out: v}, ir.Write{Seg: ir.SegRef{Kind: ir.Long, Bank: &bank, Offset: 0xfff0, Index: &y}, Width: 2, Src: v}},
		{ir.IncReg{Reg: y, Delta: 4}}, {ir.IncReg{Reg: x, Delta: 2}},
		{ir.ConstI{Value: 8, Width: 2, Out: v}, ir.ReadReg{Reg: x, Out: a}, ir.Alu{Kind: ir.Compare, LHS: a, RHS: v, Width: 2}},
	}, ir.ZF)
	memoryHelper(t, g, `
static unsigned reads;
int sr_unobserved_wram(unsigned math){return 1;}
uint16 cpu_read16(CpuState *cpu,uint8 bank,uint16 addr){
 assert(bank==0x81 && addr==0xfff8+2*reads);return 0xab00+(++reads);
}
int main(void){
 static uint8 mem[0x20000];
 CpuState c={.ram=mem,.S=0x1ff,.Y=3,.PB=0x80};
 assert(!EXEC(&c,c.S) && !reads && !mem[0x1fff3]);
 c.Y=2; c.X=1;
 assert(!EXEC(&c,c.S) && !reads);
 c.X=0;
 assert(EXEC(&c,c.S)==1 && c.PB==0x80 && reads==4 && c.A==0xab04 && c.Y==18 && c.X==8 && c._flag_Z && c._flag_C);
 for(int i=0;i<4;i++)assert(mem[0x1fff2+4*i]==i+1 && mem[0x1fff3+4*i]==0xab);
 return 0;
}`)
}

func TestMemoryLoopExclusions(t *testing.T) {
	x, v := ir.X, ir.Value{ID: 1}
	bank := uint8(0x80)
	for i, s := range []ir.SegRef{
		{Kind: ir.AbsoluteBank, Offset: 0x110, Index: &x},
		{Kind: ir.Long, Bank: &bank, Index: &x, Offset: 0x8000},
		{Kind: ir.AbsoluteBank, Offset: 0x2118, Index: &x},
		{Kind: ir.DPIndirectLong, Index: &x},
		{Kind: ir.Stack, Index: &x},
	} {
		g := memoryCycle(t, [][]ir.Op{
			{ir.IncReg{Reg: ir.A, Delta: 1}},
			{ir.ReadReg{Reg: ir.A, Out: v}, ir.Write{Seg: s, Width: 2, Src: v}},
			{ir.IncReg{Reg: x, Delta: -1}},
		}, ir.N)
		if (len(g.State) == 1) != (i == 0) {
			t.Fatalf("unexpected memory admission for %+v", s)
		}
	}
}

func TestMemoryLoopDescending(t *testing.T) {
	x, y, v := ir.X, ir.Y, ir.Value{ID: 1}
	g := memoryCycle(t, [][]ir.Op{
		{ir.Read{Seg: ir.SegRef{Kind: ir.AbsoluteBank, Offset: 0x100, Index: &y}, Width: 2, Out: v}, ir.WriteReg{Reg: ir.A, Src: v}, ir.SetNZ{Src: v, Width: 2}},
		{ir.ReadReg{Reg: ir.A, Out: v}, ir.Write{Seg: ir.SegRef{Kind: ir.AbsoluteBank, Offset: 0x102, Index: &x}, Width: 2, Src: v}},
		{ir.IncReg{Reg: y, Delta: -2}}, {ir.IncReg{Reg: x, Delta: -2}},
	}, ir.N)
	if len(g.State) != 1 || g.State[0].Memory.Descending != y {
		t.Fatal("missing paired decrement proof")
	}
	memoryHelper(t, g, `
int sr_unobserved_wram(unsigned math){return 1;}
int main(void){
 static uint8 mem[0x20000],ref[0x20000];
 for(unsigned n=0;n<100;n++){
   for(unsigned i=0;i<512;i++)mem[0x100+i]=(uint8)(n*7+i*13);
   memcpy(ref,mem,sizeof mem);
   CpuState c={.S=0x1ff,.ram=mem,.DB=0,.X=2*n,.Y=n?2*n-1:0};
   CpuState before=c;
   if(n)assert(!EXEC(&c,c.S) && !memcmp(&c,&before,sizeof c) && !memcmp(mem,ref,sizeof mem));
   c.Y=2*n;
   for(int i=2*n;i>=0;i-=2){ref[0x102+i]=ref[0x100+i];ref[0x103+i]=ref[0x101+i];}
   assert(EXEC(&c,c.S)==1 && c.X==0xfffe && c.Y==0xfffe && c._flag_N && !c._flag_Z);
   assert(!memcmp(mem,ref,sizeof mem));
 }
 return 0;
}`)
}

func TestMemoryLoopMovingPointer(t *testing.T) {
	x, v := ir.X, ir.Value{ID: 1}
	g := memoryCycle(t, [][]ir.Op{
		{ir.ReadReg{Reg: ir.A, Out: v}, ir.Write{Seg: ir.SegRef{Kind: ir.DPIndirectLong, Offset: 4}, Width: 2, Src: v}},
		{ir.IncMem{Seg: ir.SegRef{Kind: ir.Direct, Offset: 6}, Width: 1, Delta: 1}},
		{ir.IncReg{Reg: x, Delta: -1}},
	}, ir.ZF)
	if len(g.State) > 0 {
		t.Fatal("cached a pointer whose bank changes on each iteration")
	}
}

func TestMemoryLoopKeepsCallStackChecks(t *testing.T) {
	var b strings.Builder
	traversalWindows(&b, &regions.StatePlan{StackBytes: 2}, []regions.TraversalWindow{{Kind: ir.WorkRAM, First: 0x100, End: 0x102, Write: true}}, "real", "return 0")
	if !strings.Contains(b.String(), "top + 1u - 2u") {
		t.Fatal("missing exclusion of fixed WRAM writes to an active guest stack")
	}
}

func TestMemoryLoopByteOvershoot(t *testing.T) {
	x, v, a := ir.X, ir.Value{ID: 1}, ir.Value{ID: 2}
	// CPX #10 / BCC with a stride of three. The last increment
	// overshoots, so an equality-based bound would be incorrect.
	g := memoryCycleWidths(t, [][]ir.Op{
		{ir.Read{Seg: ir.SegRef{Kind: ir.Direct, Offset: 8, Index: &x}, Width: 1, Out: v}, ir.WriteReg{Reg: ir.A, Src: v}, ir.SetNZ{Src: v, Width: 1}},
		{ir.ReadReg{Reg: ir.A, Out: v}, ir.Write{Seg: ir.SegRef{Kind: ir.AbsoluteBank, Offset: 0xfff6, Index: &x}, Width: 1, Src: v}},
		{ir.IncReg{Reg: x, Delta: 3}},
		{ir.ConstI{Value: 10, Width: 1, Out: v}, ir.ReadReg{Reg: x, Out: a}, ir.Alu{Kind: ir.Compare, LHS: a, RHS: v, Width: 1}},
	}, ir.C, 1, 1)
	memoryHelper(t, g, `
int sr_unobserved_wram(unsigned math){return 1;}
int main(void){
 static uint8 mem[0x20000];
 CpuState c={.S=0x1ff,.ram=mem,.m_flag=1,.x_flag=1,.A=0x5634,.DB=0x81};
 for(int i=0;i<=9;i++)mem[8+i]=i+1;
 assert(!EXEC(&c,c.S) && c.A==0x5634);
 c.DB=0x7f;c.X=10;assert(!EXEC(&c,c.S));
 c.X=0;assert(EXEC(&c,c.S)==1 && c.A==0x560a && c.X==12 && c._flag_C && !c._flag_Z);
 for(int i=0;i<=9;i++)assert(mem[0x1fff6+i]==(i%3?0:i+1));
 return 0;
}`)
}

func TestMemoryLoopDirectCounter(t *testing.T) {
	x, y, v := ir.X, ir.Y, ir.Value{ID: 1}
	for _, delta := range []int{-1, 1} {
		g := memoryCycleWidths(t, [][]ir.Op{
			{ir.Read{Seg: ir.SegRef{Kind: ir.DPIndirectLong, Offset: 0x1c, Index: &y}, Width: 1, Out: v}, ir.WriteReg{Reg: ir.A, Src: v}, ir.SetNZ{Src: v, Width: 1}},
			{ir.IncReg{Reg: ir.Y, Delta: 1}},
			{ir.ReadReg{Reg: ir.A, Out: v}, ir.Write{Seg: ir.SegRef{Kind: ir.AbsoluteBank, Index: &x}, Width: 1, Src: v}},
			{ir.IncReg{Reg: ir.X, Delta: 1}},
			{ir.IncMem{Seg: ir.SegRef{Kind: ir.Direct, Offset: 0x24}, Width: 1, Delta: delta}},
		}, ir.ZF, 1, 0)
		if len(g.State) != 1 || g.State[0].Memory.Counter == nil || !g.State[0].Addresses.IndependentPB {
			t.Fatal("missing counter or local bank proof")
		}
		start := "4"
		if delta > 0 {
			start = "252"
		}
		memoryHelper(t, g, strings.ReplaceAll(`
static unsigned reads;
int sr_unobserved_wram(unsigned math){return 1;}
uint8 cpu_read8(CpuState *cpu,uint8 bank,uint16 addr){
 assert(bank==0x81 && addr==0x8000+reads);return ++reads;
}
int main(void){
 static uint8 mem[0x20000],before[0x20000];
 CpuState c={.ram=mem,.S=0x1ff,.m_flag=1,.X=0x300,.Y=0x8000,.D=0x100,.DB=0x7e,.PB=0x80,.A=0xab00};
 mem[0x11e]=0x81;mem[0x124]=START;
 /* An alias late in the transfer must fail before the first mapper read. */
 for(int i=0;i<4;i++){
   c.X=i==0?0x121:i==1?0x11a:i==2?0xfffd:0x300;
   c.Y=i==3?0xfffd:0x8000;
   CpuState prev=c;memcpy(before,mem,sizeof mem);
   assert(!EXEC(&c,c.S) && !reads && !memcmp(&c,&prev,sizeof c) && !memcmp(mem,before,sizeof mem));
 }
 c.Y=0x8000;
 assert(EXEC(&c,c.S)==1 && c.PB==0x80 && c.A==0xab04 && !mem[0x124] && c._flag_Z && c.X==0x304 && c.Y==0x8004 && reads==4);
 reads=0;c.X=0xff00;c.Y=0x8000;
 /* A zero counter takes 256 iterations. Only the final increment wraps. */
 assert(EXEC(&c,c.S)==1 && reads==256 && c.X==0 && c.Y==0x8100 && c._flag_Z && !mem[0x124]);
 for(unsigned i=0;i<256;i++)assert(mem[0xff00+i]==(uint8)(i+1));
 return 0;
}`, "START", start))
	}
}

func TestMemoryLoopWordCounter(t *testing.T) {
	x, v := ir.X, ir.Value{ID: 1}
	g := memoryCycle(t, [][]ir.Op{
		{ir.ReadReg{Reg: ir.A, Out: v}, ir.Write{Seg: ir.SegRef{Kind: ir.AbsoluteBank, Index: &x}, Width: 2, Src: v}},
		{ir.IncReg{Reg: ir.X, Delta: 2}},
		{ir.IncMem{Seg: ir.SegRef{Kind: ir.Direct, Offset: 0x24}, Width: 2, Delta: -1}},
	}, ir.ZF)
	memoryHelper(t, g, `
int sr_unobserved_wram(unsigned math){return 1;}
int main(void){
 static uint8 mem[0x20000],backup[0x20000];
 CpuState c={.S=0x1ff,.ram=mem,.X=0x20,.D=0x100,.DB=0x7f,.A=0x1234};
 /* 65,536 word stores cannot fit in one bank. */
 assert(!EXEC(&c,c.S) && c.X==0x20 && !memcmp(mem,backup,sizeof mem));
 mem[0x124]=mem[0x125]=1;
 /* All 257 writes fit, but bank 7e aliases the counter in the middle. */
 c.DB=0x7e;
 memcpy(backup,mem,sizeof mem);
 assert(!EXEC(&c,c.S) && c.X==0x20 && !memcmp(mem,backup,sizeof mem));
 c.DB=0x7f;
 assert(EXEC(&c,c.S)==1 && c.X==0x222 && !mem[0x124] && !mem[0x125] && c._flag_Z);
 for(unsigned i=0;i<257;i++)assert(mem[0x10020+i*2]==0x34 && mem[0x10021+i*2]==0x12);
 return 0;
}`)
}

func TestMemoryLoopReadBankCarry(t *testing.T) {
	x, y, v := ir.X, ir.Y, ir.Value{ID: 1}
	g := memoryCycleWidths(t, [][]ir.Op{
		{ir.Read{Seg: ir.SegRef{Kind: ir.DPIndirectLong, Offset: 4, Index: &y}, Width: 1, Out: v}, ir.WriteReg{Reg: ir.A, Src: v}, ir.SetNZ{Src: v, Width: 1}},
		{ir.ReadReg{Reg: ir.A, Out: v}, ir.Write{Seg: ir.SegRef{Kind: ir.AbsoluteBank, Index: &x}, Width: 1, Src: v}},
		{ir.IncReg{Reg: ir.X, Delta: 1}}, {ir.IncReg{Reg: ir.Y, Delta: 1}},
		{ir.IncMem{Seg: ir.SegRef{Kind: ir.Direct, Offset: 8}, Width: 1, Delta: -1}},
	}, ir.ZF, 1, 0)
	memoryHelper(t, g, `
static unsigned reads,first;
int sr_unobserved_wram(unsigned math){return 1;}
uint8 cpu_read8(CpuState *cpu,uint8 bank,uint16 addr){
 assert(((unsigned)bank<<16 | addr)==first+reads);
 ++reads;
 return bank;
}
int main(void){
 static uint8 mem[0x20000],before[0x20000];
 CpuState c={.S=0x1ff,.ram=mem,.X=0x300,.D=0x100,.DB=0x7e,.m_flag=1,.Y=2};
 mem[0x104]=0xfc;mem[0x105]=0xff;mem[0x108]=4;
 unsigned bad[]={0x7d,0xff,0x80,0x7f,0x7e};
 for(unsigned i=0;i<sizeof bad/sizeof bad[0];i++){
   mem[0x106]=bad[i];memcpy(before,mem,sizeof mem);CpuState prev=c;
   assert(!EXEC(&c,c.S) && !reads && !memcmp(&c,&prev,sizeof c) && !memcmp(mem,before,sizeof mem));
 }
 unsigned good[]={0x40,0xbf,0xc1,0xfe};
 for(unsigned i=0;i<sizeof good/sizeof good[0];i++){
   unsigned b=good[i];mem[0x106]=b;mem[0x108]=4;c.X=0x300;c.Y=2;reads=0;
   first=(b<<16)+0xfffe;
   assert(EXEC(&c,c.S)==1 && reads==4 && !mem[0x108] && c.X==0x304 && c.Y==6);
   for(unsigned j=0;j<4;j++) assert(mem[0x300+j]==b+(j>=2));
 }
 return 0;
}`)
}

// A bounded record loop can advance the source through A between the
// destination step and its compare. Both cursors must be proved before
// a mapper read, including starts part way through the output buffer.
func TestMemoryLoopSeparatedCursors(t *testing.T) {
	x, y, bank := ir.X, ir.Y, uint8(0x83)
	k, reg, sum := ir.Value{ID: 1}, ir.Value{ID: 2}, ir.Value{ID: 3}
	body := func() [][]ir.Op {
		return [][]ir.Op{
			{ir.Read{Seg: ir.SegRef{Kind: ir.Long, Bank: &bank, Index: &x, Offset: 0xffd0}, Width: 2, Out: reg}, ir.WriteReg{Reg: ir.A, Src: reg}},
			{ir.ReadReg{Reg: ir.A, Out: reg}, ir.Write{Seg: ir.SegRef{Kind: ir.AbsoluteBank, Offset: 0x200, Index: &y}, Src: reg, Width: 2}},
			{ir.IncReg{Reg: y, Delta: 1}}, {ir.IncReg{Reg: y, Delta: 2}},
			{ir.Transfer{Source: x, Destination: ir.A}}, {ir.SetFlag{Flag: ir.C}},
			{ir.ConstI{Width: 2, Value: 7, Out: k}, ir.ReadReg{Reg: ir.A, Out: reg}, ir.Alu{Kind: ir.Add, Width: 2, LHS: reg, RHS: k, Out: &sum}, ir.WriteReg{Reg: ir.A, Src: sum}},
			{ir.Transfer{Source: ir.A, Destination: x}},
			{ir.ConstI{Width: 2, Value: 14, Out: k}, ir.ReadReg{Reg: y, Out: reg}, ir.Alu{Kind: ir.Compare, Width: 2, LHS: reg, RHS: k}},
		}
	}
	g := memoryCycle(t, body(), ir.C)
	l := g.Lift().Loops[0]
	if l.Induction == nil || l.Induction.Max != 13 || l.Index != y || l.Step != 3 {
		t.Fatalf("lost compared index %+v", l)
	}
	for name, alter := range map[string]func([][]ir.Op){
		"carry":              func(b [][]ir.Op) { b[5][0] = ir.SetFlag{Flag: ir.C, Value: 1} },
		"stale source":       func(b [][]ir.Op) { b[4][0] = ir.Transfer{Source: y, Destination: ir.A} },
		"clobbered counter":  func(b [][]ir.Op) { b[7][0] = ir.Transfer{Source: ir.A, Destination: y} },
		"extra source write": func(b [][]ir.Op) { b[0][1] = ir.WriteReg{Reg: x, Src: reg} },
	} {
		t.Run(name, func(t *testing.T) {
			ops := body()
			alter(ops)
			if len(memoryCycle(t, ops, ir.C).State) != 0 {
				t.Fatal("unproved advance")
			}
		})
	}
	memoryHelper(t, g, `
static unsigned addr,reads,watched;
int sr_unobserved_wram(unsigned math){return !watched;}
uint16 cpu_read16(CpuState *c,uint8 bank,uint16 a){
 assert(bank==0x83 && a==addr+7*reads); reads++; return a;
}
int main(void){
 static uint8 mem[0x20000],ref[0x20000];
 /* Five reads, maximum offset 28+2. A start of 19 would overflow. */
 for(int i=0;i<4;i++){
  CpuState c={.S=0x1ff,.ram=mem,.X=i==0?19:0,.Y=i==1?14:0,._flag_D=i==2};
  watched=i==3; CpuState before=c;
  assert(!EXEC(&c,c.S) && !reads && !memcmp(mem,ref,sizeof mem) && !memcmp(&before,&c,sizeof c));
 }
 watched=0;
 for(unsigned y=0;y<14;y++)for(unsigned x=0;x<=18;x++){
  CpuState c={.S=0x1ff,.ram=mem,.X=x,.Y=y,._flag_V=1};
  unsigned a=x,d=y; addr=0xffd0+x; reads=0;
  do{
   ref[0x200+d]=(uint8)(0xffd0+a); ref[0x201+d]=0xff; d+=3; a+=7;
  }while(d<14);
  assert(EXEC(&c,c.S)==1 && reads==(a-x)/7 && !memcmp(mem,ref,sizeof mem));
  assert(c.A==a && c.X==a && c.Y==d && !!c._flag_Z==(d==14) && c._flag_C && !c._flag_N && !c._flag_V);
 }
 return 0;
}`)
}
