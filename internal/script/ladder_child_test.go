package script

import (
	"os/exec"
	"strings"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/rom"
)

// Reuse the complete descriptor loop and change its first skipped JSR to
// call a small selector. ORA dp after it consumes the returned A, so the
// child changes the later branch, mask, result word and final cursor.
func childFixture(t *testing.T, child []byte) (*Program, rom.Image) {
	t.Helper()
	p, image := ladderFixture(t, 0x8300, map[int]byte{0x1c: 0, 0x1d: 0x92, 0x1e: 0x05, 0x1f: 0x22})
	p.Entries[0x9200] = nil
	q := planner{Program: p, image: image}
	copy(image[0x1200:], child)
	for pc := uint16(0x9200); pc < 0x9200+uint16(len(child)); {
		i := q.decode(pc, 0)
		if i == nil {
			t.Fatalf("invalid child at %04x", pc)
		}
		p.Nodes[pc] = i
		pc += uint16(i.Length)
	}
	return p, image
}

func TestLadderChildProof(t *testing.T) {
	// Keep the guarded parent when the child is not proven.
	deny := func(p *Program, image rom.Image) {
		t.Helper()
		body, _, ok := Ladder(p, image, 0x8300)
		if !ok || strings.Contains(body, "ld_pushed") {
			t.Fatal("child was not isolated")
		}
	}
	for _, bad := range [][]byte{
		{0x08, 0x28},    // PHP, PLP
		{0x85, 0x30},    // STA dp
		{0x06, 0x30},    // ASL dp
		{0xaa},          // TAX
		{0xad, 0, 0x60}, // device read
	} {
		code := append([]byte{0xb5, 0x40}, bad...)
		p, image := childFixture(t, append(code, 0xa9, 0, 0, 0x60))
		deny(p, image)
	}
	for _, change := range []func(*Program, rom.Image){
		func(p *Program, _ rom.Image) { delete(p.Entries, 0x9200) },
		func(p *Program, _ rom.Image) { p.Entries[0x831b] = []string{"hook"} },
		func(p *Program, _ rom.Image) { p.Entries[0x9202] = []string{"hook"} },
		func(p *Program, _ rom.Image) { p.Nodes[0x9202].M = 1 },
		func(_ *Program, image rom.Image) { image[0x1203]++ },
	} {
		p, image := childFixture(t, []byte{0xb5, 0x40, 0xa9, 0, 0, 0x60})
		change(p, image)
		deny(p, image)
	}
}

func TestLadderChildExecution(t *testing.T) {
	cc, err := exec.LookPath("cc")
	if err != nil {
		t.Skip("C compiler required")
	}
	// LDA field,X; BNE store; CPX dp; BNE constant; PHP; PLP; RTS;
	// constant: LDA #$8000; RTS; store: STA dp; RTS.
	p, image := childFixture(t, []byte{0xb5, 0x40, 0xd0, 11, 0xe4, 0x24, 0xd0, 3, 0x08, 0x28, 0x60, 0xa9, 0, 0x80, 0x60, 0x85, 0x30, 0x60})
	body, _, ok := Ladder(p, image, 0x8300)
	if !ok || !strings.Contains(body, "ld_pushed") {
		t.Fatal("missing pure child")
	}
	src := `
#include <assert.h>
#include <string.h>
#include <snesrecomp/game/cpu.h>
static int scenario;
static uint16 sr_sc_word(CpuState *cpu,unsigned i){
    assert(i<0x1fff);
    return cpu->ram[i]|cpu->ram[i+1]<<8;
}
static void sr_sc_store(CpuState *cpu,unsigned i,uint16 w){
    assert(scenario<2 && i<0x1fff);
    cpu->ram[i]=(uint8)w; cpu->ram[i+1]=(uint8)(w>>8);
}
uint16 cpu_read16(CpuState *cpu,uint8 bank,uint16 addr){
    assert(bank==cpu->DB);
    switch(addr){
    case 0x8806:return 0xa000;
    case 0x8808:return 0x9200;
    case 0x9200:return 0x40;
    case 0x9500:return 0;
    }
    assert(addr==(scenario<=0?0xa014:0xa024));
    return scenario==6?0x6000:0xbb10;
}
static int run(CpuState *cpu){
    uint16 a=0x4567,x=0x8800,y=64,sp=cpu->S;
    unsigned c=1,n=0,z=1,v=1;
    uint8 p=0x43;
` + body + `
    assert(sp==cpu->S && x==0xbb10 && a==y && a==(scenario<=0?0xa010:0xa020));
    assert(!c && !z && !v && n && p==0xc0);
    return 1;
slow:
    assert(sp==cpu->S && x==0x8800 && y==64 && a==0x4567);
    assert(c && z && v && !n && p==0x43);
    return 0;
}
int main(void){
    uint8 ram[0x2000], expected[0x2000];
    for(scenario=-1;scenario<=8;scenario++){
        CpuState cpu={0};cpu.ram=ram;cpu.DB=0x80;cpu.PB=0x80;cpu.S=0x1fc;
        memset(ram,0,sizeof ram);
        // The outer fields fit at 0x1fe0, but the child would hit MMIO.
        unsigned obj=(scenario<0 || scenario==8)?0x1fe0:0x1200;
        ram[0x18]=0x40;ram[0x1c]=(uint8)obj;ram[0x1d]=obj>>8;ram[obj+8]=scenario>0;
        ram[0x1fb]=0xef;ram[0x1fc]=0xbe;
        if(scenario==2) ram[0x1240]=1; // child store
        if(scenario==3) ram[0x25]=0x12; // PHP arm
        if(scenario==4) cpu.S=0x1242; // child read overlaps push
        if(scenario==5) cpu.S=0x21; // mask overlaps push
        if(scenario==7) ram[0x1219]=0x80; // second call after child
        memcpy(expected,ram,sizeof ram);
        assert(run(&cpu)==(scenario<2));
        if(scenario<2){
            expected[0x11]=0xa0;expected[0x15]=0x92;
            expected[obj+0x10]=scenario<=0?0x10:0x20;
            if(scenario==1){
                expected[0x20]=1;
                expected[0x1fb]=0x1d;expected[0x1fc]=0x83;
            }
        }
        assert(!memcmp(ram,expected,sizeof ram));
    }
}
`
	runScriptBody(t, cc, src)
}
