package codegen

import (
	"strings"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
	"github.com/DerrickGold/snesrecomp-go/internal/ir/regions"
)

// One branch exits before the flag update. The other may run the entire
// cycle several times. Neither path has a call or a private stack image.
func TestGraphStateExitPublication(t *testing.T) {
	key := func(i int) ir.HandlerKey { return ir.HandlerKey{Address: 0x8000 + uint32(8*i)} }
	block := func(i int, body ...[]ir.Op) regions.Block {
		return regions.Block{Start: key(i), Last: key(i), Body: body, PCs: []uint32{key(i).Address}}
	}
	branch := func(next, taken int) ir.FlowExit {
		return ir.FlowExit{Edges: []ir.FlowEdge{
			{Kind: ir.FlowNext, Target: next, PC: key(next).Address},
			{Kind: ir.FlowTaken, Target: taken, PC: key(taken).Address},
		}}
	}
	u := &regions.Unit{Key: key(0), Blocks: []regions.Block{
		block(0, []ir.Op{ir.IncReg{Reg: ir.Y, Delta: 1}}, []ir.Op{ir.IncReg{Reg: ir.X, Delta: -1}}, []ir.Op{ir.CondBranch{Flag: ir.C, TakeIf: 1}}),
		block(1, []ir.Op{ir.SetFlag{Flag: ir.V, Value: 1}}, []ir.Op{ir.CondBranch{Flag: ir.ZF, TakeIf: 0}}),
		block(2, []ir.Op{ir.Stop{}}), block(3, []ir.Op{ir.Stop{}}),
	}}
	u.Blocks[0].Exit = branch(1, 3)
	u.Blocks[1].Exit = branch(2, 0)
	// The continuation overwrites Y before reading it.
	u.Blocks[3].State = &ir.StateFacts{In: ir.ChangedX | ir.ChangedN | ir.ChangedZ}
	g, err := regions.Discover([]*regions.Unit{u})
	if err != nil {
		t.Fatal(err)
	}
	if len(g.StatePlans()) != 0 {
		t.Fatal("legacy mode added a local helper")
	}
	plans := g.GraphPlans()[u.Key]
	if len(plans) != 1 || len(plans[0].Exits) != 2 || plans[0].Kind != "loop" || plans[0].StackBytes != 0 || plans[0].Exits[1].Dirty&ir.ChangedY != 0 {
		t.Fatalf("unexpected continuation contracts %+v", g.State)
	}
	c := NewCompactCatalog()
	c.Semantic.RegionState, c.Semantic.GraphState = true, true
	name, err := c.RegionHelper(plans[0])
	if err != nil {
		t.Fatal(err)
	}
	src := strings.ReplaceAll(checkedCPU+`
static int observed;
int sr_unobserved_wram(unsigned math){ return !observed; }
int main(void){
    static uint8 mem[0x20000];
    CpuState cpu={.S=0x1ff,.X=3,.Y=4,.ram=mem,._flag_C=1};
    CpuState before=cpu;
    observed=1;
    assert(!REGION(&cpu,cpu.S) && !memcmp(&cpu,&before,sizeof cpu));
    observed=0;
    assert(REGION(&cpu,cpu.S)==2);
    assert(cpu.X==2 && cpu.Y==4 && !cpu._flag_Z && !cpu._flag_V && cpu._flag_C && !cpu.P);
    cpu._flag_C=0;
    assert(REGION(&cpu,cpu.S)==1);
    assert(!cpu.X && cpu.Y==6 && cpu._flag_Z && cpu._flag_V && (cpu.P & CPU_P_V));
    assert(cpu.S==0x1ff && !cpu.host_return_valid);
    return 0;
}
`, "REGION(", name+"(")
	for _, threaded := range []bool{false, true} {
		compileLocality(t, c, src, threaded)
	}
}

// Speculative local loops have no stack image. A late address miss must
// preserve prior complete iterations exactly once and undo the last store.
func TestGraphStateWRAMRollback(t *testing.T) {
	key := ir.HandlerKey{Address: 0x8000}
	end := ir.HandlerKey{Address: 0x8010}
	x, v := ir.X, ir.Value{ID: 1}
	b := regions.Block{Start: key, Last: key, PCs: []uint32{key.Address}, Body: [][]ir.Op{
		{ir.IncMem{Seg: ir.SegRef{Kind: ir.Direct, Offset: 0x28}, Width: 1, Delta: 1}},
		{ir.IncReg{Reg: ir.X, Delta: 1}},
		{ir.Read{Seg: ir.SegRef{Kind: ir.Direct, Index: &x}, Width: 2, Out: v}, ir.WriteReg{Reg: ir.A, Src: v}, ir.SetNZ{Src: v, Width: 2}},
		{ir.CondBranch{Flag: ir.ZF, TakeIf: 0}},
	}}
	b.Exit.Edges = []ir.FlowEdge{{Kind: ir.FlowNext, Target: 1, PC: end.Address}, {Kind: ir.FlowTaken, Target: 0, PC: key.Address}}
	g, err := regions.Discover([]*regions.Unit{{Key: key, Blocks: []regions.Block{b, {Start: end, Last: end, PCs: []uint32{end.Address}}}}})
	if err != nil {
		t.Fatal(err)
	}
	plans := g.GraphPlans()[key]
	if len(plans) != 1 || plans[0].StackBytes != 0 || plans[0].UndoWords != 1 {
		t.Fatal(plans)
	}
	c := NewCompactCatalog()
	name, err := c.RegionHelper(plans[0])
	if err != nil {
		t.Fatal(err)
	}
	src := strings.ReplaceAll(checkedCPU+`
int sr_unobserved_wram(unsigned math){ return 1; }
int main(void){
    static uint8 mem[0x20000];
    CpuState cpu={.S=0x1ff,.X=0x1ffe,.A=0x1234,.ram=mem};
    CpuState before=cpu;
    mem[0x1ffe]=1;
    assert(!REGION(&cpu,cpu.S));
    assert(!memcmp(&cpu,&before,sizeof cpu) && mem[0x28]==0);
    cpu.X=0x1ffd;
    assert(!REGION(&cpu,cpu.S));
    assert(cpu.X==0x1ffe && cpu.A==1 && !cpu._flag_Z && mem[0x28]==1);
    cpu.X=0x40;
    assert(REGION(&cpu,cpu.S)==1);
    assert(cpu.X==0x41 && cpu.A==0 && cpu._flag_Z && mem[0x28]==2);
    assert(cpu.S==0x1ff && !cpu.host_return_valid);
    return 0;
}
`, "REGION(", name+"(")
	for _, threaded := range []bool{false, true} {
		compileLocality(t, c, src, threaded)
	}
}
