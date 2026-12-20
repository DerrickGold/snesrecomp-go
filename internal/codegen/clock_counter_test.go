package codegen

import (
	"fmt"
	"strings"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// Compare the generated closed forms with individual guest-width
// steps, including both A bytes, C on the final shift, raw P and the
// continuation state after an interrupt cuts a prefix short.
func TestClockCounterEquivalence(t *testing.T) {
	c := NewCompactCatalog()
	c.ClockCounters, c.ClockHints = true, true
	var checks strings.Builder
	for mx := uint8(0); mx < 4; mx++ {
		m, x := mx>>1, mx&1
		w := 2 - int(m)
		for _, k := range []ir.Reg{ir.X, ir.Y, ir.A} {
			for _, delta := range []int{-1, 1} {
				for _, shift := range []int{0, -1, 1, -3, 3} {
					if shift != 0 && k == ir.A {
						continue
					}
					var head [][]ir.Op
					if shift != 0 {
						kind, count := ir.ASL, shift
						if shift < 0 {
							kind, count = ir.LSR, -shift
						}
						a, b := ir.Value{ID: 1}, ir.Value{ID: 2}
						if count == 1 {
							head = append(head, []ir.Op{ir.ReadReg{Reg: ir.A, Out: a}, ir.Shift{Kind: kind, Src: a, Out: b, Width: w}, ir.WriteReg{Reg: ir.A, Src: b}})
						} else {
							head = append(head, []ir.Op{ir.ShiftRun{Kind: kind, Width: w, WriteWidth: w, Count: count}})
						}
					}
					head = append(head, []ir.Op{ir.Goto{}})
					f := ir.RoutineFlow{Blocks: []ir.FlowBlock{
						{PC: 0x802000, M: m, X: x, Instructions: head, Exit: ir.FlowExit{Edges: []ir.FlowEdge{{Kind: ir.FlowJump, Target: 1, PC: 0x802009, M: m, X: x}}}},
						{PC: 0x802009, M: m, X: x, Instructions: [][]ir.Op{{ir.IncReg{Reg: k, Delta: delta}}, {ir.CondBranch{Flag: ir.ZF}}}, Exit: ir.FlowExit{Edges: []ir.FlowEdge{
							{Kind: ir.FlowNext, Target: 2, PC: 0x80200c, M: m, X: x},
							{Kind: ir.FlowTaken, Target: 0, PC: 0x802000, M: m, X: x},
						}}},
						{PC: 0x80200c, M: m, X: x},
					}}
					p := f.ClockCounterAt(0)
					if p == nil || c.CountedLoopHelper(p, 0x802009) != "" {
						t.Fatal("missing plan or emitted untimed shortcut")
					}
					name := c.CountedLoopHelper(p, 0x802009, 0x802000, 0x802009)
					if name == "" {
						t.Fatal("missing clocked helper")
					}
					fmt.Fprintf(&checks, "    check(%s,%d,%d,%d,%d,0);\n", name, mx, map[ir.Reg]int{ir.X: 0, ir.Y: 1, ir.A: 2}[k], delta, shift)
					if shift == 0 && k == ir.Y {
						store := func(addr uint32) []ir.Op {
							v := ir.Value{ID: 1}
							return []ir.Op{ir.ReadReg{Reg: ir.A, Out: v}, ir.Write{Src: v, Width: w, Seg: ir.SegRef{Kind: ir.AbsoluteBank, Offset: addr}}}
						}
						f.Blocks[0].Instructions = [][]ir.Op{store(0x2118), store(0x2119), {ir.Goto{}}}
						p = f.ClockCounterAt(0)
						if p == nil || !p.Clock.VRAM {
							t.Fatal("missing VRAM plan")
						}
						name = c.CountedLoopHelper(p, 0x802009, 0x802000, 0x802009)
						fmt.Fprintf(&checks, "    check(%s,%d,1,%d,0,1);\n", name, mx, delta)
					}
				}
			}
		}
	}
	pre := strings.Replace(checkedCPU, "#define SNESRECOMP_BLOCK_TRACE_MODE 2", `#define SNESRECOMP_BLOCK_TRACE_MODE 0
#define SNESRECOMP_BLOCK_TRACE_AUX 0
#define SNESRECOMP_BLOCK_CLOCK_INLINE 1
#define SNESRECOMP_BLOCK_CLOCK_HINTS 1
#define SNESRECOMP_BLOCK_CLOCK_VRAM 1
#define SNESRECOMP_BLOCK_CLOCK_LOOPS 1`, 1)
	compileLocality(t, c, pre+`
static unsigned calls, video, granted, requested;
unsigned sr_clock_try_loop(CpuState *cpu, const uint32 *heads, unsigned length, unsigned trips) {
    assert(length==2 && heads[0]==0x802000 && heads[1]==0x802009 && trips==requested);
    calls++;
    return granted;
}
unsigned sr_clock_try_vram(CpuState *cpu, const uint32 *heads, unsigned length, unsigned trips) {
    video++;
    return sr_clock_try_loop(cpu,heads,length,trips);
}
static void check(int (*fast)(CpuState*),unsigned mx,unsigned reg,int delta,int shift,unsigned vram) {
    const unsigned maskA=mx&2?255u:65535u, maskX=mx&1?255u:65535u;
    const unsigned mask=reg==2?maskA:maskX;
    static const unsigned distances[]={1,2,3,7,8,9,15,16,17,33,127,128,255,0};
    for(unsigned i=0;i<sizeof distances/sizeof *distances;++i) for(unsigned j=0;j<6;++j) {
        CpuState s={0}, gold;
        s.m_flag=mx>>1; s.x_flag=mx&1;
        s.A=(i&1)?0x93e1u:0x6dbbu; s.X=173; s.Y=131;
        s.P=0x85; s._flag_C=i&1; s._flag_D=1; s._flag_V=1; s._flag_N=1;
        uint16 *v=reg==0?&s.X:reg==1?&s.Y:&s.A;
        requested=distances[i]?distances[i]:(mask+1);
        *v=(*v&~mask) | ((delta>0?0u-requested:requested)&mask);
        video=calls=0;
        granted= j==0 || j>=3 || requested==1 ? 0 : j==1 && requested>2 ? requested-1 : requested;
        if(j==3)s.m_flag^=1;
        if(j==4)s.x_flag^=1;
        if(j==5)s.emulation=1;
        memcpy(&gold,&s,sizeof gold);
        v=reg==0?&gold.X:reg==1?&gold.Y:&gold.A;
        for(unsigned ii=0;ii<granted;++ii) {
            for(int k=0;k<(shift<0?-shift:shift);++k){
                unsigned a=gold.A&maskA;
                gold._flag_C = shift>0 ? a>maskA/2 : a&1;
                gold.A = (gold.A&~maskA) | ((shift>0 ? a<<1 : a>>1)&maskA);
            }
            *v=(*v&~mask) | ((*v+delta)&mask);
            gold._flag_N=(*v&mask)>mask/2;
            gold._flag_Z=(*v&mask)==0;
        }
        assert(fast(&s)==(granted==requested));
        assert(calls==(j<3 && requested>1) && video==calls*vram);
        assert(!memcmp(&gold,&s,sizeof gold));
    }
}
int main(void) {
`+checks.String()+`    return 0;
}
`, false)
}
