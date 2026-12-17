package script

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestAutomaticPublicHintsExtendInternalCursorProof(t *testing.T) {
	f := newDiscoveryFixture(t)
	f.add(0x8100, 0xfc, 0, 0, 0x60)
	// Both predecessors advance the cursor to the next record. Only
	// $8200 can contribute a real internal edge. $8300 is a public hook.
	for _, pc := range []uint16{0x8200, 0x8300} {
		f.add(pc, 0xe8, 0xe8, 0x7c, 0, 0)
	}
	f.p.Entries[0x8300] = []string{"hle_func_if:Pick:Ready:source"}
	// Shared continuation: LDY 2,X; STY $44; INX four times; JMP (0,X).
	f.add(0x8400, 0xbc, 2, 0, 0x8c, 0x44, 0, 0xe8, 0xe8, 0xe8, 0xe8, 0x7c, 0, 0)
	f.add(0x8500, 0xe6, 0x46, 0x60)
	f.add(0x8600, 0xe6, 0x48, 0x60)
	f.put(0x9000, 0x8200, 0x8400, 0x5678, 0x8500)
	f.put(0x9020, 0x8300, 0x8400, 0x5678, 0x8600)
	f.put(0x9040, 0x8300, 0x8400, 0x5678, 0x8500)
	f.put(0x9032, 0x8400, 0xaaaa, 0x8500) // no predecessor, outside the proof
	q, err := f.p.plan(f.image, Config{Automatic: true, Sites: []uint16{0x8100}, Heads: []uint16{0x8200, 0x8300}})
	if err != nil {
		t.Fatal(err)
	}
	in := q.inputs()[0x8400]
	if !slices.Equal(keys(q.rejoins[0x8400]), []uint16{0x9022, 0x9042}) ||
		!slices.Equal(keys(in), []uint16{0x9002, 0x9022, 0x9042}) {
		t.Fatalf("public candidates %x, merged inputs %x", keys(q.rejoins[0x8400]), keys(in))
	}
	h := q.render()
	_, b, start := strings.Cut(h, "h8400_8400:")
	b, _, end := strings.Cut(b, "h8500_8500:")
	if !start || !end || strings.Contains(h, "h8300_8300:") || strings.Count(h, "h8400_8400:") != 1 ||
		!strings.Contains(b, "0x5678u") || strings.Contains(b, "cpu_read16") ||
		!strings.Contains(b, "goto h8500_8500;") || !strings.Contains(b, "goto h8600_8600;") {
		t.Fatalf("expected a shared folded load and both direct tails:\n%s", b)
	}
	// Even with public hints, opening the internal edge invalidates the proof.
	for x := uint16(0x9200); x < 0x9210; x++ {
		q.layers[0].blocks[0x8200].cursors[0x8202][x] = 0x8400
	}
	if len(q.inputs()[0x8400]) != 0 {
		t.Fatal("public hints overrode an open internal edge")
	}
	cc, err := exec.LookPath("cc")
	if err != nil {
		t.Skip("C compiler required")
	}
	const harness = `
#include <assert.h>
uint32 g_sr_current_guest_block;
static _Alignas(2) uint8 low[0x2000];
static unsigned hooks, resumes, cursor;
bool sr_script_available(CpuState *cpu, unsigned depth) {
    return depth==3 && cpu->S==0x1ff;
}
int sr_script_resume_next(CpuState *cpu,uint32 target,uint32 site,uint16 entry_s,
                          uint32 jsr,uint32 *dest,uint32 *next) {
    assert(!hooks++ && site==jsr && jsr==0x808100 && target==0x808300);
    assert(cpu->X==0x9020 && cpu->S==0x1fd && entry_s==0x212);
    cpu->X=cursor; cpu->Y=0xcafe; low[0x40]++;
    *dest=0x808400; *next=0x808302;
    return -3;
}
int sr_script_resume(CpuState *cpu,uint32 dest,uint32 next,uint16 entry_s,uint32 jsr) {
    assert(!resumes++ && hooks==1 && cursor==0x9032 && cpu->X==cursor);
    assert(dest==0x808400 && next==0x808302 && entry_s==0x212 && jsr==0x808100);
    assert(cpu->S==0x1fd && cpu->Y==0xcafe && low[0x40]==1);
    assert(!sr_sc_word(cpu,0x44) && !low[0x46] && !low[0x48]);
    cpu->S+=2;
    return -1;
}
int main(void) {
    const unsigned cases[]={0x9002,0x9022,0x9042,0x9032};
    for(unsigned i=0;i<4;i++) {
        CpuState cpu={0}; SrScriptBatch batch={0};
        memset(low,0,sizeof low);hooks=resumes=0;cursor=cases[i];
        // The same hook input can return a different live X each time.
        cpu.PB=0x80;cpu.ram=low;cpu.S=0x1ff;cpu.X=i ? 0x9020 : 0x9000;
        assert(sr_try_script_batch(&cpu,0x212,0x808100,&batch)==-1);
        assert(hooks==(i!=0) && low[0x40]==hooks && resumes==(cursor==0x9032));
        assert((batch.owner==&cpu)==(i==0) && cpu.S==0x1ff && sr_sc_word(&cpu,0x1fe)==0x8102);
        if(!resumes) {
            assert(cpu.X==cursor+4 && cpu.Y==0x5678 && sr_sc_word(&cpu,0x44)==0x5678);
            assert(low[0x46]==(cursor!=0x9022) && low[0x48]==(cursor==0x9022));
        }
    }
}
`
	dir := t.TempDir()
	src, bin := filepath.Join(dir, "hints.c"), filepath.Join(dir, "hints")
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
