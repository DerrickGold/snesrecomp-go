package script

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/rom"
)

// An ordinary exit can branch backwards to a shared RTS. The other list
// advances after skipping a long call. Neither unsupported arm is compiled.
func shortFixture(t *testing.T) *planner {
	t.Helper()
	q := &planner{Program: New(0x80), image: make(rom.Image, 0x8000),
		Config: Config{Sites: []uint16{0x8100}, Heads: []uint16{0x86a0, 0x8730, 0x8c00}}}
	add := func(pc uint16, code ...byte) {
		q.Entries[pc] = nil
		copy(q.image[pc-0x8000:], code)
		for end := pc + uint16(len(code)); pc < end; {
			i := q.decode(pc, 0)
			if i == nil {
				t.Fatalf("bad fixture at %04x", pc)
			}
			q.Nodes[pc] = i
			pc += uint16(i.Length)
		}
	}
	add(0x8100, 0xfc, 0, 0, 0x60)
	add(0x869f, 0x60)
	add(0x86a0, 0xa6, 0x31, 0xb5, 0x29, 0xf0, 0xf9, 0xdb)
	add(0x8730, 0xda, 0xa4, 0x57, 0xb9, 0x10, 1, 0xf0, 4, 0x22, 0, 0x93, 0x81, 0xfa, 0xe8, 0xe8, 0x7c, 0, 0)
	add(0x8900, 0x60)
	add(0x8c00, 0xda, 0xbc, 2, 0, 0xbb, 0xfc, 0, 0, 0xfa, 0xe8, 0xe8, 0xe8, 0xe8, 0x7c, 0, 0)
	copy(q.image[0x1000:], []byte{0x30, 0x87, 0, 0x89})
	copy(q.image[0x1100:], []byte{0xa0, 0x86})
	copy(q.image[0x1200:], []byte{0x00, 0x8c, 0, 0x91, 0, 0x89})
	return q
}

func TestShortExitProof(t *testing.T) {
	p := shortFixture(t)
	for pc, exit := range map[uint16]uint16{0x86a0: 0x869f, 0x8730: 0x873f} {
		b, ok := p.shortExit(pc)
		if !ok || b.ops[pc].next != exit || b.ops[exit].i != p.Nodes[exit] {
			t.Fatalf("expected direct exit at %04x", pc)
		}
	}
	for _, tc := range []struct {
		pc     uint16
		mutate func(p *planner)
	}{
		{0x86a0, func(p *planner) { delete(p.Entries, 0x86a0) }},
		{0x86a0, func(p *planner) { p.Nodes[0x86a0].X = 1 }},
		{0x86a0, func(p *planner) { p.Nodes[0x86a2].M = 1 }},
		{0x86a0, func(p *planner) { p.Nodes[0x86a4].DispatchOpen = true }},
		{0x86a0, func(p *planner) { p.Nodes[0x869f] = nil }},
		{0x86a0, func(p *planner) { p.Entries[0x869f] = []string{"hle_func:Observe"} }},
		{0x86a0, func(p *planner) { p.image[0x6a5]-- }},
		{0x8730, func(p *planner) { p.Entries[0x8731] = []string{"hle_func:Observe"} }},
		{0x8730, func(p *planner) { p.image[0x731] = 0xa6; p.Nodes[0x8731] = p.decode(0x8731, 0) }},
		{0x8730, func(p *planner) { p.image[0x733] = 0x99; p.Nodes[0x8733] = p.decode(0x8733, 0) }},
		{0x8730, func(p *planner) { p.image[0x735] = 0x20; p.Nodes[0x8733] = p.decode(0x8733, 0) }},
		{0x8730, func(p *planner) { p.image[0x73c] = 0x7a; p.Nodes[0x873c] = p.decode(0x873c, 0) }},
		{0x8730, func(p *planner) { p.image[0x73d] = 0xca; p.Nodes[0x873d] = p.decode(0x873d, 0) }},
		{0x8730, func(p *planner) { p.Nodes[0x873f].DispatchEntries = []uint32{0x808900} }},
	} {
		p = shortFixture(t)
		tc.mutate(p)
		if _, ok := p.shortExit(tc.pc); ok {
			t.Fatalf("accepted changed contract at %04x", tc.pc)
		}
	}
}

