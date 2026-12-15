package codegen

import (
	"strings"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
	"github.com/DerrickGold/snesrecomp-go/internal/ir/regions"
)

// JSL -> JSR. The child performs overlapping writes, then a dynamically
// guarded read. On a late miss only the failed iteration may be replayed.
func TestRegionTransaction(t *testing.T) {
	t.Run("original", func(t *testing.T) { testRegionTransaction(t, false) })
	t.Run("addresses", func(t *testing.T) { testRegionTransaction(t, true) })
}

func testRegionTransaction(t *testing.T, addresses bool) {
	key := func(pc uint32) ir.HandlerKey { return ir.HandlerKey{Address: pc} }
	edge := func(kind ir.EdgeKind, pc uint32, target int) ir.FlowEdge {
		return ir.FlowEdge{Kind: kind, PC: pc, Target: target}
	}
	call := func(pc, dest uint32, long bool) regions.Block {
		op := ir.Call{SourcePC: &pc, Target: &dest, Long: long}
		size := uint32(3)
		if long {
			size = 4
		}
		return regions.Block{Start: key(pc), Last: key(pc), Body: [][]ir.Op{{op}}, Exit: ir.FlowExit{Frame: ir.CalleeFrame, Call: &op, Edges: []ir.FlowEdge{edge(ir.FlowResume, pc+size, 1)}}}
	}
	ret := func(pc uint32, long bool) regions.Block {
		op := ir.Return{Long: long, SourcePC: &pc}
		return regions.Block{Start: key(pc), Last: key(pc), Body: [][]ir.Op{{op}}, Exit: ir.FlowExit{Frame: ir.CallerFrame, Return: &op}}
	}
	root := &regions.Unit{Key: key(0x018000), Blocks: []regions.Block{
		call(0x018000, 0x028100, true),
		{Start: key(0x018004), Last: key(0x018004), Body: [][]ir.Op{{ir.CondBranch{Flag: ir.ZF, TakeIf: 0}}},
			Exit: ir.FlowExit{Edges: []ir.FlowEdge{edge(ir.FlowNext, 0x018006, 2), edge(ir.FlowTaken, 0x018000, 0)}}},
		ret(0x018006, false),
	}}
	mid := &regions.Unit{Key: key(0x028100), Blocks: []regions.Block{call(0x028100, 0x028107, false), ret(0x028103, true)}}
	x, v := ir.X, ir.Value{ID: 1}
	child := ret(0x02810e, false)
	child.Start = key(0x028107)
	child.Body = append([][]ir.Op{
		{ir.IncReg{Reg: ir.X, Delta: 1}},
		{ir.IncMem{Seg: ir.SegRef{Kind: ir.Direct, Offset: 0x40}, Width: 2, Delta: 1}},
		{ir.IncMem{Seg: ir.SegRef{Kind: ir.Direct, Offset: 0x41}, Width: 1, Delta: 1}},
		{ir.Read{Seg: ir.SegRef{Kind: ir.Direct, Index: &x}, Width: 2, Out: v}, ir.WriteReg{Reg: ir.A, Src: v}, ir.SetNZ{Src: v, Width: 2}},
	}, child.Body...)
	inner := &regions.Unit{Key: child.Start, Blocks: []regions.Block{child}}
	g, err := regions.Discover([]*regions.Unit{root, mid, inner})
	if err != nil {
		t.Fatal(err)
	}
	plans := g.StatePlans()[root.Key]
	if len(plans) != 1 || plans[0].StackBytes != 5 || plans[0].UndoWords != 2 || plans[0].MaxDepth != 2 {
		t.Fatalf("transaction bounds: %+v", plans)
	}
	c := NewCompactCatalog()
	c.Semantic.RegionState = true
	if addresses {
		plans[0].PlanAddresses()
		if a := plans[0].Addresses; a.IndependentPB || a.NoRetry || a.Checks != 3 || a.Remaining != 2 {
			t.Fatalf("nested long call, two D stores and dynamic D+X: %+v", a)
		}
	}
	name, err := c.RegionHelper(plans[0])
	if err != nil {
		t.Fatal(err)
	}
	src := strings.ReplaceAll(checkedCPU+`
static int observed;
int sr_unobserved_wram(unsigned math){ return !observed; }
int main(void){
    static uint8 mem[0x20000], original[0x20000];
    CpuState cpu = { .PB=1, .S=0x1ff, .X=0x1ffe, .A=0xdead, .ram=mem };
    mem[0x40]=255; mem[0x41]=254;
    memset(mem+0x1fb, 0xcc, 5);
    memcpy(original, mem, sizeof mem);
    CpuState before=cpu;
    assert(!REGION(&cpu,cpu.S));
    assert(!memcmp(mem,original,sizeof mem) && !memcmp(&cpu,&before,sizeof cpu));
    cpu.PB=0x81;
    cpu.X=0x80;
    assert(!REGION(&cpu,cpu.S) && !memcmp(mem, original, sizeof mem));
    cpu.PB=1;
    cpu.X=0x1ffd;
    observed=1;
    assert(!REGION(&cpu,cpu.S) && !memcmp(mem,original,sizeof mem));
    observed=0;
    cpu.S=0x42;
    assert(!REGION(&cpu,cpu.S) && !memcmp(mem,original,sizeof mem));
    cpu.S=0x1ff;
    mem[0x1ffe]=0x35;
    assert(!REGION(&cpu,cpu.S));
    assert(cpu.X==0x1ffe && cpu.A==0x35 && !cpu._flag_Z && cpu.S==0x1ff && cpu.host_return_valid);
    assert(mem[0x40]==0 && mem[0x41]==0 && mem[0x1ff]==1 && mem[0x1fe]==0x80 && mem[0x1fd]==3);
    assert(mem[0x1fc]==0x81 && mem[0x1fb]==2);
    cpu.X=0x80;
    mem[0x81]=3; mem[0x82]=1;
    assert(REGION(&cpu,cpu.S));
    assert(cpu.X==0x83 && !cpu.A && cpu._flag_Z && (cpu.P & CPU_P_Z));
    assert(mem[0x40]==3 && mem[0x41]==3);
    return 0;
}
`, "REGION(", name+"(")
	for _, threaded := range []bool{false, true} {
		compileLocality(t, c, src, threaded)
	}
}

