package script

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func rejoinFixture(t *testing.T) *planner {
	t.Helper()
	f := newDiscoveryFixture(t)
	f.add(0x8100, 0xfc, 0, 0, 0x60)
	f.add(0x8300, 0x60)
	f.p.Entries[0x8300] = []string{"hle_func_if:Swap:Ready:source"}
	// LDY 2,X; STY $44; INX four times; JMP (0,X)
	f.add(0x8400, 0xbc, 2, 0, 0x8c, 0x44, 0, 0xe8, 0xe8, 0xe8, 0xe8, 0x7c, 0, 0)
	f.add(0x8500, 0xe6, 0x46, 0x60)
	f.put(0x9000, 0x8300)
	f.put(0x9020, 0x8400, 0x1234, 0x8500)
	f.put(0x9032, 0x5678, 0x8500) // not a root, reachable only by public handoff
	f.put(0x9040, 0x8400, 0x1234, 0x8500)
	q, err := f.p.plan(f.image, Config{Automatic: true, Sites: []uint16{0x8100}, Heads: []uint16{0x8300, 0x8400}})
	if err != nil {
		t.Fatal(err)
	}
	return q
}

func TestAutomaticRejoinOpenIncomingEdge(t *testing.T) {
	q := rejoinFixture(t)
	in := q.inputs()[0x8500]
	if len(in) != 2 || !in[0x9024] || !in[0x9044] {
		t.Fatalf("wrong internal inputs: %x", keys(in))
	}
	// With a large fanout render can enter the same body by target
	// alone. A guard only on public rejoin cannot seal that edge.
	b := q.layers[0].blocks[0x8400]
	for x := uint16(0x9100); x < 0x9110; x++ {
		b.cursors[0x840a][x] = 0x8500
	}
	if len(q.inputs()[0x8500]) != 0 {
		t.Fatal("retained facts across open internal dispatch")
	}
}

func TestAutomaticRejoinClosedCursor(t *testing.T) {
	q := rejoinFixture(t)
	h := q.render()
	_, body, ok := strings.Cut(h, "h8400_8400:")
	body, _, end := strings.Cut(body, "h8500_8500:")
	if !ok || !end || strings.Count(h, "h8400_8400:") != 1 || strings.Contains(h, "h8300_8300:") ||
		!strings.Contains(body, "0x1234u") || !strings.Contains(body, "goto h8500_8500;") ||
		strings.Contains(body, "cpu_read16") || strings.Contains(body, "if(") || strings.Contains(body, "if (") {
		t.Fatalf("expected one fully folded handler behind the public boundary:\n%s", body)
	}
	cc, err := exec.LookPath("cc")
	if err != nil {
		t.Skip("C compiler required")
	}
	// Only the live X from the completed public call may select a
	// specialized continuation. A hole resumes with every effect intact.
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
    assert(cpu->S==0x1fd && cpu->X==0x9000 && entry_s==0x212);
    cpu->X=cursor; cpu->Y=0xcafe; low[0x40]++;
    *dest=0x808400; *next=0x808310;
    return -3;
}
int sr_script_resume(CpuState *cpu,uint32 dest,uint32 next,uint16 entry_s,uint32 jsr) {
    assert(!resumes++ && hooks==1 && cursor==0x9030 && cpu->X==cursor);
    assert(dest==0x808400 && next==0x808310 && entry_s==0x212 && jsr==0x808100);
    assert(cpu->S==0x1fd && cpu->Y==0xcafe && low[0x40]==1 && !low[0x44] && !low[0x46]);
    cpu->S+=2;
    return -1;
}
int main(void) {
    for(cursor=0x9020;cursor<=0x9040;cursor+=0x10) {
        CpuState cpu={0}; SrScriptBatch batch={0};
        memset(low,0,sizeof low);hooks=resumes=0;
        cpu.PB=0x80;cpu.DB=0;cpu.ram=low;cpu.S=0x1ff;cpu.X=0x9000;
        assert(sr_try_script_batch(&cpu,0x212,0x808100,&batch)==-1);
        assert(!batch.owner && hooks==1 && low[0x40]==1 && cpu.S==0x1ff);
        assert(sr_sc_word(&cpu,0x1fe)==0x8102);
        if(cursor==0x9030) assert(resumes==1);
        else {
            assert(!resumes && cpu.X==cursor+4 && cpu.Y==0x1234);
            assert(sr_sc_word(&cpu,0x44)==0x1234 && low[0x46]==1);
        }
    }
}
`
	dir := t.TempDir()
	src, bin := filepath.Join(dir, "rejoin.c"), filepath.Join(dir, "rejoin")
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
