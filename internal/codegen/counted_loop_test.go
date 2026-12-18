package codegen

import (
	"fmt"
	"strings"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

func TestCountedAccumulatorFillMachineState(t *testing.T) {
	c := NewCompactCatalog()
	c.Semantic.Loops = true
	var checks strings.Builder
	for mx := uint8(0); mx < 4; mx++ {
		m, x := mx>>1, mx&1
		w := 2 - int(m)
		for _, d := range []int{w, -w} {
			for _, step := range []int{1, 2, 4} {
				index := ir.X
				v := ir.Value{ID: 1}
				body := [][]ir.Op{
					{ir.ConstI{Out: v, Width: w}, ir.Write{Seg: ir.SegRef{Kind: ir.AbsoluteBank, Offset: 0x101, Index: &index}, Width: w, Src: v}},
					{ir.IncReg{Reg: index, Delta: d}},
					{ir.IncReg{Reg: ir.A, Delta: -step}},
					{ir.CondBranch{Flag: ir.N}},
				}
				f := ir.RoutineFlow{ComposedScalars: true, Blocks: []ir.FlowBlock{
					{PC: 1, M: m, X: x, Instructions: body, Exit: ir.FlowExit{Edges: []ir.FlowEdge{
						{Kind: ir.FlowNext, Target: 1, PC: 2, M: m, X: x},
						{Kind: ir.FlowTaken, Target: 0, PC: 1, M: m, X: x},
					}}},
					{PC: 2, M: m, X: x},
				}}
				p := f.CountedLoopAt(0)
				if p == nil || p.Fill == nil {
					t.Fatalf("unrecognized fill M%d X%d d=%d step=%d", m, x, d, step)
				}
				name := c.CountedLoopHelper(p, 1)
				fmt.Fprintf(&checks, "check(%s,%d,%d,%d);\n", name, mx, d, step)
			}
		}
	}
	compileLocality(t, c, checkedCPU+`
static void check(int(*fn)(CpuState *),unsigned mx,int d,unsigned step) {
    static uint8 ram[0x20000], want[0x20000];
    unsigned maskA = mx & 2 ? 255 : 65535, maskX = mx & 1 ? 255 : 65535;
    unsigned width = d < 0 ? -d : d, end = 0x2000 - 0x101 - width;
    for (int i = 0; i < 16; ++i) {
        memset(ram, 0x59, sizeof ram);
        memcpy(want, ram, sizeof ram);
        CpuState s = {0}, gold;
        s.m_flag = mx>>1; s.x_flag = mx&1; s.ram = ram;
        s.A = (maskA == 255 ? 0x9800 : 0) | 15;
        s.X = 64; s.Y = 7; s.DB = 0x80; s.P = 0x4b;
        s._flag_C = i&1; s._flag_D = !!(i&2); s._flag_V = !(i&1); s._flag_Z = 1;
        switch (i) {
            case 1: s.A &= ~maskA; break;
            case 2: s.A = (s.A & ~maskA) | step; break;
            case 3: s.A = (s.A & ~maskA) | maskA/2; break;
            case 4: s.A |= maskA; break;
            case 5: s.A = (s.A & ~maskA) | (1 + maskA/2); break;
            case 6: s.X = 0; break;
            case 7: s.X = maskX; break;
            case 8: s.X = end; break;
            case 9: s.X = end + 1; break;
            case 10: s.A &= ~maskA; s.X = d < 0 ? 0 : maskX; break;
            case 11: s.m_flag ^= 1; break;
            case 12: s.x_flag ^= 1; break;
            case 13: s.emulation = 1; break;
            case 14: s.DB = 0x40; break;
            case 15: s.X = 0x180; break;
        }
        memcpy(&gold,&s,sizeof gold);
        int valid = (s.A & maskA) <= maskA/2 && s.X <= maskX && (i < 11 || i == 15);
        if (valid) {
            // Run individual increments and decrements, independently
            // of the generated trip count and endpoint calculations.
            do {
                if (gold.X > end) { valid = 0; break; }
                for (unsigned j=0; j<width; ++j) want[0x101+gold.X+j] = 0;
                unsigned oldX = gold.X;
                for (unsigned j=0; j<width; ++j)
                    gold.X = (gold.X + (d < 0 ? -1 : 1)) & maskX;
                for (unsigned j=0; j<step; ++j)
                    gold.A = (gold.A & ~maskA) | ((gold.A - 1u) & maskA);
                gold._flag_N = (gold.A & maskA) > maskA/2;
                gold._flag_Z = (gold.A & maskA) == 0;
                if (!gold._flag_N && (d < 0 ? gold.X > oldX : gold.X < oldX)) { valid = 0; break; }
            } while (!gold._flag_N);
        }
        if (!valid) {
            memcpy(&gold,&s,sizeof gold);
            memcpy(want,ram,sizeof ram);
        }
        g_sr_current_guest_block = 0;
        assert(fn(&s) == valid);
        assert(g_sr_current_guest_block == (unsigned)valid);
        assert(!memcmp(&gold,&s,sizeof gold));
        assert(!memcmp(want,ram,sizeof ram));
    }
}
int main(void){`+checks.String()+`return 0;}`, false)
}

// A PC-only checkpoint owner may authorize just the prefix before its
// deadline. The ordinary root resumes with the partial machine state.
func TestClockCountedPrefix(t *testing.T) {
	c := NewCompactCatalog()
	c.Semantic.Loops = true
	x, val := ir.X, ir.Value{ID: 1}
	flow := ir.RoutineFlow{ComposedScalars: true, Blocks: []ir.FlowBlock{
		{PC: 0x819030, M: 1, Instructions: [][]ir.Op{
			{ir.ConstI{Out: val, Width: 1}, ir.Write{Seg: ir.SegRef{Kind: ir.AbsoluteBank, Index: &x}, Width: 1, Src: val}},
			{ir.IncReg{Reg: x, Delta: 1}},
		}, Exit: ir.FlowExit{Edges: []ir.FlowEdge{{Kind: ir.FlowNext, Target: 1, PC: 0x819034, M: 1}}}},
		{PC: 0x819034, M: 1, Instructions: [][]ir.Op{
			{ir.IncReg{Reg: ir.A, Delta: -2}},
			{ir.CondBranch{Flag: ir.N}},
		}, Exit: ir.FlowExit{Edges: []ir.FlowEdge{
			{Kind: ir.FlowNext, Target: 2, PC: 0x819038, M: 1},
			{Kind: ir.FlowTaken, Target: 0, PC: 0x819030, M: 1},
		}}},
		{PC: 0x819038, M: 1},
	}}
	p := flow.CountedLoopAt(0)
	if p == nil || p.Fill == nil {
		t.Fatal("missing two-head fill")
	}
	if c.CountedLoopHelper(p, 0x819034, 0x819034) != "" || c.CountedLoopHelper(p, 0x819034, 0x819030, 0x819038) != "" {
		t.Fatal("accepted an incomplete lap")
	}
	name := c.CountedLoopHelper(p, 0x819034, 0x819030, 0x819034)
	if name == "" {
		t.Fatal("no clocked helper")
	}
	pre := strings.Replace(checkedCPU, "#define SNESRECOMP_BLOCK_TRACE_MODE 2", `#define SNESRECOMP_BLOCK_TRACE_MODE 0
#define SNESRECOMP_BLOCK_TRACE_AUX 0
#define SNESRECOMP_BLOCK_CLOCK_INLINE 1
#define SNESRECOMP_BLOCK_CLOCK_HINTS 1
#define SNESRECOMP_BLOCK_CLOCK_LOOPS 1`, 1)
	compileLocality(t, c, pre+fmt.Sprintf(`
static unsigned calls, accepted;
unsigned sr_clock_try_loop(CpuState *s, const uint32 *heads, unsigned length, unsigned trips) {
    assert(length==2 && heads[0]==0x819030 && heads[1]==0x819034);
    assert(s->A==0xAB09 && s->X==100 && s->ram[100]==0x67 && trips==5);
    ++calls;
    return accepted;
}
int main(void) {
    static uint8 mem[131072];
    for (int test=0;test<5;++test) {
        memset(mem,0x67,sizeof mem);
        CpuState s={0};
        s.m_flag=1; s.A=0xAB09; s.X=100; s.DB=test==3?0x7F:0x7E;
        s.ram=mem; s._flag_C=1; s._flag_V=1;
        if (test==4) s.X=8191;
        accepted=test==1?3:test==2?5:0;
        calls=0;
        int result=%s(&s);
        assert(calls==(test<3));
        assert(result==(accepted==5));
        assert(s.A==(0xab00 | ((9u - 2*accepted)&255)));
        assert(s.X==(test==4 ? 8191 : 100+accepted));
        assert(s._flag_N==(accepted==5) && !s._flag_Z && s._flag_C && s._flag_V);
        for (unsigned i=0;i<sizeof mem;++i)
            assert(mem[i]==(i>=100 && i<100+accepted ? 0 : 0x67));
    }
    return 0;
}
`, name), false)
}
