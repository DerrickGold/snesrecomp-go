package codegen

import (
	"strings"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
	"github.com/DerrickGold/snesrecomp-go/internal/ir/regions"
)

// A synthetic unrolled field transform. Two calls share one byte
// multiplier inside a word routine. The second reads the first's output.
func TestRepeatedProducts(t *testing.T) {
	key := func(pc uint32) ir.HandlerKey { return ir.HandlerKey{Address: pc} }
	root := &regions.Unit{Key: key(0x4000)}
	addr := uint32(0x4300)
	for i := 0; i < 2; i++ {
		pc := uint32(0x4000 + i*3)
		op := ir.Call{SourcePC: &pc, Target: &addr}
		root.Blocks = append(root.Blocks, regions.Block{Start: key(pc), Last: key(pc), PCs: []uint32{pc}, Body: [][]ir.Op{{op}}, Exit: ir.FlowExit{Frame: ir.CalleeFrame, Call: &op, Edges: []ir.FlowEdge{{Kind: ir.FlowResume, PC: pc + 3, Target: i + 1}}}})
	}
	ret := func(pc uint32) regions.Block {
		op := ir.Return{SourcePC: &pc}
		return regions.Block{Start: key(pc), Last: key(pc), PCs: []uint32{pc}, Body: [][]ir.Op{{op}}, Exit: ir.FlowExit{Frame: ir.CallerFrame, Return: &op}}
	}
	root.Blocks = append(root.Blocks, ret(0x4006))
	bank := byte(0x80)
	bus := func(o uint32) ir.SegRef { return ir.SegRef{Kind: ir.Long, Bank: &bank, Offset: o} }
	data := ir.SegRef{Kind: ir.Direct, Offset: 9}
	v := ir.Value{ID: 1}
	child := ret(addr + 12)
	child.Start = key(addr)
	child.Body = append([][]ir.Op{
		{ir.SepFlags{Mask: 0x30}},
		{ir.Read{Seg: data, Width: 1, Out: v}, ir.Write{Seg: bus(0x4202), Width: 1, Src: v}},
		{ir.ConstI{Out: v, Width: 1, Value: 7}, ir.Write{Seg: bus(0x4203), Width: 1, Src: v}},
		{ir.RepFlags{Mask: 0x31}},
		{ir.Read{Seg: bus(0x4216), Width: 2, Out: v}, ir.Write{Seg: data, Width: 2, Src: v}},
	}, child.Body...)
	inner := &regions.Unit{Key: child.Start, Blocks: []regions.Block{child}}
	discover := func() *regions.StatePlan {
		g, err := regions.Discover([]*regions.Unit{root, inner})
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range g.AlgorithmPlans()[root.Key] {
			if p.Algorithm != nil && p.Algorithm.Repeated {
				return p
			}
		}
		return nil
	}
	p := discover()
	if p == nil || p.Calls != 2 || !p.Algorithm.Products || p.Algorithm.MirrorDB || p.StackBytes != 2 {
		t.Fatalf("lost nested product %+v", p)
	}
	c := NewCompactCatalog()
	name, err := c.RegionHelper(p)
	if err != nil {
		t.Fatal(err)
	}
	src := strings.ReplaceAll(checkedCPU+`
static int watched;
static unsigned count;
int sr_unobserved_wram(unsigned math) { return !watched || !math; }
void sr_commit_multiply(uint8 a,uint16 result,unsigned n) {
    assert(a==24 && result==168 && n==6);
    count++;
}
int main(void) {
    static uint8 ram[0x20000];
    CpuState c={.ram=ram,.S=0x301,.D=0x100,.DB=0x7f,.X=0xabcd,.Y=0x9876,._flag_C=1};
    ram[0x109]=40;
    CpuState old=c;
    watched=1;
    assert(!RUN(&c,c.S) && !memcmp(&c,&old,sizeof c));
    watched=0;
    c.D=c.S-10;
    assert(!RUN(&c,c.S));
    c.D=0x2000-10;
    assert(!RUN(&c,c.S));
    assert(!count && ram[0x109]==40 && !ram[0x301]);
    c=old;
    assert(RUN(&c,c.S)==1 && count==1);
    assert(c.X==0xcd && c.Y==0x76 && !c._flag_C && !c.x_flag && !c.m_flag);
    assert(ram[0x109]==168 && !ram[0x10a]);
    assert(ram[0x301]==0x40 && ram[0x300]==5 && c.host_return_valid);
    return 0;
}
`, "RUN(", name+"(")
	for _, threaded := range []bool{false, true} {
		compileLocality(t, c, src, threaded)
	}
	bank = 0x7e
	if discover() != nil {
		t.Fatal("confused WRAM with hardware")
	}
	bank = 0
	inner.Blocks[0].StateBarrier = true
	if discover() != nil {
		t.Fatal("skipped observer")
	}
}

func TestAlgorithmOptionsAreIndependent(t *testing.T) {
	for _, key := range []string{"", "region-memory", "graph-state,region-memory", "region-lookups"} {
		o, err := ParseSemanticOptions(key)
		if err != nil || o.AlgorithmIR || o.AlgorithmLoops {
			t.Fatalf("changed previous selection %q %+v %v", key, o, err)
		}
	}
	o, err := ParseSemanticOptions("algorithm-ir")
	if err != nil || !o.AlgorithmIR || o.RegionState || o.GraphState || o.AlgorithmLoops {
		t.Fatalf("analysis changed lowering %+v %v", o, err)
	}
	for _, key := range []string{"algorithm-loops", "region-memory,algorithm-loops", "algorithm-loops,graph-state,algorithm-ir"} {
		o, err = ParseSemanticOptions(key)
		if err != nil || !o.AlgorithmIR || !o.AlgorithmLoops || !o.RegionState || !o.GraphState || !o.RegionMemory || !o.RegionLookups || !o.RegionAddresses || !o.RegionExits || !o.RegionTraversal {
			t.Fatalf("missing prerequisite %q %+v %v", key, o, err)
		}
	}
}

func TestAlgorithmOptionalLowerings(t *testing.T) {
	for _, tc := range []struct {
		flag           string
		fill, dispatch bool
	}{
		{"algorithm-loops", false, false},
		{"algorithm-fill", true, false},
		{"algorithm-dispatch", false, true},
		{"algorithm-fill,algorithm-dispatch", true, true},
		{"algorithm-dispatch,algorithm-loops,algorithm-fill", true, true},
	} {
		opt, err := ParseSemanticOptions(tc.flag)
		if err != nil || !opt.AlgorithmIR || !opt.AlgorithmLoops || !opt.RegionMemory ||
			opt.AlgorithmFill != tc.fill || opt.AlgorithmDispatch != tc.dispatch {
			t.Fatalf("wrong selection for %s %+v %v", tc.flag, opt, err)
		}
	}
}
