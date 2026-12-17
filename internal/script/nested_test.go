package script

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/rom"
)

// The callback pulls the inner JSR word, then a saved Y into X. The RTS
// must bypass the trap at the inner continuation. Ordinary subroutine
// returns before and after this unwind still need their own stack images.
func nestedFixture(t *testing.T, base uint16) (*Program, rom.Image) {
	t.Helper()
	image := make(rom.Image, 0x8000)
	p := New(0x80)
	q := planner{Program: p, image: image}
	add := func(offset uint16, code ...byte) {
		pc := base + offset
		p.Entries[pc] = nil
		copy(image[pc-0x8000:], code)
		for end := pc + uint16(len(code)); pc < end; {
			i := q.decode(pc, 0)
			if i == nil {
				t.Fatalf("bad test instruction %04x", pc)
			}
			p.Nodes[pc] = i
			pc += uint16(i.Length)
		}
	}
	page := byte(base >> 8)
	add(0, 0xda, 0xa0, 0x20, 1, 0x20, 0, page+1, 0x90, 1, 0xdb, 0xa6, 4, 0xfc, 0x10, page+5, 0xfa, 0xe8, 0xe8, 0x7c, 0, 0)
	add(0x100, 0x5a, 0xa6, 2, 0xfc, 0, page+5, 0xdb)
	add(0x200, 0xa5, 0x20, 0x49, 1, 0, 0x85, 0x20, 0x20, 0, page+3, 0x68, 0xfa, 0x74, 4, 0x18, 0x60)
	add(0x300, 0xa6, 8, 0xb5, 0x20, 0xc9, 0x34, 0x12, 0xf0, 1, 0xdb, 0x60)
	add(0x400, 0x60)
	for site, target := range map[uint16]uint16{0x103: 0x200, 12: 0x400} {
		i := p.Nodes[base+site]
		i.DispatchKind, i.DispatchIndexReg = "short", "X"
		i.DispatchEntries = []uint32{0x800000 | uint32(base+target)}
		image[i.Operand-0x8000+1] = byte((base + target) >> 8)
	}
	return p, image
}

func TestNestedProof(t *testing.T) {
	for _, base := range []uint16{0x8100, 0xa300} {
		p, image := nestedFixture(t, base)
		body, jump, ok := Nested(p, image, base)
		if !ok || jump != base+18 || !strings.Contains(body, fmt.Sprintf("0x%04xu", base+0x105)) {
			t.Fatalf("missing nested return at %04x", base)
		}
		if again, _, _ := Nested(p, image, base); again != body {
			t.Fatal("unstable trace selection")
		}
	}
	const base = 0x8100
	for i, mutate := range []func(*Program, rom.Image){
		func(p *Program, _ rom.Image) { p.Entries[base+0x200] = []string{"hook"} },
		func(p *Program, _ rom.Image) { delete(p.Entries, base+0x100) },
		func(p *Program, _ rom.Image) { p.Nodes[base+0x103].DispatchOpen = true },
		func(p *Program, _ rom.Image) { p.Nodes[base+0x103].DispatchEntries = nil },
		func(p *Program, _ rom.Image) { p.Nodes[base+0x300].M = 1 },
		func(p *Program, _ rom.Image) { p.Nodes[base+0x200] = nil },
		func(_ *Program, image rom.Image) { image[base+0x500-0x8000]++ },
		func(p *Program, image rom.Image) {
			image[base+0x20a-0x8000] = 0x60 // ordinary RTS returns to the trap
			q := planner{Program: p, image: image}
			p.Nodes[base+0x20a] = q.decode(base+0x20a, 0)
		},
		func(p *Program, image rom.Image) {
			image[base+0x20b-0x8000] = 0xea // RTS would consume a data word
			q := planner{Program: p, image: image}
			p.Nodes[base+0x20b] = q.decode(base+0x20b, 0)
		},
	} {
		p, image := nestedFixture(t, base)
		mutate(p, image)
		if body, _, ok := Nested(p, image, base); ok || body != "" {
			t.Fatalf("unsafe proof %d", i)
		}
	}
}