func TestShortExitExecution(t *testing.T) {
	q := shortFixture(t)
	p, err := q.plan(q.image, q.Config)
	if err != nil {
		t.Fatal(err)
	}
	if p.layers[0].blocks[0x8730] == nil || p.layers[0].blocks[0x86a0] == nil || p.layers[1].blocks[0x86a0] == nil {
		t.Fatalf("missing public or nested short exit: %v", p.failures)
	}
	cc, err := exec.LookPath("cc")
	if err != nil {
		t.Skip("C compiler required")
	}
	src := `
#include <assert.h>
#include "script_calls.h"
uint32 g_sr_current_guest_block;
static _Alignas(2) uint8 low[0x2000];
static uint8 expected[sizeof low];
static int resumes;
static uint16 initial, root;
uint8 cpu_read8(CpuState *cpu,uint8 bank,uint16 addr) {
    assert(bank==0x80);
    switch(addr){
    case 0x9002: case 0x9204: case 0x9000: case 0x9200: return addr==0x9000?0x30:0;
    case 0x9003: case 0x9205: return 0x89;
    case 0x9100: return 0xa0;
    case 0x9101: return 0x86;
    case 0x9001: return 0x87;
    case 0x9201: return 0x8c;
    case 0x9202: return 0;
    case 0x9203: return 0x91;
    default: assert(0);return 0;
    }
}
uint16 cpu_read16(CpuState *cpu,uint8 bank,uint16 addr) {
    return cpu_read8(cpu,bank,addr)|(cpu_read8(cpu,bank,addr+1)<<8);
}
bool sr_script_available(CpuState *cpu,unsigned depth){return true;}
int sr_script_resume(CpuState *cpu,uint32 target,uint32 site,uint16 entry_s,uint32 jsr) {
    assert(++resumes==1 && entry_s==initial && jsr==0x808100 && site==jsr);
    assert(target==(root==0x9100?0x8086a0:0x808730));
    assert(cpu->A==0xaaaa && cpu->X==root && cpu->Y==0xbbbb && cpu->S==initial-2);
    assert(!cpu->_flag_N && !cpu->_flag_Z && cpu->_flag_C && cpu->_flag_V && cpu->P==0x41);
    assert(!memcmp(expected,low,sizeof low));
    return 7;
}
int sr_script_child(CpuState *cpu,uint32 target,uint32 site,uint32 jsr,uint16 entry_s,
                    uint32 outer_jsr,uint32 outer_target,uint32 suffix,uint16 base,unsigned inc) {
    assert(++resumes==1 && target==0x8086a0 && site==0x808c05 && jsr==site);
    assert(cpu->X==0x9100 && cpu->Y==0x9100 && cpu->A==0xaaaa && cpu->S==initial-6);
    assert(cpu->_flag_N && !cpu->_flag_Z && cpu->P==0xc1 && !memcmp(expected,low,sizeof low));
    return 7;
}
static void word(uint8 *r,unsigned off,uint16 v){r[off]=v;r[off+1]=v>>8;}
static void check(uint16 list, uint16 stack, uint16 idx, uint16 value, int fallback) {
    CpuState cpu={.PB=0x80,.DB=0,.A=0xaaaa,.X=list,.Y=0xbbbb,.S=stack,.P=0x41,
                  ._flag_C=1,._flag_V=1,.ram=low};
    root=list; initial=stack; resumes=0;
    memset(low,0x55,sizeof low);
    int pushed=list==0x9000, nested=list==0x9200;
    unsigned field=idx+(pushed?0x110u:0x29u);
    word(low,pushed?0x57:0x31,idx);
    if(field<=0x1ffe)word(low,field,value);
    memcpy(expected,low,sizeof low);
    word(expected,stack-1,0x8102);
    if(nested){word(expected,stack-3,list);word(expected,stack-5,0x8c07);}
    int result=sr_try_script_call(&cpu,stack,0x808100);
    if(fallback){assert(result==7 && resumes==1);return;}
    assert(result==-1 && !resumes && cpu.S==stack && cpu.host_return_valid);
    if(pushed)word(expected,stack-3,list);
    assert(!memcmp(expected,low,sizeof low));
    assert(cpu.A==0 && cpu._flag_C && cpu._flag_V);
    if(pushed||nested){
        assert(cpu.X==(pushed?0x9002:0x9204) && cpu.Y==(pushed?idx:0x9100));
        assert(cpu._flag_N && !cpu._flag_Z && cpu.P==0xc1 && g_sr_current_guest_block==0x808900);
    }else{
        assert(cpu.X==idx && cpu.Y==0xbbbb && !cpu._flag_N && cpu._flag_Z);
        assert(cpu.P==0x43 && g_sr_current_guest_block==0x80869f);
    }
}
int main(void){
    check(0x9100,0x1ff,0x103,0,0);
    check(0x9100,0x1ff,0x1fd5,0,0);
    check(0x9100,0x1ff,0x1fd6,0,1);
    check(0x9100,0x1ff,0xffff,0,1);
    check(0x9100,0x1ff,0x103,1,1);
    check(0x9000,0x1ff,0x131,0,0);
    check(0x9000,0x1ff,0x1eee,0,0);
    check(0x9000,0x1ff,0x1eef,0,1);
    check(0x9000,0x1ff,0x103,0x8000,1);
    for(unsigned i=0;i<3;i++){
        check(0x9000,0x59+i,0x180,0,1); /* PHX overlaps either byte of index */
        check(0x9000,0x292+i,0x180,0,1); /* or the tested field */
    }
    check(0x9000,0x295,0x180,0,0);
    check(0x9200,0x1ff,0x131,0,0);
    check(0x9200,0x1ff,0x131,0xabcd,1);
}
`
	dir := t.TempDir()
	for name, data := range map[string]string{"script_calls.h": p.render(), "short.c": src} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	exe := filepath.Join(dir, "check")
	flags := strings.Fields("-std=c11 -O2 -DSNESRECOMP_COMPACT_SHIPPING=1 -DSNESRECOMP_BLOCK_TRACE_MODE=2 -DSNESRECOMP_FAST_BUS=0 -I../../runtime/include")
	if out, err := exec.CommandContext(t.Context(), cc, append(flags, filepath.Join(dir, "short.c"), "-o", exe)...).CombinedOutput(); err != nil {
		t.Fatalf("C compile: %v\n%s", err, out)
	}
	if out, err := exec.CommandContext(t.Context(), exe).CombinedOutput(); err != nil {
		t.Fatalf("short exit: %v\n%s", err, out)
	}
}
