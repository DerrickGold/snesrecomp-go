package codegen

import (
	"strings"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
	"github.com/DerrickGold/snesrecomp-go/internal/ir/regions"
)

// Use the generated C, including the real private register image and restore
// sequence. The stub rejects any attempt to reach I/O or a word across banks.
func TestRegionAddresses(t *testing.T) {
	y := ir.Y
	stream := ir.SegRef{Kind: ir.AbsoluteBank, Index: &y}
	dst := ir.SegRef{Kind: ir.Direct, Offset: 0x30}
	v := ir.Value{ID: 1}
	ptr := ir.SegRef{Kind: ir.DPIndirect, Offset: 0x20}
	c := NewCompactCatalog()
	c.Semantic.RegionState = true
	plan := func(body [][]ir.Op, undo int) *regions.StatePlan {
		p := &regions.StatePlan{Root: ir.HandlerKey{Address: 0x018000}, End: ir.HandlerKey{Address: 0x018010},
			CheckDB: true, Inputs: ir.ChangedY, UndoWords: undo,
			Blocks: []regions.StateNode{{PC: 0x018000, Last: 0x01800d, Next: regions.Leave, Taken: regions.Retry, Body: body, Widths: make([]uint8, len(body))}},
		}
		p.PlanAddresses()
		return p
	}
	closed := plan([][]ir.Op{
		{ir.Read{Seg: stream, Width: 2, Out: v}, ir.Write{Seg: dst, Width: 2, Src: v}},
		{ir.IncMem{Seg: dst, Width: 2, Delta: 1}},
	}, 2)
	// Vulnerable to both a bad upper bound and incorrect truncation of bit 16.
	wide := plan([][]ir.Op{
		{ir.IncMem{Seg: stream, Width: 2, Delta: 1}},
		{ir.IncMem{Seg: stream, Width: 1, Delta: 1}},
		{ir.Read{Seg: ptr, Width: 2, Out: v}, ir.Write{Seg: dst, Width: 2, Src: v}},
	}, 3)
	alias := plan([][]ir.Op{
		{ir.Read{Seg: ptr, Width: 2, Out: v}, ir.Write{Seg: ir.SegRef{Kind: ir.Direct, Offset: 0x20}, Width: 2, Src: v}},
		{ir.Read{Seg: ptr, Width: 2, Out: v}, ir.Write{Seg: dst, Width: 2, Src: v}},
	}, 2)
	// A high-bank store can have the same low word as a live stack slot.
	stack := plan([][]ir.Op{{ir.IncMem{Seg: stream, Width: 2, Delta: 1}}}, 1)
	stack.StackBytes = 2
	stack.PlanAddresses()
	if !closed.Addresses.NoRetry || !wide.Addresses.WideUndo || alias.Addresses.NoRetry {
		t.Fatal("wrong transaction plans")
	}
	emit := func(p *regions.StatePlan) string {
		name, err := c.RegionHelper(p)
		if err != nil {
			t.Fatal(err)
		}
		return name
	}
	src := strings.NewReplacer("CLOSED(", emit(closed)+"(", "WIDE(", emit(wide)+"(", "ALIAS(", emit(alias)+"(", "STACK(", emit(stack)+"(").Replace(checkedCPU + `
static int observed, reads;
int sr_unobserved_wram(unsigned math) { return !observed; }
uint16 cpu_read16(CpuState *cpu, uint8 bank, uint16 a) {
    reads++;
    assert(a != 0xffff && bank==cpu->DB);
    if (bank==0x7e || bank==0x7f) return sr_read_wram16(cpu, ((bank & 1u) << 16) + a);
    assert(!(bank&0x40));
    if (a<0x1fff) return sr_read_wram16(cpu,a);
    assert(a>=0x8000);
    return 0x1234;
}
int main(void) {
    static uint8 mem[0x20000], snapshot[0x20000];
    CpuState cpu={.PB=0x81,.S=0x1ff,.ram=mem};
    // Sweep every DB and both sides of the mirror, ROM and word boundaries.
    const uint16 sites[]={0,0x1ffe,0x1fff,0x2000,0x6000,0x7fff,0x8000,0xfffe,0xffff};
    for (int b=0;b<256;b++) for (int i=0;i<sizeof sites/sizeof sites[0];i++) {
        uint16 y=sites[i];
        cpu.DB=b;
        cpu.Y=y;
        mem[0x30]=mem[0x31]=0;
        int wram=(b==0x7e || b==0x7f);
        int rom=!wram && y>=0x8000;
        int ok=y<0xffff && (wram || (!(b&0x40) && (y<0x1fff || rom)));
        reads=0;
        assert(CLOSED(&cpu,cpu.S)==ok && cpu.PB==0x81 && reads==ok);
        assert(sr_read_wram16(&cpu,0x30)==(ok ? (rom ? 0x1235 : 1) : 0));
    }
    cpu.DB=0x80; cpu.Y=0x8000; cpu.D=0x1fcf; reads=0;
    assert(!CLOSED(&cpu,cpu.S) && !reads);
    cpu.D=0; observed=1;
    assert(!CLOSED(&cpu,cpu.S) && !reads);
    observed=0;
    cpu.DB=0x7f; cpu.Y=0xfffe;
    sr_write_wram16(&cpu,0x1fffe,0x00ff);
    sr_write_wram16(&cpu,0x20,0xffff);
    memcpy(snapshot,mem,sizeof mem);
    CpuState old=cpu;
    assert(!WIDE(&cpu,cpu.S));
    assert(!memcmp(snapshot,mem,sizeof mem) && !memcmp(&old,&cpu,sizeof cpu));
    sr_write_wram16(&cpu,0x20,0xfffe);
    assert(WIDE(&cpu,cpu.S));
    assert(sr_read_wram16(&cpu,0x1fffe)==0x0101 && sr_read_wram16(&cpu,0x30)==0x0101);
    assert(!sr_read_wram16(&cpu,0xfffe));
    cpu.Y=0x1fe; cpu.DB=0x7e;
    memcpy(snapshot,mem,sizeof mem);
    assert(!STACK(&cpu,cpu.S) && !memcmp(snapshot,mem,sizeof mem));
    cpu.DB=0x7f;
    assert(STACK(&cpu,cpu.S) && !sr_read_wram16(&cpu,0x1fe));
    assert(sr_read_wram16(&cpu,0x101fe)==1);
    // A write to the pointer must invalidate its value, even if the
    // address of the pointer itself was checked at entry.
    cpu.DB=0;
    sr_write_wram16(&cpu,0x20,0x50);
    sr_write_wram16(&cpu,0x50,0x2100);
    memcpy(snapshot,mem,sizeof mem);
    assert(!ALIAS(&cpu,cpu.S) && !memcmp(snapshot,mem,sizeof mem));
    sr_write_wram16(&cpu,0x50,0x80);
    sr_write_wram16(&cpu,0x80,0xabcd);
    assert(ALIAS(&cpu,cpu.S) && sr_read_wram16(&cpu,0x30)==0xabcd);
    return 0;
}
`)
	for _, threaded := range []bool{false, true} {
		compileLocality(t, c, src, threaded)
	}
}