func TestNestedExecution(t *testing.T) {
	cc, err := exec.LookPath("cc")
	if err != nil {
		t.Skip("C compiler required")
	}
	prog, image := nestedFixture(t, 0x8100)
	body, _, ok := Nested(prog, image, 0x8100)
	if !ok {
		t.Fatal("no nested plan")
	}
	src := `
#include <assert.h>
#include <string.h>
#include <snesrecomp/game/cpu.h>
static int scenario;
static uint16 sr_sc_word(CpuState *cpu,unsigned i) {
    assert(i<0x1fff);
    return cpu->ram[i]|cpu->ram[i+1]<<8;
}
static void sr_sc_store(CpuState *cpu,unsigned i,uint16 w) {
    assert(!scenario && i<0x1fff);
    cpu->ram[i]=(uint8)w; cpu->ram[i+1]=(uint8)(w>>8);
}
uint16 cpu_read16(CpuState *cpu,uint8 bank,uint16 addr) {
    assert(bank==cpu->PB && (addr==0x8600 || addr==0x8610));
    if (addr==0x8600) return scenario==1?0x8420:0x8300;
    return scenario==2?0x8510:0x8500;
}
static int run(CpuState *cpu) {
    uint16 a=0xab34,x=0x7ffe,y=23,sp=cpu->S;
    unsigned c=1,n=0,z=1,v=1;
    uint8 p=0x43;
` + body + `
    assert(a==0x8205 && x==0x8000 && y==0x120 && sp==cpu->S);
    assert(!c && n && !z && v && p==0x40);
    return 1;
slow:
    assert(a==0xab34 && x==0x7ffe && y==23 && sp==cpu->S);
    assert(c && !n && z && v && p==0x43);
    return 0;
}
int main(void){
    static uint8 ram[0x2000], expected[0x2000];
    for(scenario=0;scenario<=8;scenario++){
        CpuState cpu={0}; cpu.S=0x1ff;cpu.ram=ram;cpu.PB=0x80;
        memset(ram,0,sizeof ram);
        ram[0x20]=0x35;ram[0x21]=0x12;ram[0x124]=0x54;ram[0x125]=0x32;
        if (scenario==3) ram[8]=1; // partial alias with pending store
        if (scenario==4) ram[0x20]=0; // branch fails after store
        if (scenario==5) ram[4]=2; // unsupported second target
        if (scenario==6) cpu.S=0x124; // data aliases the stack
        if (scenario==7) cpu.S=9; // stack wrap
        if (scenario==8) ram[9]=0x20; // indexed read reaches MMIO
        memcpy(expected,ram,sizeof ram);
        assert(run(&cpu)==!scenario);
        if (!scenario) {
            uint16 words[]={0x7ffe,0x810e,0x120,0x8205,0x8309};
            for(int i=0;i<5;i++){
                expected[0x1fe - 2*i]=(uint8)words[i];
                expected[0x1ff - 2*i]=(uint8)(words[i]>>8);
            }
            expected[0x20]=0x34;
            expected[0x124]=expected[0x125]=0;
        }
        assert(!memcmp(expected,ram,sizeof ram));
    }
}
`
	runScriptBody(t, cc, src)
}

