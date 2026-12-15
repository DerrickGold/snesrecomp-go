package codegen

import (
	"strings"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// Compare the actual emitted fill with the stateful memory loop, including
// the guest's packed P byte, lazy flags, entry vetoes, and telemetry.
func TestFillHelper(t *testing.T) {
	c := NewCompactCatalog()
	var names []string
	add := func(label string, seg ir.SegRef, reg, flag ir.Reg, step int, stop uint32, m, x uint8, zero bool) {
		t.Helper()
		v, r := ir.Value{ID: 1}, ir.Value{ID: 2}
		seg.Index = &reg
		w, n := 2-int(m), 2-int(x)
		var source ir.Op = ir.ReadReg{Reg: ir.A, Out: v}
		if zero {
			source = ir.ConstI{Value: 0, Width: w, Out: v}
		}
		body := [][]ir.Op{{source, ir.Write{Seg: seg, Width: w, Src: v}}}
		for d := step; d != 0; {
			delta := 1
			if d < 0 {
				delta = -1
			}
			body = append(body, []ir.Op{ir.IncReg{Reg: reg, Delta: delta}})
			d -= delta
		}
		if step > 0 {
			body = append(body, []ir.Op{ir.ConstI{Value: stop, Width: n, Out: v}, ir.ReadReg{Reg: reg, Out: r}, ir.Alu{Kind: ir.Compare, LHS: r, RHS: v, Width: n}})
		}
		g := memoryCycleWidths(t, body, flag, m, x)
		if len(g.State) != 1 || g.State[0].Memory == nil {
			t.Fatalf("%s missing memory plan", label)
		}
		old, err := c.RegionHelper(g.State[0])
		if err != nil {
			t.Fatal(err)
		}
		g.AlgorithmPlans()
		g.FillPlans()
		if len(g.State) != 1 || g.State[0].Fill == nil {
			t.Fatalf("%s missing fill, loops %+v", label, g.Algorithms.Loops)
		}
		fast, err := c.RegionHelper(g.State[0])
		if err != nil {
			t.Fatal(err)
		}
		if old == fast || !strings.HasPrefix(fast, "sr_compact_region_state_") {
			t.Fatalf("%s missing specialized code", label)
		}
		// Odd strides can change parity on every iteration. Byte stores
		// and overlapping word stores must never select a halfword path.
		emitted := c.helpers[fast].body
		if strings.Contains(emitted, "__builtin_assume_aligned") != (w == 2 && step%2 == 0) {
			t.Fatalf("%s invalid alignment proof", label)
		}
		if !strings.Contains(emitted, "dst[i] = (uint8)value;") {
			t.Fatalf("%s missing portable fallback", label)
		}
		names = append(names, label+"_OLD", old, label+"_NEW", fast)
	}
	bank := byte(0x7f)
	add("WORD", ir.SegRef{Kind: ir.Direct}, ir.X, ir.ZF, 4, 1024, 0, 0, false)
	add("ODD", ir.SegRef{Kind: ir.Direct, Offset: 1}, ir.Y, ir.C, 2, 40, 0, 0, false)
	add("BYTE", ir.SegRef{Kind: ir.AbsoluteBank, Offset: 0x100}, ir.Y, ir.C, 3, 250, 1, 1, false)
	add("DESC", ir.SegRef{Kind: ir.AbsoluteBank, Offset: 0x100}, ir.X, ir.N, -2, 0, 1, 1, true)
	add("OVER", ir.SegRef{Kind: ir.Long, Bank: &bank, Offset: 0x4000}, ir.X, ir.ZF, 1, 29, 0, 0, false)
	add("ZERO", ir.SegRef{Kind: ir.WorkRAM, Offset: 0x14100}, ir.X, ir.ZF, -2, 0, 0, 0, false)
	src := strings.NewReplacer(names...).Replace("#define SNESRECOMP_REGION_TEST 1\n" + checkedCPU + `
static int observed,deny;
static unsigned events[5],hash;
int sr_unobserved_wram(unsigned math){return !observed;}
int sr_test_region(uint32 root,int kind,uint32 code,unsigned a,unsigned b,unsigned c,unsigned d){
    assert(root==0x8000 && kind>=0 && kind<5);
    events[kind]++;
    hash=hash*103u+kind+code+a*3u+b*7u+c*11u+d*13u;
    return !deny;
}
typedef int (*Loop)(CpuState *, uint16);
_Alignas(2) static uint8 mem[0x20002],image[0x20002];
static CpuState check(CpuState in,Loop old,Loop fill,int expected){
    CpuState a,b;
    memcpy(&a,&in,sizeof a);
    memcpy(&b,&in,sizeof b);
    memset(mem,0xe3,sizeof mem);
    memset(events,0,sizeof events);
    hash=0;g_sr_current_guest_block=1;
    assert(old(&a,a.S)==expected);
    uint32 pc=g_sr_current_guest_block;
    unsigned reference=hash;
    memcpy(image,mem,sizeof mem);
    memset(mem,0xe3,sizeof mem);
    memset(events,0,sizeof events);
    hash=0;g_sr_current_guest_block=1;
    assert(fill(&b,b.S)==expected);
    assert(!memcmp(mem,image,sizeof mem) && !memcmp(&a,&b,sizeof a));
    assert(hash==reference && pc==g_sr_current_guest_block);
    assert(b.P==in.P && b._flag_V==in._flag_V && b.host_return_valid==in.host_return_valid);
    if(!expected) {
        assert(!memcmp(&in,&b,sizeof b) && !events[1]);
        for(unsigned i=0;i<sizeof mem;i++) assert(mem[i]==0xe3);
    }else{
        assert(pc==0x8000 && events[0]==1 && events[1]==events[2]+1 && events[4]==1);
    }
    return b;
}
int main(void){
    CpuState s={.ram=mem,.S=0x1ff,.P=0x9c,.A=0x1234,._flag_N=1,._flag_V=1,.host_return_valid=1};
    for(unsigned start=0;start<1024;start+=4){
        s.X=start;s.D=start==0?0x1c02:(start&4)?3:2;
        CpuState b=check(s,WORD_OLD,WORD_NEW,1);
        assert(b.X==1024 && !b._flag_N && b._flag_C && b._flag_Z);
        assert(events[1]==(1024-start)/4);
        for(unsigned i=0;i<1022;i++){
            unsigned want=i<start?0xe3:i%4==0?0x34:i%4==1?0x12:0xe3;
            assert(mem[s.D+i]==want);
        }
    }
    /* Address parity includes the allocation, DP, static offset and
       entry index. Exercise both parities for ascending and descending
       cursors. The byte path is required even with an even stride. */
    for(unsigned misalign=0;misalign<2;misalign++){
        CpuState a=s;
        a.ram=mem+misalign;
        a.D=2;a.X=20;
        check(a,ZERO_OLD,ZERO_NEW,1);
        for(unsigned start=0;start<40;start++){
            a.Y=start;
            CpuState b=check(a,ODD_OLD,ODD_NEW,1);
            assert(b.Y==40+(start&1u) && b._flag_C && !b._flag_N);
            unsigned pos=misalign+3+start;
            assert(mem[pos]==0x34 && mem[pos+1]==0x12 && mem[pos-1]==0xe3);
        }
    }
    s.X=0;s.D=0;
    for(int i=0;i<7;i++){
        CpuState a=s;
        observed=i==0;deny=i==1;g_tailcall_context_valid=i==2;
        if(i==3)a.X=2;
        if(i==4)a.X=1024;
        if(i==5)a.D=0x1c03;
        if(i==6)a.m_flag=1;
        check(a,WORD_OLD,WORD_NEW,0);
    }
    check(s,OVER_OLD,OVER_NEW,1);
    assert(mem[0x14000]==0x34 && mem[0x1401c]==0x34 && mem[0x1401d]==0x12);
    s.X=14;
    CpuState z=check(s,ZERO_OLD,ZERO_NEW,1);
    assert(!z.X && z._flag_Z && !z._flag_C && !z._flag_N);
    s.X=13;check(s,ZERO_OLD,ZERO_NEW,0);
    s.m_flag=s.x_flag=1;
    s.DB=0x40;check(s,BYTE_OLD,BYTE_NEW,0);
    s.DB=0x7f;s.Y=249;
    z=check(s,BYTE_OLD,BYTE_NEW,1);
    assert(z.Y==252 && !z._flag_Z && !z._flag_N && z._flag_C && mem[0x101f9]==0x34);
    s.DB=0x80;s.Y=1;
    z=check(s,BYTE_OLD,BYTE_NEW,1);
    assert(z.Y==250 && z._flag_Z && mem[0x101]==0x34);
    s.DB=0x7e;s.X=22;s._flag_C=1;
    z=check(s,DESC_OLD,DESC_NEW,1);
    assert(z.X==254 && !z._flag_Z && z._flag_N && z._flag_C && !mem[0x100]);
    s.X=128;check(s,DESC_OLD,DESC_NEW,0);
    return 0;
}`)
	compileLocality(t, c, "#define SNESRECOMP_DISABLE_ALIGNED_FILLS 1\n"+src, false)
	for _, threaded := range []bool{false, true} {
		compileLocality(t, c, src, threaded)
	}
}
