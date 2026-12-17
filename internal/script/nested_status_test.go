package script

import (
	"fmt"
	"os/exec"
	"strings"
	"testing"
)

func TestLadderCachedNZ(t *testing.T) {
	p, image := ladderFixture(t, 0x8200, nil)
	body, _, ok := Ladder(p, image, 0x8200)
	if !ok || strings.Count(body, "~0x82u") != 1 || strings.Index(body, "~0x82u") < strings.LastIndex(body, "cpu_read16(") {
		t.Fatal("only the unconditional terminal load should pack cached N/Z")
	}
}

// Each suffix runs after the nested JSR has been unwound and PLX has
// restored X. SEC writes cached C but CMP changes only the live mirrors.
// The final pack must capture the writer's N/Z even when CMP disagrees.
func TestNestedCachedNZ(t *testing.T) {
	cc, err := exec.LookPath("cc")
	if err != nil {
		t.Skip("C compiler required")
	}
	const base = 0x8100
	for _, tc := range []struct {
		name                string
		suffix              []byte
		wantA, wantY, wantP uint16
	}{
		{"pull", nil, 0x8205, 0x120, 0x41},
		{"transfer", []byte{0xa8}, 0x8205, 0x8205, 0xc1},
		{"load", []byte{0xa9, 0, 0}, 0, 0x120, 0x43},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, image := nestedFixture(t, base)
			// SEC / CMP #$8300 / JMP ($0000,X).
			suffix := append(tc.suffix, 0x38, 0xc9, 0, 0x83, 0x7c, 0, 0)
			q := planner{Program: p, image: image}
			const start = base + 16
			copy(image[start-0x8000:], suffix)
			for pc := uint16(start); pc < start+uint16(len(suffix)); {
				i := q.decode(pc, 0)
				if i == nil {
					t.Fatalf("invalid test instruction %04x", pc)
				}
				p.Nodes[pc] = i
				pc += uint16(i.Length)
			}
			body, _, ok := Nested(p, image, base)
			if !ok || strings.Count(body, "~0x82u") != 1 {
				t.Fatal("expected only the final cached NZ writer")
			}
			src := `
#include <assert.h>
#include <snesrecomp/game/cpu.h>
static uint16 sr_sc_word(CpuState *cpu,unsigned addr){
    assert(addr<0x1fff);
    return cpu->ram[addr] | (cpu->ram[addr+1]<<8);
}
static void sr_sc_store(CpuState *cpu,unsigned addr,uint16 value){
    assert(addr<0x1fff);
    cpu->ram[addr]=value;cpu->ram[addr+1]=value>>8;
}
uint16 cpu_read16(CpuState *cpu,uint8 bank,uint16 addr){
    assert(bank==cpu->PB && (addr==0x8600 || addr==0x8610));
    return addr==0x8600?0x8300:0x8500;
}
int main(void){
    uint8 ram[0x2000]={0};
    CpuState state={0}, *cpu=&state;cpu->ram=ram;cpu->S=0x1ff;cpu->PB=0x80;
    sr_sc_store(cpu,0x20,0x1235);
    uint16 a=0xab34,x=0x7ffe,y=23,sp=cpu->S;
    unsigned c=1,n=0,z=1,v=1;
    uint8 p=0x43;
` + body + fmt.Sprintf(`
    assert(a==%du && y==%du && p==%du);
    assert(x==0x7ffe && !c && !z && v && n==(a!=0));
    return 0;
slow: return 1;
}
`, tc.wantA, tc.wantY, tc.wantP)
			runScriptBody(t, cc, src)
		})
	}
}