func runScriptBody(t *testing.T, cc, src string) {
	t.Helper()
	dir := t.TempDir()
	path, exe := filepath.Join(dir, "test.c"), filepath.Join(dir, "test")
	if err := os.WriteFile(path, []byte(src), 0600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.CommandContext(t.Context(), cc, "-std=c11", "-O2", "-I../../runtime/include", path, "-o", exe).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	if out, err := exec.CommandContext(t.Context(), exe).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
}

// The effect arm is opaque, while either side of the arithmetic diamond,
// a conditional TSB and a read back through X+2 are valid. The direct-page
// pointers and all selector data are independent of any particular game.
func ladderFixture(t *testing.T, base uint16, edits map[int]byte) (*Program, rom.Image) {
	t.Helper()
	code := []byte{
		0xbd, 6, 0, 0x85, 0x10, 0xbd, 8, 0, 0x85, 0x14,
		0xa0, 0xfe, 0xff, 0xa5, 0x18, 0xc8, 0xc8, 0xd1, 0x14, 0x90, 0xfa,
		0xa6, 0x1c, 0xb5, 8, 0xf0, 3, 0x20, 0x34, 0x12,
		0xb5, 0x0c, 0x10, 5, 0xa9, 0x20, 0, 0x80, 3, 0xa9, 0x10, 0,
		0x18, 0x79, 0, 0x95, 0x95, 0x10, 0xe8, 0xe8, 0xb5, 0x0e,
		0x89, 0x20, 0, 0xf0, 5, 0xa9, 1, 0, 0x04, 0x20,
		// BPL skips a second call and a replacement of the staged
		// result. This predicate follows the conditional mask update.
		0xb5, 0x16, 0x10, 5, 0x20, 0, 0x91, 0x95, 0x0e,
		0xb5, 0x0e, 0x18, 0x65, 0x10, 0xa8, 0xbe, 4, 0, 0x7c, 0, 0,
	}
	for index, value := range edits {
		code[index] = value
	}
	image := make(rom.Image, 0x8000)
	copy(image[base-0x8000:], code)
	p := New(0x80)
	p.Entries[base] = nil
	q := planner{Program: p, image: image}
	for at := base; at < base+uint16(len(code)); {
		i := q.decode(at, 0)
		if i == nil {
			t.Fatalf("bad fixture at %04x", at)
		}
		p.Nodes[at] = i
		at += uint16(i.Length)
	}
	return p, image
}

func TestLadderProof(t *testing.T) {
	for _, base := range []uint16{0x8100, 0xbe00} {
		p, img := ladderFixture(t, base, nil)
		body, term, ok := Ladder(p, img, base)
		if !ok || term != base+0x50 || strings.Contains(body, "ns_w[") {
			t.Fatalf("missing scalar ladder at %04x (end %04x)", base, term)
		}
		p.Entries[base+0x2e] = []string{"barrier"}
		if _, _, ok := Ladder(p, img, base); ok {
			t.Fatal("accepted a hook")
		}
	}
	for name, change := range map[string]map[int]byte{
		"overlapping scratch":   {9: 0x11, 0x12: 0x11},
		"wrong pointer":         {0x12: 0x16},
		"wrong stride":          {0x10: 0x88},
		"wrong loop target":     {0x14: 0xfb},
		"partial alias":         {0x33: 0x0f},
		"conditional index":     {0x22: 0xe8},
		"mask overlaps pointer": {0x3d: 0x13},
		"missing jump":          {0x50: 0x60},
	} {
		p, img := ladderFixture(t, 0x8200, change)
		if _, _, ok := Ladder(p, img, 0x8200); ok {
			t.Errorf("accepted %s", name)
		}
	}
}

func TestLadderEntryContract(t *testing.T) {
	const base = 0x8a00
	p, img := ladderFixture(t, base, nil)
	hook := []string{"hle_func_if:Transform:Eligible:source"}
	p.Entries[base] = hook
	if _, _, ok := Ladder(p, img, base); ok {
		t.Fatal("no implicit permission to bypass an entry hook")
	}
	q := planner{Program: p, image: img, Config: Config{Transparent: []string{"Transform"}}}
	for _, level := range []int{0, 1} {
		b, err := q.build(base, level)
		if err != nil || b.ops[base].next != base+0x50 || !strings.Contains(b.ops[base].code, "ld_dirty") {
			t.Fatalf("missing approved ladder at level %d: %v", level, err)
		}
	}
	p.Entries[base+0x47] = hook
	if _, _, ok := q.ladder(base); ok {
		t.Fatal("an entry approval crossed a separate hook after the effect arm")
	}
	delete(p.Entries, base+0x47)
	for _, denied := range []string{"hle_func_if:Other:Eligible:source", "hle_func_if:Transform:Eligible", "hle_func:Transform"} {
		p.Entries[base] = []string{denied}
		if _, _, ok := q.ladder(base); ok {
			t.Fatalf("bypassed %s", denied)
		}
	}
}

func TestLadderExecution(t *testing.T) {
	cc, err := exec.LookPath("cc")
	if err != nil {
		t.Skip("C compiler required")
	}
	p, img := ladderFixture(t, 0x8300, nil)
	body, _, ok := Ladder(p, img, 0x8300)
	if !ok {
		t.Fatal("no ladder plan")
	}
	src := `
#include <assert.h>
#include <string.h>
#include <snesrecomp/game/cpu.h>
static int scenario, rank, negative;
static unsigned probes;
static uint16 sr_sc_word(CpuState *cpu,unsigned i) {
    assert(i<0x1fff);
    return cpu->ram[i]|cpu->ram[i+1]<<8;
}
static void sr_sc_store(CpuState *cpu,unsigned i,uint16 w) {
    assert(!scenario && i<0x1fff);
    cpu->ram[i]=(uint8)w; cpu->ram[i+1]=(uint8)(w>>8);
}
uint16 cpu_read16(CpuState *cpu,uint8 bank,uint16 addr) {
    assert(bank==cpu->DB && addr>=0x8000 && addr<=0xfffe);
    if(addr==0x8806) return scenario==6?0x4000:0xa000;
    if(addr==0x8808) return scenario==1?0x6000:scenario==2?0xfffe:0x9200;
    if(addr==0xfffe) return 0xffff;
    if(addr>=0x9200 && addr<0x9240){
        assert(addr==0x9200+2*probes++);
        return scenario==3 || addr<0x9200+rank?0x41:0x40;
    }
    if(addr==0x9500+rank) return rank;
    assert(addr==0xa004+(negative?0x20:0x10)+rank);
    return scenario==11?0x6000:0xbb10+rank;
}
static int run(CpuState *cpu){
    uint16 a=0x4567,x=scenario==7?0x4000:0x8800,y=64,sp=cpu->S;
    unsigned c=1,n=0,z=1,v=1;
    uint8 p=0x43;
` + body + `
    assert(a==0xa000+(negative?0x20:0x10)+rank && y==a && x==0xbb10+rank);
    assert(p==0xc0 && n && !z && !c && !v && sp==cpu->S);
    assert(probes==1+rank/2);
    return 1;
slow:
    assert(a==0x4567 && x==(scenario==7?0x4000:0x8800) && y==64 && sp==cpu->S);
    assert(p==0x43 && !n && z && c && v);
    return 0;
}
int main(void){
    uint8 ram[0x2000], expected[0x2000];
    for(negative=0;negative<=1;negative++)for(rank=0;rank<=4;rank+=2)for(scenario=0;scenario<=12;scenario++){
        CpuState cpu={0};cpu.ram=ram;cpu.DB=negative?0x80:0;cpu.PB=0x80;cpu.S=scenario==8?0x120f:0x1fc;
        memset(ram,0,sizeof ram);
        ram[0x10]=0xab;ram[0x14]=0xef;ram[0x18]=0x40;ram[0x1d]=scenario==4?0x20:0x12;
        ram[0x20]=0x10;ram[0x1208]=scenario==5;ram[0x120d]=negative?0x80:0;ram[0x1210]=0xff;
        if(scenario==9) cpu.S=0x13;
        if(scenario==10) ram[0x1c]=1;
        if(scenario==12) ram[0x1219]=0x80;
        memcpy(expected,ram,sizeof ram);
        probes=0;
        assert(run(&cpu)==!scenario);
        if(scenario==3) assert(probes==32);
        if(!scenario) {
            expected[0x10]=expected[0x14]=0;
            expected[0x11]=0xa0;expected[0x15]=0x92;
            expected[0x1210]=(negative?0x20:0x10)+rank;
            expected[0x20]|=negative;
        }
        assert(!memcmp(ram,expected,sizeof ram));
    }
}
`
	runScriptBody(t, cc, src)
}
