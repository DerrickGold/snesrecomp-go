package script

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestSharedCallAndRestoredCursor(t *testing.T) {
	f := newDiscoveryFixture(t)
	f.add(0x8200, 0xfc, 0, 0, 0x60)
	// PHX; LDY 2,X; TYX; JSR (2,X); PLX; INX twice; JMP (4,X).
	// Different offsets distinguish a real post-PLX cursor from the child.
	f.add(0x8800, 0xda, 0xbc, 2, 0, 0xbb, 0xfc, 2, 0, 0xfa, 0xe8, 0xe8, 0x7c, 4, 0)
	f.add(0x8900, 0xa5, 0x40, 0x8d, 0xfc, 1, 0x60) // change saved X in WRAM
	f.add(0x8980, 0x60)
	f.p.Entries[0x8980] = []string{"hle_func_if:Child:CanChild:source"}
	f.put(0x9102, 0x8900)
	f.put(0x9112, 0x8980)
	for j := uint16(0); j < 18; j++ {
		child, dest := uint16(0x9100), 0x8a00+j*16
		if j == 1 {
			child = 0x9110
		}
		f.put(0x9200+j*16, 0x8800, child, 0, dest)
		f.add(dest, 0xa9, byte(j), 0x10, 0x85, 0x42, 0x60)
	}
	f.p.Entries[0x8b10] = []string{"hle_func_if:Tail:CanTail:source"}
	// Child is in ROM, but $FFFA + 2 + 4 wraps to a live bank-zero mirror.
	f.put(0xfffa, 0x8800, 0x9100)
	q, err := f.p.plan(f.image, Config{Automatic: true, Sites: []uint16{0x8200}, Heads: []uint16{0x8800}})
	if err != nil {
		t.Fatal(err)
	}
	h := q.render()
	if strings.Count(h, "from,cursor,handler,tail") != 1 || strings.Contains(h, "CanChild") || strings.Contains(h, "CanTail") {
		t.Fatal("expected one shared table and two opaque hooks")
	}
	alias := selectorAlias(t, keys(q.layers[0].blocks[0x8800].loads[0x8801]), 0x9200)
	cc, err := exec.LookPath("cc")
	if err != nil {
		t.Skip("C compiler required")
	}
	const harness = `
#include <assert.h>
uint32 g_sr_current_guest_block;
static _Alignas(2) uint8 low[0x2000];
static unsigned children, tails, reads;
static uint16 restored, missTarget;
bool sr_script_available(CpuState *cpu,unsigned depth) {
    return cpu->S==0x1ff && depth==3;
}
uint16 cpu_read16(CpuState *cpu,uint8 bank,uint16 addr) {
    assert(0 && "unexpected unfused operand read"); return 0;
}
uint8 cpu_read8(CpuState *cpu,uint8 bank,uint16 addr) {
    assert(missTarget && bank==cpu->PB && reads<2 && addr==(uint16)(restored+6+reads));
    return (uint8)(missTarget>>(8*reads++));
}
int sr_script_child(CpuState *cpu,uint32 target,uint32 site,uint32 jsr,uint16 entry_s,
                    uint32 outer_jsr,uint32 outer_target,uint32 suffix,uint16 base,unsigned inc) {
    assert(!children++ && target==0x808980 && site==0x808805 && site==jsr);
    assert(outer_jsr==0x808200 && outer_target==0x808800 && entry_s==0x234);
    assert(suffix==0x80880b && base==4 && inc==2 && cpu->S==0x1f9);
    assert(sr_sc_word(cpu,0x1fc)==0x9210 && cpu->X==0x9110);
    sr_sc_store(cpu,0x1fc,restored);cpu->X=0x7777;cpu->S+=2;
    return -1;
}
int sr_script_resume_next(CpuState *cpu,uint32 target,uint32 site,uint16 entry_s,
                          uint32 jsr,uint32 *dest,uint32 *next) {
    assert(!tails++ && site==0x80880b && target==0x808b10 && jsr==0x808200);
    assert(cpu->X==0x9312 && cpu->S==0x1fd && entry_s==0x234);
    sr_sc_store(cpu,0x42,0x1011);cpu->S+=2;
    return -1;
}
int sr_script_resume(CpuState *cpu,uint32 target,uint32 site,uint16 entry_s,uint32 jsr) {
    assert(0 && "unexpected second dispatch"); return -1;
}
static void check(uint16 start,uint16 saved,unsigned j,uint16 miss) {
    CpuState cpu={0}; SrScriptBatch batch={0};
    memset(low,0,sizeof low); children=tails=reads=0; restored=saved; missTarget=miss;
    cpu.PB=0x80;cpu.DB=j&1 ? 0 : 0x80;cpu.X=start;cpu.S=0x1ff;cpu.ram=low;
    sr_sc_store(&cpu,0x40,saved);
    assert(sr_try_script_batch(&cpu,0x234,0x808200,&batch)==-1);
    assert(cpu.X==(uint16)(saved+2) && cpu.S==0x1ff && sr_sc_word(&cpu,0x42)==0x1000+j);
    assert(sr_sc_word(&cpu,0x1fa)==0x8807 && sr_sc_word(&cpu,0x1fc)==saved);
    assert(sr_sc_word(&cpu,0x1fe)==0x8202 && reads==(miss ? 2u : 0u));
    assert(children==(start==0x9210) && tails==(j==17));
    assert((batch.owner==&cpu)==(!children && !tails));
}
int main(void) {
    for(unsigned j=0;j<18;j++) check(0x9200+j*16,0x9200+j*16,j,0);
    check(0x9200,0x9220,2,0);       // new cursor, different compiled tail
    check(0x9210,0x9310,17,0);      // opaque child redirects to a public hook
    check(0x9200,ALIAS,3,0x8a30);   // same occupied slot, different live key
    check(0x9210,0,4,0x8a40);       // empty marker, no constant
    check(0xfffa,0xfffa,5,0x8a50);  // valid child, non-ROM suffix
    check(0x9200,0xfff9,6,0x8a60);  // bank-wrapped word at $ffff
}
`
	dir := t.TempDir()
	src, bin := filepath.Join(dir, "suffix.c"), filepath.Join(dir, "suffix")
	if err := os.WriteFile(src, []byte(h+fmt.Sprintf("\n#define ALIAS 0x%04xu\n", alias)+harness), 0600); err != nil {
		t.Fatal(err)
	}
	flags := strings.Fields("-std=c11 -O2 -DSNESRECOMP_COMPACT_SHIPPING=1 -DSNESRECOMP_BLOCK_TRACE_MODE=2 -DSNESRECOMP_FAST_BUS=0 -I../../runtime/include")
	if out, err := exec.CommandContext(t.Context(), cc, append(flags, src, "-o", bin)...).CombinedOutput(); err != nil {
		t.Fatalf("compile suffix: %v\n%s", err, out)
	}
	run := exec.CommandContext(t.Context(), bin)
	run.Dir = dir
	if out, err := run.CombinedOutput(); err != nil {
		t.Fatalf("execute suffix: %v\n%s", err, out)
	}
}
