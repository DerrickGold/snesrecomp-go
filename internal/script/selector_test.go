package script

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Choose a nonmember that hashes to a particular occupied slot, rather
// than relying on a magic value that might miss if the hash is retuned.
func selectorAlias(t *testing.T, members []uint16, occupied uint16) uint16 {
	t.Helper()
	table, ok := sparseKeys(members)
	if !ok {
		t.Fatal("fixture did not form a sparse selector")
	}
	for candidate := uint32(0x9800); candidate < 0xa000; candidate++ {
		if table.slots[(candidate*table.multiplier)>>table.shift] == occupied {
			return uint16(candidate)
		}
	}
	t.Fatalf("no collision with %04x", occupied)
	return 0
}

func TestScriptSiteSwitchFallback(t *testing.T) {
	for _, tc := range []struct {
		name                 string
		first, count, stride uint16
	}{
		{"small", 0x8000, 4, 16},
		{"dense", 0x8000, 16, 1},
		{"includes zero", 0, 14, 32},
		{"over search limit", 0x8000, 161, 16},
	} {
		p := planner{Program: New(0x80)}
		for j := uint16(0); j < tc.count; j++ {
			p.Sites = append(p.Sites, tc.first+j*tc.stride)
		}
		var s strings.Builder
		p.emitSiteGuard(&s)
		if !strings.Contains(s.String(), "switch(jsr)") || strings.Count(s.String(), "case ") != len(p.Sites) {
			t.Fatalf("%s: expected ordinary site switch", tc.name)
		}
	}
}