func TestRegionHelperCanonicalValues(t *testing.T) {
	c := NewCompactCatalog()
	c.Semantic.RegionState = true
	key := ir.HandlerKey{Address: 0x8000}
	plan := func(id int, offset uint32) *regions.StatePlan {
		v := ir.Value{ID: id}
		return &regions.StatePlan{Root: key, Outputs: ir.ChangedA, Blocks: []regions.StateNode{{
			PC: key.Address, Last: key.Address + 2, Next: regions.Leave, Widths: []uint8{0},
			Body: [][]ir.Op{{ir.Read{Out: v, Width: 2, Seg: ir.SegRef{Kind: ir.Direct, Offset: offset}}, ir.WriteReg{Reg: ir.A, Width: 2, Src: v}}},
		}}}
	}
	emit := func(p *regions.StatePlan) string {
		name, err := c.RegionHelper(p)
		if err != nil {
			t.Fatal(err)
		}
		return name
	}
	first, second := plan(27, 0x10), plan(135, 0x10)
	if emit(first) == emit(second) {
		t.Fatal("fixture has no distinct temporary IDs")
	}
	c.Semantic.ShareRegionBodies = true
	name := emit(first)
	if name != emit(second) {
		t.Fatal("missed identical region body")
	}
	if first.Blocks[0].Body[0][0].(ir.Read).Out.ID != 27 {
		t.Fatal("mutated the borrowed graph")
	}
	if name == emit(plan(27, 0x11)) {
		t.Fatal("merged distinct addresses")
	}
	moved := plan(27, 0x10)
	moved.Root.Address++
	if name == emit(moved) {
		t.Fatal("merged distinct observer roots")
	}
	c.RegionState = map[ir.HandlerKey][]*regions.StatePlan{key: {first, second, moved}}
	counts := c.regionCounts(map[string]bool{name: true})
	if counts["share-region-bodies"] != 1 {
		t.Fatalf("wrong shared plan count %v", counts)
	}
	if c.regionCounts(map[string]bool{})["share-region-bodies"] != 0 {
		t.Fatal("counted an unused helper")
	}
}
