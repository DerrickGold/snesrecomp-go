package codegen

import (
	"github.com/DerrickGold/snesrecomp-go/internal/ir"
	"testing"
)

func TestCountdownGuard(t *testing.T) {
	x, v := ir.X, ir.Value{ID: 1}
	body := [][]ir.Op{
		{ir.ReadReg{Reg: ir.A, Out: v}, ir.Write{Seg: ir.SegRef{Kind: ir.Direct, Index: &x}, Src: v, Width: 2}},
		{ir.IncReg{Reg: x, Delta: 2}}, {ir.IncReg{Reg: ir.Y, Delta: -2}},
	}
	g := memoryCycle(t, body, ir.ZF)
	g.Policy.Countdown = true
	g.MemoryPlans(false)
	memoryHelper(t, g, `
int sr_unobserved_wram(unsigned math){return 1;}
int main(void){
 static uint8 mem[0x20000],ref[0x20000];
 CpuState c={.S=0x1ff,.A=0x1234,.ram=mem,.X=0x1ffc,.Y=4};
 for(int i=0;i<4;i++){
 CpuState r=c; if(i==0)r.Y=0;if(i==1)r.Y=3;if(i==2)r.X++;if(i==3)r.X=0xffff;
 CpuState before=r;assert(!EXEC(&r,r.S)&&!memcmp(&r,&before,sizeof r)&&!memcmp(mem,ref,sizeof mem));
 }
 assert(EXEC(&c,c.S)==1 && c.Y==0 && c.X==0x2000 && c._flag_Z);
 assert(mem[0x1ffc]==0x34&&mem[0x1fff]==0x12);return 0;
}`)
}
func TestRegionStackGuard(t *testing.T) {
	y, v, zero := ir.Y, ir.Value{ID: 1}, uint8(0)
	body := [][]ir.Op{
		{ir.PushReg{Reg: ir.X, StaticX: &zero}}, {ir.SepFlags{Mask: 0x20}}, {ir.RepFlags{Mask: 0x20}},
		{ir.ReadReg{Reg: ir.A, Out: v}, ir.Write{Seg: ir.SegRef{Kind: ir.Direct, Index: &y}, Src: v, Width: 2}},
		{ir.PullReg{Reg: ir.X, StaticX: &zero}}, {ir.IncReg{Reg: y, Delta: -2}},
	}
	g := memoryCycle(t, body, ir.ZF)
	g.Policy.Stack = true
	g.MemoryPlans(false)
	memoryHelper(t, g, `
int sr_unobserved_wram(unsigned math){return 1;}
int main(void){
 static uint8 mem[0x20000],ref[0x20000];
 CpuState c={.S=0x1ff,.D=0x1fa,.A=0x1234,.ram=mem,.X=0x3456,.Y=4};
 CpuState before=c;assert(!EXEC(&c,c.S)&&!memcmp(&c,&before,sizeof c)&&!memcmp(mem,ref,sizeof mem));
 c.D=0x10;
 assert(EXEC(&c,c.S)==1 && c.Y==0 && c.X==0x3456 && c._flag_Z && c.S==0x1ff);
 assert(mem[0x12]==0x34&&mem[0x15]==0x12&&mem[0x1fe]==0x56&&mem[0x1ff]==0x34);return 0;
}`)
	for _, bad := range [][][]ir.Op{body[1:], append(append([][]ir.Op{}, body[:4]...), body[5:]...)} {
		g = memoryCycle(t, bad, ir.ZF)
		g.Policy.Stack = true
		g.MemoryPlans(false)
		if len(g.State) != 0 {
			t.Fatal("unbalanced stack accepted")
		}
	}
}

func TestCountdownSignAndLateAccess(t *testing.T) {
	x, v := ir.X, ir.Value{ID: 1}
	store := []ir.Op{ir.ReadReg{Reg: ir.A, Out: v}, ir.Write{Seg: ir.SegRef{Kind: ir.Direct, Index: &x}, Src: v, Width: 2}}
	inc := []ir.Op{ir.IncReg{Reg: x, Delta: 2}}
	dec := []ir.Op{ir.IncReg{Reg: ir.Y, Delta: -1}}
	g := memoryCycle(t, [][]ir.Op{store, inc, dec}, ir.N)
	g.Policy.Countdown = true
	g.MemoryPlans(false)
	memoryHelper(t, g, `
int sr_unobserved_wram(unsigned math){return 1;}
int main(void){
 static uint8 mem[0x20000];
 CpuState c={.S=0x1ff,.A=0x4321,.ram=mem,.X=0x1ffe,.Y=1};
 assert(!EXEC(&c,c.S) && !mem[0x1ffe]);
 c.Y=0x8000;assert(!EXEC(&c,c.S)&&!mem[0x1ffe]);
 c.Y=0;assert(EXEC(&c,c.S)==1&&c.Y==0xffff&&c.X==0x2000&&c._flag_N);
 assert(mem[0x1fff]==0x43);return 0;
}`)
	g = memoryCycle(t, [][]ir.Op{store, inc, store, dec}, ir.N)
	g.Policy.Countdown = true
	g.MemoryPlans(false)
	if len(g.State) != 0 {
		t.Fatal("access after cursor advance used the entry bound")
	}
}

func TestFixedStackAlias(t *testing.T) {
	y, v, zero := ir.Y, ir.Value{ID: 1}, uint8(0)
	g := memoryCycle(t, [][]ir.Op{
		{ir.PushReg{Reg: ir.X, StaticX: &zero}},
		{ir.ReadReg{Reg: ir.A, Out: v}, ir.Write{Seg: ir.SegRef{Kind: ir.WorkRAM, Offset: 0x1ff}, Src: v, Width: 2}},
		{ir.ReadReg{Reg: ir.A, Out: v}, ir.Write{Seg: ir.SegRef{Kind: ir.Direct, Index: &y}, Src: v, Width: 2}},
		{ir.PullReg{Reg: ir.X, StaticX: &zero}}, {ir.IncReg{Reg: y, Delta: -1}},
	}, ir.ZF)
	g.Policy.Stack = true
	g.MemoryPlans(false)
	memoryHelper(t, g, `
int sr_unobserved_wram(unsigned math){return 1;}
int main(void){
 static uint8 mem[0x20000],ref[0x20000];
 CpuState c={.S=0x1ff,.A=0x4321,.ram=mem,.X=0x1234,.Y=1};
 CpuState before=c;assert(!EXEC(&c,c.S)&&!memcmp(&c,&before,sizeof c)&&!memcmp(mem,ref,sizeof mem));
 c.S=0x201;assert(!EXEC(&c,c.S));
 c.S=0x202;assert(EXEC(&c,c.S)&&c.X==0x1234&&mem[0x1ff]==0x21);
 return 0;
}`)
}