func TestAutomaticHashedPublicSelectors(t *testing.T) {
	f := newDiscoveryFixture(t)
	var sites []uint16
	for j := uint16(0); j < 14; j++ {
		pc := 0x8100 + 7*j
		sites = append(sites, pc)
		f.add(pc, 0xfc, 0, 0, 0x60)
	}
	heads := []uint16{0x8300, 0x8310}
	for _, pc := range heads {
		f.add(pc, 0x60)
		f.p.Entries[pc] = []string{"hle_func_if:Choose:Ready:source"}
	}
	f.put(0x9000, heads...)
	// Distinct payloads expose any confusion between the ordinal stored
	// for a direct root and the ordinal used for its public continuation.
	for j := uint16(0); j < 12; j++ {
		pc := 0xa000 + j*16
		heads = append(heads, pc)
		if j == 11 {
			// Two valid cursors permit folding the same LDA 2,X. A
			// different X after an opaque hook must still be rejected.
			f.add(pc, 0xbd, 2, 0, 0x85, 0x44, 0x60)
			f.put(0x9116, pc, 0xb10b)
			f.put(0x9120, pc, 0xb10b)
		} else {
			f.add(pc, 0xa9, byte(j), 0xb1, 0x85, 0x44, 0x60)
			f.put(0x9100+j*2, pc)
		}
	}
	// STA $46; JMP to a public wrapper. Enter this either directly or
	// following another hook. Neither path can reuse root admission.
	f.add(0xa0c0, 0x85, 0x46, 0x4c, 0x10, 0x83)
	f.put(0x9130, 0xa0c0)
	heads = append(heads, 0xa0c0)
	q, err := f.p.plan(f.image, Config{Automatic: true, Sites: sites, Heads: heads})
	if err != nil {
		t.Fatal(err)
	}
	h := q.render()
	_, step, ok := strings.Cut(h, "int sr_script_step(")
	beforeLoad, _, loaded := strings.Cut(step, load)
	if !ok || !loaded || !strings.Contains(beforeLoad, "goto public_call;") ||
		!strings.Contains(step, "roots[") || !strings.Contains(step, "transfers[") ||
		!strings.Contains(step, "sites[") || strings.Count(step, load) != 1 ||
		!strings.Contains(step, "switch(ordinal)") ||
		strings.Contains(step, "Choose") || strings.Contains(step, "Ready") {
		t.Fatal("expected hashed sites and roots, early public dispatch and shared rejoin")
	}
	// The ordinary selector and registry hints must agree on the same
	// dense ordinals. Include both ends of the row-index range.
	q.WideRows = make(map[uint16]uint32)
	for _, pc := range heads {
		q.WideRows[pc] = uint32(pc) - 0x8300
	}
	routed := q.render()
	if !strings.Contains(routed, "sr_script_resume_routed(") || strings.Contains(routed, "transfers[") ||
		!strings.Contains(routed, "{0x00808300u,0u}") || !strings.Contains(routed, "{0x0180a000u,7424u}") {
		t.Fatal("missing public or generated wide row")
	}
	delete(q.WideRows, 0xa000)
	if q.render() != h {
		t.Fatal("incomplete registry changed ordinary dispatch")
	}
	rootMiss := selectorAlias(t, keys(q.roots), 0x9000)
	tailMiss := selectorAlias(t, keys(q.layers[0].blocks), 0xa000)
	cc, err := exec.LookPath("cc")
	if err != nil {
		t.Skip("C compiler required")
	}
	// Both compact callers use sr_try_script_call. Exercise that common
	// entry and the batch adapter, including admission invalidation.
	const harness = `
#include <assert.h>
#if SR_SCRIPT_FAST != EXPECT_FAST
#error unexpected script admission mode
#endif
uint32 g_sr_current_guest_block;
static _Alignas(2) uint8 low[0x2000];
static uint32 destination;
static uint16 cursor;
static unsigned calls, resumes;
bool sr_script_available(CpuState *cpu, unsigned depth) {
    return depth==3 && cpu->S==0x1ff;
}
int sr_script_resume_next(CpuState *cpu,uint32 target,uint32 site,uint16 entry_s,
                          uint32 jsr,uint32 *dest,uint32 *next) {
    if(site!=jsr) {
        assert(target==0x808310 && site==0x80a0c2 && jsr==0x808100);
        assert(sr_sc_word(cpu,0x46)==0x1111 && cpu->S==0x1fd);
        calls++;
        cpu->S+=2;
        return -1;
    }
    assert(!calls++ && jsr==0x808100 && entry_s==0x212);
    assert(cpu->X==0x9000 || cpu->X==0x9002);
    assert(target==(cpu->X==0x9000 ? 0x808300 : 0x808310));
    assert(cpu->A==0x1111 && cpu->Y==0x2222 && cpu->_flag_C==1);
    assert(cpu->S==0x1fd && cpu->host_return_valid && sr_sc_word(cpu,0x1fe)==0x8102);
    cpu->X=cursor; cpu->Y=0xcafe; cpu->_flag_C=0;
    *dest=destination; *next=0x808321;
    return -3;
}
#if SR_SCRIPT_FAST
int sr_script_resume_checked(CpuState *cpu,uint32 target,uint32 site,uint16 entry_s,
                             uint32 jsr,uint32 *dest,uint32 *next,int admitted_root) {
    assert(admitted_root==(site==jsr && calls==0));
    return sr_script_resume_next(cpu,target,site,entry_s,jsr,dest,next);
}
int sr_script_resume_routed(CpuState *cpu,uint32 target,uint32 site,uint16 entry_s,
                            uint32 jsr,SrScriptExit *out,int admitted,const SrScriptRoutes *t) {
    const SrScriptRoute *r=&t->slots[((uint32)(uint16)target*t->multiplier)>>t->shift];
    if (target==0x808300) assert(r->tag==target && r->row==0);
    int result=sr_script_resume_checked(cpu,target,site,entry_s,jsr,&out->target,&out->site,admitted);
    if (result==-3) {
        r=&t->slots[((uint32)(uint16)out->target*t->multiplier)>>t->shift];
        out->ordinal=(r->tag&0xffffffu)==out->target ? r->tag>>24 : 0;
        if (out->ordinal) assert(r->row==(uint16)out->target-0x8300);
    }
    return result;
}
#endif
int sr_script_resume(CpuState *cpu,uint32 dest,uint32 next,uint16 entry_s,uint32 jsr) {
    assert(!resumes++ && calls==1 && dest==destination && next==0x808321);
    assert(entry_s==0x212 && jsr==0x808100 && cpu->S==0x1fd);
    assert(cpu->A==0x1111 && !sr_sc_word(cpu,0x44));
    cpu->S+=2;
    return -1;
}
int main(void) {
    // Exhaust the low word, then try the same PC in another bank and
    // with high garbage. Misses must leave the caller and stack intact.
    for(unsigned pc=0;pc<=0xffff;pc++) {
        CpuState cpu={0};
        cpu.PB=0x80;cpu.ram=low;cpu.S=0x1ff;cpu.X=0x9100;
        sr_sc_store(&cpu,0x1fe,0);
        assert(sr_try_script_call(&cpu,0x212,0x810000|pc)==-2);
        assert(sr_try_script_call(&cpu,0x212,0x1800000|pc)==-2);
        assert(!cpu.host_return_valid && !sr_sc_word(&cpu,0x1fe));
        int member=pc>=0x8100 && pc<=0x8100+7*13 && (pc-0x8100)%7==0;
        assert(sr_try_script_call(&cpu,0x212,0x800000|pc)==(member ? -1 : -2));
        assert(!calls && !resumes && cpu.S==0x1ff);
        assert(sr_sc_word(&cpu,0x1fe)==(member ? pc+2 : 0));
    }
    for(unsigned first_hook=0;first_hook<=1;first_hook++) {
        CpuState cpu={0}; SrScriptBatch b={0};
        cpu.PB=0x80;cpu.ram=low;cpu.S=0x1ff;cpu.X=first_hook ? 0x9000 : 0x9130;
        cpu.A=0x1111;cpu.Y=0x2222;cpu._flag_C=1;
        calls=resumes=0; destination=0x80a0c0; cursor=0x9130;
        sr_sc_store(&cpu,0x46,0);
        assert(sr_try_script_batch(&cpu,0x212,0x808100,&b)==-1);
        assert(calls==first_hook+1 && !resumes && !b.owner && cpu.S==0x1ff);
    }
    for(unsigned batch=0;batch<=1;batch++) {
        for(unsigned j=0;j<15;j++) {
            CpuState cpu={0}; SrScriptBatch b={0};
            cpu.PB=0x80;cpu.ram=low;cpu.S=0x1ff;cpu.X=ROOT_MISS;
            memset(low,0,sizeof low); calls=resumes=0;
            assert(sr_try_script_call(&cpu,0x212,0x808100)==-2);
            assert(!calls && !resumes && cpu.S==0x1ff && !sr_sc_word(&cpu,0x1fe));
            if(j<12) {
                cpu.X=0x9100+j*2;
                assert(sr_try_script_batch(&cpu,0x212,0x808100,&b)==-1);
                assert(!calls && !resumes && b.owner==&cpu && cpu.S==0x1ff);
                assert(sr_sc_word(&cpu,0x44)==0xb100+j);
            }
            // Probe an occupied alias in the same bank and an identical
            // low PC in a different bank. Both must preserve all 24 bits.
            destination=j<12 ? 0x80a000+j*16 : j==12 ? TAIL_MISS : j==13 ? 0x81a000 : 0x80a0b0;
            cursor=j==11 ? 0x9120 : 0x4567; // j==14 has the right handler, wrong X
            sr_sc_store(&cpu,0x44,0);
            cpu.X=0x9000+2*(j&1);cpu.A=0x1111;cpu.Y=0x2222;cpu._flag_C=1;
            int rc=batch ? sr_try_script_batch(&cpu,0x212,0x808100,&b)
                         : sr_try_script_call(&cpu,0x212,0x808100);
            assert(rc==-1 && calls==1 && resumes==(j>=12) && cpu.S==0x1ff);
            assert(cpu.X==cursor && cpu.Y==0xcafe && !cpu._flag_C);
            assert(!batch || !b.owner);
            assert(sr_sc_word(&cpu,0x44)==(j<12 ? 0xb100+j : 0));
        }
    }
}
`
	dir := t.TempDir()
	src, bin := filepath.Join(dir, "selectors.c"), filepath.Join(dir, "selectors")
	misses := fmt.Sprintf("\n#define ROOT_MISS 0x%04xu\n#define TAIL_MISS 0x80%04xu\n", rootMiss, tailMiss)
	for _, mode := range []string{
		"-DEXPECT_FAST=0 -DSNESRECOMP_FAST_BUS=0",
		"-DEXPECT_FAST=1 -DSNESRECOMP_FAST_BUS=2 -DSNESRECOMP_MINIMAL_ACTIVATION_STACK=1 -DSNESRECOMP_FAST_WRAM_CALLS=1 -DSNESRECOMP_COUNT_WATCHDOG_HEADERS=0",
	} {
		inputs := []string{h}
		if strings.Contains(mode, "EXPECT_FAST=1") {
			inputs = append(inputs, routed)
		}
		for _, header := range inputs {
			if err := os.WriteFile(src, []byte(header+misses+harness), 0600); err != nil {
				t.Fatal(err)
			}
			flags := strings.Fields("-std=c11 -O2 -DSNESRECOMP_COMPACT_SHIPPING=1 -DSNESRECOMP_BLOCK_TRACE_MODE=2 -I../../runtime/include " + mode)
			if out, err := exec.CommandContext(t.Context(), cc, append(flags, src, "-o", bin)...).CombinedOutput(); err != nil {
				t.Fatalf("compile selectors (%s): %v\n%s", mode, err, out)
			}
			if out, err := exec.CommandContext(t.Context(), bin).CombinedOutput(); err != nil {
				t.Fatalf("execute selectors (%s): %v\n%s", mode, err, out)
			}
		}
	}
}
