package script

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The only static route to the second handler uses X=$9020. A public
// hook can hand it a completely different X, even one outside the roots.
func TestAutomaticScriptPublicRejoin(t *testing.T) {
	f := newDiscoveryFixture(t)
	f.add(0x8100, 0xa2, 0, 0x90, 0xfc, 0, 0, 0x60)
	f.add(0x8200, 0xa2, 0x20, 0x90, 0xfc, 0, 0, 0x60)
	f.add(0x8300, 0xe6, 0x40, 0x60) // original INC $40; RTS
	f.p.Entries[0x8300] = []string{"hle_func_if:SwapCursor:CanSwap:source"}
	f.add(0x8400, 0xbc, 2, 0, 0x84, 0x44, 0x60) // LDY 2,X; STY $44; RTS
	f.put(0x9000, 0x8300)
	f.put(0x9020, 0x8400, 0x1234)
	f.put(0x9042, 0x6789)
	d, h, err := f.p.Discover(f.image, false)
	if err != nil || !slices.Contains(d.Opaque, "8300") || !slices.Contains(d.Heads, "8400") ||
		strings.Contains(h, "CanSwap") || strings.Contains(h, "SwapCursor") {
		t.Fatalf("expected public hook and compiled continuation: %+v, %v", d, err)
	}
	cc, err := exec.LookPath("cc")
	if err != nil {
		t.Skip("C compiler required")
	}
	// Stand in for one public dispatch. The wrapper owns predicate,
	// original body, and hook. Only its handoff leaves a live frame.
	const harness = `
#include <assert.h>
uint32 g_sr_current_guest_block;
static _Alignas(2) uint8 low[0x2000];
static int predicates, hooks, resumes;
enum { rejoin, declined, unknown } mode;
static uint16 word(unsigned addr) { return low[addr] | (low[addr+1]<<8); }
uint16 cpu_read16(CpuState *cpu, uint8 bank, uint16 addr) {
    assert(bank==cpu->DB && (addr==0x9022 || addr==0x9042));
    return addr==0x9022 ? 0x1234 : 0x6789;
}
bool sr_script_available(CpuState *cpu, unsigned depth) {
    assert(depth>=2);
    return !cpu->x_flag && !cpu->m_flag;
}
int sr_script_resume_next(CpuState *cpu,uint32 target,uint32 site,uint16 entry_s,
                          uint32 jsr,uint32 *dest,uint32 *next) {
    assert(target==0x808300 && site==jsr && jsr==0x808103 && entry_s==0x212);
    assert(cpu->S==0x1fd && word(0x1fe)==0x8105 && cpu->host_return_valid);
    assert(cpu->X==0x9000 && !predicates++);
    if(mode==declined){
        low[0x40]++;
        cpu->S+=2;
        return -1;
    }
    assert(!hooks++);
    cpu->X=0x9040;
    *dest=mode==rejoin ? 0x808400 : 0x808600;
    *next=0x808310;
    return -3;
}
int sr_script_resume(CpuState *cpu,uint32 target,uint32 site,uint16 entry_s,uint32 jsr) {
    assert(mode==unknown && !resumes++ && target==0x808600 && site==0x808310);
    assert(entry_s==0x212 && jsr==0x808103 && cpu->X==0x9040 && cpu->S==0x1fd);
    cpu->S+=2;
    return -1;
}
int main(void) {
    for (unsigned db=0; db<=0x80; db+=0x80) {
        for(mode=rejoin; mode<=unknown; mode++){
            CpuState cpu={0};
            cpu.PB=0x80;cpu.DB=db;cpu.ram=low;cpu.S=0x1ff;cpu.X=0x9020;
            predicates=hooks=resumes=0;
            memset(low,0,sizeof low);
            SrScriptBatch batch={0};
            assert(sr_try_script_batch(&cpu,0x212,0x808203,&batch)==-1);
            assert(batch.owner==&cpu && word(0x44)==0x1234 && !predicates);
            cpu.X=0x9000;
            assert(sr_try_script_batch(&cpu,0x212,0x808103,&batch)==-1);
            assert(!batch.owner && cpu.S==0x1ff && word(0x1fe)==0x8105);
            assert(predicates==1 && hooks==(mode!=declined) && resumes==(mode==unknown));
            assert(word(0x40)==(mode==declined));
            assert(cpu.X==(mode==declined ? 0x9000 : 0x9040));
            assert(word(0x44)==(mode==rejoin ? 0x6789 : 0x1234));
            assert(cpu.Y==word(0x44));
        }
    }
    // The DB mirror is allowed, a mirrored source or PB is not.
    for(int k=0;k<6;k++){
        CpuState cpu={0},before;
        uint8 saved[sizeof low];
        cpu.PB=k==0?0:0x80;cpu.DB=k==1?0x81:0;cpu.ram=low;cpu.S=0x1ff;
        cpu.X=k==2?0x9040:0x9000;cpu.x_flag=k==3;cpu.m_flag=k==4;
        memcpy(&before,&cpu,sizeof cpu);memcpy(saved,low,sizeof low);
        predicates=hooks=resumes=0;
        assert(sr_try_script_call(&cpu,0x212,k==5?0x008103:0x808103)==-2);
        assert(!predicates && !hooks && !resumes);
        assert(!memcmp(&before,&cpu,sizeof cpu) && !memcmp(saved,low,sizeof low));
    }
}
`
	dir := t.TempDir()
	src, bin := filepath.Join(dir, "automatic.c"), filepath.Join(dir, "automatic")
	if err := os.WriteFile(src, []byte(h+harness), 0600); err != nil {
		t.Fatal(err)
	}
	flags := strings.Fields("-std=c11 -O2 -DSNESRECOMP_COMPACT_SHIPPING=1 -DSNESRECOMP_BLOCK_TRACE_MODE=2 -DSNESRECOMP_FAST_BUS=0 -I../../runtime/include")
	if out, err := exec.CommandContext(t.Context(), cc, append(flags, src, "-o", bin)...).CombinedOutput(); err != nil {
		t.Fatalf("compile generated C: %v\n%s", err, out)
	}
	if out, err := exec.CommandContext(t.Context(), bin).CombinedOutput(); err != nil {
		t.Fatalf("execute generated C: %v\n%s", err, out)
	}
}
