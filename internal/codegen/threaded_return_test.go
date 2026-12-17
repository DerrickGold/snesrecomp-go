package codegen

import (
	"strings"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

func TestIndexedReturnStaging(t *testing.T) {
	x := ir.X
	v := ir.Value{ID: 4}
	pc := uint32(0x829100)
	branch := ir.CondBranch{Flag: ir.ZF, TakeIf: 1}
	seg := ir.SegRef{Kind: ir.Direct, Offset: 0x11}
	other := ir.SegRef{Kind: ir.Direct, Offset: 0x10, Index: &x}
	p := &ir.ThreadedReturn{Key: ir.HandlerKey{Address: 0x829200},
		Nodes: []ir.CallbackNode{
			{Branch: &branch, Preflight: true, Body: [][]ir.Op{
				{ir.ReadReg{Reg: ir.A, Out: v}, ir.Write{Seg: seg, Width: 2, Src: v}},
				{ir.IncReg{Reg: ir.Y, Delta: 1}},
			}, Memory: ir.WRAMBlock{Guards: []ir.WRAMGuard{{Direct: true, Limit: 0x1fed}}, Writes: 1}},
			{Branch: &branch, Body: [][]ir.Op{
				{ir.Read{Seg: other, Width: 2, Out: v}, ir.WriteReg{Reg: ir.A, Src: v}, ir.SetNZ{Src: v, Width: 2}},
			}},
		}, RTS: []uint32{0x82922a, 0x82922b}, Take: []int{1, 0}}
	c := NewCompactCatalog()
	c.ThreadedCalls = true
	c.IndexedReturns = map[uint32][]*ir.ThreadedReturn{pc: {p}}
	name := c.indexedGuard(pc)
	if name == "" {
		t.Fatal("no guard")
	}
	src := strings.ReplaceAll(checkedCPU+`
static uint8 ram[0x20000], before[0x20000];
static void reject(CpuState *r, uint32 target) {
 CpuState snapshot = *r;
 memcpy(before,ram,sizeof ram);
 g_sr_current_guest_block = 9;
 assert(!GUARD(r,target));
 assert(g_sr_current_guest_block==9 && !memcmp(r,&snapshot,sizeof *r) && !memcmp(before,ram,sizeof ram));
}
int main(void) {
 CpuState r={.PB=0x82,.A=0xabcd,.ram=ram,.S=0x1fc,.X=4};
 unsigned t=0x829200;
 reject(&r,t+1);
 reject(&r,t); /* zero load: continuation is not RTS */
 r.x_flag=1;reject(&r,t); r.x_flag=0;
 r.D=0x1fee;reject(&r,t);r.D=0;
 for(unsigned i=0;i<3;i++){r.X=i;ram[0x10+i]=1;reject(&r,t);}
 r.X=0x1ff0;reject(&r,t);
 r.X=4;ram[0x14]=1;
 for(unsigned i=0xf;i<=0x11;i++){r.S=i;reject(&r,t);}
 r.S=0x1fc;
 assert(GUARD(&r,t));
 assert(r.Y==1 && r.A==1 && ram[0x11]==0xcd && ram[0x12]==0xab);
 assert(g_sr_current_guest_block==0x82922b && r.S==0x1fc);
 r.Y=0xffff; r.A=0x5665;
 assert(GUARD(&r,t));
 assert(!r.Y && r.A==0x5665 && ram[0x11]==0x65 && ram[0x12]==0x56 && g_sr_current_guest_block==0x82922a);
 return 0;
}
`, "GUARD(", name+"(")
	for _, threaded := range []bool{false, true} {
		compileLocality(t, c, src, threaded)
	}
}
