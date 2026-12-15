package codegen

import (
	"strings"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
	"github.com/DerrickGold/snesrecomp-go/internal/ir/regions"
)

func TestLookupLocalsAliasesAndCarry(t *testing.T) {
	x, y := ir.X, ir.Y
	value := ir.Value{ID: 1}
	dp := func(off uint32) ir.SegRef { return ir.SegRef{Kind: ir.Direct, Offset: off} }
	indirect := func(off uint32) ir.SegRef { return ir.SegRef{Kind: ir.DPIndirect, Offset: off, Index: &y} }
	copyAt := func(from, to ir.SegRef, width int) []ir.Op {
		return []ir.Op{ir.Read{Seg: from, Width: width, Out: value}, ir.Write{Seg: to, Width: width, Src: value}}
	}
	p := &regions.LookupPlan{
		LookupChain: regions.LookupChain{Bank: 0x7f, ExitDB: 0x82, DPBytes: 18},
		FinalPC:     0x8800, Guards: []uint32{17},
		Blocks: []regions.LookupBlock{
			{Next: 1, Taken: -1, Body: [][]ir.Op{
				copyAt(dp(4), dp(0), 2), copyAt(dp(6), dp(1), 1),
				copyAt(dp(14), dp(8), 2),
				copyAt(dp(16), dp(10), 2),
			}},
			{Next: 2, Taken: 1, Branch: &ir.CondBranch{Flag: ir.ZF, TakeIf: 0}, Body: [][]ir.Op{
				copyAt(indirect(0), ir.SegRef{Kind: ir.AbsoluteBank, Offset: 0x101, Index: &x}, 2),
				copyAt(indirect(10), dp(12), 2),
				{ir.IncReg{Reg: ir.X, Delta: 2}},
				{ir.IncReg{Reg: ir.Y, Delta: 2}},
				{ir.IncMem{Seg: dp(8), Width: 1, Delta: -1}},
			}},
			{Next: -1, Taken: -1, Body: [][]ir.Op{
				{ir.Read{Seg: dp(12), Width: 2, Out: value}, ir.WriteReg{Reg: ir.A, Src: value}},
			}},
		},
	}
	c := NewCompactCatalog()
	old, err := c.LookupHelper(p)
	if err != nil {
		t.Fatal(err)
	}
	c.Semantic.AlgorithmLoops = true
	local, err := c.LookupHelper(p)
	if err != nil {
		t.Fatal(err)
	}
	if old == local {
		t.Fatal("missing opt-in lookup lowering")
	}
	var body strings.Builder
	slots := beginLookupLocals(&body, p)
	if slots.width[0] != 0 || slots.width[8] != 1 || slots.width[10] != 2 {
		t.Fatal("partial pointer write, narrow counter, or stable pointer misclassified")
	}
	program := strings.NewReplacer("OLD(", old+"(", "LOCAL(", local+"(").Replace(checkedCPU + `
static int observed;
int sr_unobserved_wram(unsigned math){return !observed;}
int main(void){
    static uint8 mem[0x20000], ref[0x20000];
    for (unsigned d=0x21; d<0x80; d+=17) {
        for(unsigned i=0;i<sizeof mem;i++) mem[i]=(uint8)(i*7+d);
        uint8 *dp=mem+d;
        /* A byte write changes the high byte of the first pointer.
           Its first word crosses $7fffff. The next pointer reads the
           scatter result immediately after each store. */
        dp[4]=dp[6]=255; dp[5]=0;
        dp[14]=3;dp[15]=0x56;
        dp[16]=4;dp[17]=1;
        memcpy(ref,mem,sizeof mem);
        CpuState a={.ram=mem,.S=0x1ff,.X=3,.D=d,.DB=0x99,._flag_C=1}, b=a;
        observed=1;
        assert(!LOCAL(&a) && !memcmp(&a,&b,sizeof a) && !memcmp(mem,ref,sizeof mem));
        observed=0;
        b.ram=ref;
        assert(OLD(&b) && LOCAL(&a));
        assert(a.ram==mem && b.ram==ref && !memcmp(mem,ref,sizeof mem));
        assert(a.A==(uint16)(mem[3]|mem[4]<<8) && a.X==9 && a.Y==6);
        assert(dp[8]==0 && dp[9]==0x56 && mem[0x10104]==mem[0x1ffff] && mem[0x10105]==mem[0]);
        b.ram=mem;
        assert(!memcmp(&a,&b,sizeof a));
    }
    return 0;
}`)
	for _, threaded := range []bool{false, true} {
		compileLocality(t, c, program, threaded)
	}
}
