package codegen

import (
	"fmt"
	"github.com/DerrickGold/snesrecomp-go/internal/cpu65816"
	"github.com/DerrickGold/snesrecomp-go/internal/ir"
	"strings"
	"testing"
)

// Execute the emitted C with a clock owner that can refuse each distinct
// edge. A word at $7e:ffff crosses the bank seam. Indexed direct page must
// instead bail out before it can reach the first hardware register.
func TestClockWindowResume(t *testing.T) {
	c := NewCompactCatalog()
	var checks strings.Builder
	for mx := uint8(0); mx < 4; mx++ {
		m, x := mx>>1, mx&1
		seg := ir.X
		w := 2 - int(m)
		next := func(kind ir.EdgeKind, id int) ir.FlowEdge {
			return ir.FlowEdge{Kind: kind, Target: id, PC: 0x8000 + uint32(id), M: m, X: x}
		}
		flow := ir.RoutineFlow{Blocks: []ir.FlowBlock{
			{PC: 0x8000, M: m, X: x, Instructions: [][]ir.Op{
				{ir.IncMem{Seg: ir.SegRef{Kind: ir.AbsoluteBank, Offset: 0xffff, Index: &seg}, Width: w, Delta: 1}},
			}, Exit: ir.FlowExit{Edges: []ir.FlowEdge{next(ir.FlowNext, 1)}}},
			{PC: 0x8001, M: m, X: x, Instructions: [][]ir.Op{
				{ir.IncMem{Seg: ir.SegRef{Kind: ir.Direct, Offset: 1, Index: &seg}, Width: w, Delta: 1}},
				{ir.CondBranch{Flag: ir.ZF, TakeIf: 0}},
			}, Exit: ir.FlowExit{Edges: []ir.FlowEdge{next(ir.FlowNext, 2), next(ir.FlowTaken, 0)}}},
			{PC: 0x8002, M: m, X: x},
		}}
		name, err := c.ClockWindowHelper(flow, []int{0, 1}, map[int]ClockWindowBlock{
			0: {End: 0x8001, Cost: cpu65816.ClockEstimate{Base: 11}},
			1: {End: 0x8002, Cost: cpu65816.ClockEstimate{Base: 12, DirectPage: 3, Taken: 4}},
		}, map[int]int{0: 1, 1: 2, 2: 3})
		if name == "" || err != nil {
			t.Fatalf("mx=%d name=%s error=%v", mx, name, err)
		}
		fmt.Fprintf(&checks, "check(%s,%d);\n", name, mx)
	}
	prefix := `
#define SNESRECOMP_BLOCK_CLOCK_HINTS 1
#define SNESRECOMP_BLOCK_CLOCK_INLINE 1
#define SNESRECOMP_BLOCK_CLOCK_WINDOWS 1
#define SNESRECOMP_BLOCK_TRACE_AUX 0
#define SNESRECOMP_TRACE 0
#define SNESRECOMP_TRACE_RECORDER 0
#define SNESRECOMP_REVERSE_DEBUG 0
#define SNESRECOMP_WATCHDOG 0
` + strings.Replace(checkedCPU, "SNESRECOMP_BLOCK_TRACE_MODE 2", "SNESRECOMP_BLOCK_TRACE_MODE 0", 1)
	compileLocality(t, c, prefix+`
#if !SR_CLOCK_WINDOWS_ENABLED
#error Missing clock windows
#endif
static unsigned budget, opens, closes, mx, token, observed, reject;
int sr_unobserved_wram(unsigned math) { assert(!math); return !observed; }
int sr_clock_window_open(CpuState *cpu,uint32 pc,SrClockWindow *w) {
 assert(pc==0x8000u && !opens && cpu->DB==0x7e);
 if (reject) return 0;
 opens++; w->token=pc; return 1;
}
int sr_clock_window_next(SrClockWindow *w,uint32 pc,unsigned bits,uint32 cost) {
 assert(bits==mx && pc==(w->token^1u) && cost==(pc==0x8000 ? 19 : 11));
 if (!budget) return 0;
 budget--; w->token=pc; return 1;
}
void sr_clock_window_close(SrClockWindow *w) {
 assert(opens==1 && !closes);
 token=w->token; closes++;
}
static void check(unsigned (*fn)(CpuState *),unsigned mode) {
 static uint8 ram[0x20000];
 for (int test=0; test<12; test++) {
  memset(ram,0,sizeof ram);
  mx=mode; opens=closes=token=observed=reject=0;
  CpuState cpu={0};
  cpu.ram=ram; cpu.m_flag=mode>>1; cpu.x_flag=mode&1;
  cpu.P=0xac; cpu._flag_C=1; cpu._flag_V=1;
  cpu.DB=0x7e; cpu.D=1; cpu.A=0x4210; cpu.Y=27;
  ram[2]=0xfd; ram[3]=0xff;
  ram[0xffff]=0xff;
  budget=test;
  switch(test) {
    case 6: cpu.DB=0x7f; break;
    case 7: cpu._flag_D=1; break;
    case 8: cpu.emulation=1; break;
    case 9: reject=1; break;
    case 10: observed=1; break;
    case 11: cpu.D=0x1fff; break;
  }
  unsigned result=fn(&cpu);
  if (test>=6 && test<11) {
   assert(!opens && !closes && !result && ram[0xffff]==255 && ram[2]==0xfd);
   continue;
  }
  int n=test==11 ? 0 : test;
  assert(opens==1 && closes==1);
  assert(token==(unsigned)(0x8000+(n%2)));
  assert(result==(unsigned)(n==5 ? 3 : n%2 ? 1 : 2));
  assert(ram[0xffff]==n/2 && ram[0x10000]==(mx<2));
  assert(ram[2]==(uint8)(0xfd+(n+1)/2) && ram[3]==(mx>=2 || n<5 ? 255 : 0));
  assert(!ram[0x2000] && cpu.A==0x4210 && !cpu.X && cpu.Y==27 && cpu._flag_C && cpu._flag_V);
  assert(cpu._flag_Z==(n==5 || (n==0 && mx>=2)));
  assert(cpu._flag_N==(n==1 || n==3));
 }
}
int main(void){
`+checks.String()+"return 0; }\n", false)
}
