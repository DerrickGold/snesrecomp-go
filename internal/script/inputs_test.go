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

func inputFixture(t *testing.T, payload ...byte) (*planner, *block) {
	t.Helper()
	const head = 0x8400
	p := &planner{Program: New(0x80), image: make(rom.Image, 0x8000), Config: Config{DSP1: true}}
	header := []byte{0xe2, 0x20, 0xa9, 6, 0x8d, 0, 0x60, 0xc2, 0x20}
	copy(p.image[head-0x8000:], append(append(header, payload...), 0x60))
	p.Entries[head] = nil
	p.Nodes[head] = p.decode(head, 0)
	for pc := uint16(head + len(header)); pc <= head+uint16(len(header)+len(payload)); {
		i := p.decode(pc, 0)
		if i == nil {
			t.Fatalf("invalid fixture at %04x", pc)
		}
		p.Nodes[pc] = i
		pc += uint16(i.Length)
	}
	b, err := p.build(head, 0)
	if err != nil {
		t.Fatal(err)
	}
	return p, b
}

func TestScriptInputProof(t *testing.T) {
	payload := []byte{0xb5, 0x11, 0x0a, 0x8d, 0, 0x60, 0xb5, 0x14, 0x8d, 0, 0x60, 0xa9, 0x80, 0, 0x8d, 0, 0x60}
	p, b := inputFixture(t, payload...)
	if p.inputCode(b, b.head, "t") == "" {
		t.Fatal("missing projection input")
	}
	p.DSP1 = false
	if p.inputCode(b, b.head, "t") != "" {
		t.Fatal("matched disabled DSP-1")
	}
	for _, offset := range []uint16{2, 3, 4, 5, 6, 7, 8} {
		p, b := inputFixture(t, payload...)
		p.image[b.head-0x8000+offset] ^= 1
		if p.inputCode(b, b.head, "t") != "" {
			t.Errorf("ignored folded command offset %d", offset)
		}
	}
	for name, mutate := range map[string]func(*planner, *block){
		"unfolded":             func(p *planner, b *block) { st := b.ops[b.head]; st.next = b.head + 2; b.ops[b.head] = st },
		"narrow hook":          func(p *planner, b *block) { p.Entries[b.head+4] = []string{"opaque"} },
		"wide hook":            func(p *planner, b *block) { p.Entries[b.head+9] = []string{"opaque"} },
		"narrow operand":       func(p *planner, b *block) { b.ops[b.head+9].i.M = 1 },
		"wrong port":           func(p *planner, b *block) { b.ops[b.head+12].i.Operand++ },
		"missing continuation": func(p *planner, b *block) { delete(b.ops, b.head+9+uint16(len(payload))) },
	} {
		p, b := inputFixture(t, payload...)
		mutate(p, b)
		if p.inputCode(b, b.head, "t") != "" {
			t.Errorf("accepted %s", name)
		}
	}
	for name, mid := range map[string][]byte{
		"memory shift":  {0x06, 0x11},
		"indirect read": {0xb1, 0x03},
		"observed read": {0xad, 0, 0x42},
		"extra store":   {0x95, 0x10},
		"index change":  {0xe8},
	} {
		code := append([]byte{0xb5, 0x11}, mid...)
		p, b := inputFixture(t, append(code, payload[2:]...)...)
		if p.inputCode(b, b.head, "t") != "" {
			t.Errorf("accepted %s", name)
		}
	}
}

// Exercise the real folded command and ordinary word instructions as the
// reference. Keep the CPU mirror distinct from the live X in both paths.
func TestScriptInputMachine(t *testing.T) {
	cc, err := exec.LookPath("cc")
	if err != nil {
		t.Skip("C compiler required")
	}
	var src strings.Builder
	src.WriteString(runtimeHeader + `
#endif
#include <assert.h>
#include <stdlib.h>
static unsigned count,begins,enabled,live;
static uint8 bus[7];
struct Dsp1 { unsigned unused; };
static struct Dsp1 device;
uint16 cpu_read16(CpuState *cpu,uint8 bank,uint16 addr) {abort();}
void cpu_write8(CpuState *cpu,uint8 bank,uint16 addr,uint8 v) {
    assert(bank==cpu->DB && addr==0x6000 && count<7);
    bus[count++]=v;
}
void cpu_write16(CpuState *cpu,uint8 bank,uint16 addr,uint16 v) {
    cpu_write8(cpu,bank,addr,v); cpu_write8(cpu,bank,addr,v>>8);
}
#ifdef SNESRECOMP_DSP1_DIRECT_PROJECTION
struct Dsp1 *sr_dsp1_project06_begin(CpuState *cpu,uint8 cmd) {
    assert(!begins && !count && cmd==6 && cpu->X==live);
    ++begins;
    return enabled ? &device : NULL;
}
void sr_dsp1_project06_submit(struct Dsp1 *d,uint16 ax,uint16 ay,uint16 az) {
    assert(d==&device && !count);
    bus[0]=6; bus[1]=ax;bus[2]=ax>>8;bus[3]=ay;bus[4]=ay>>8;bus[5]=az;bus[6]=az>>8;
    count=7;
}
#endif
static int run(CpuState *cpu,int which,int fast) {
    uint16 a,x,y,sp; uint8 p; unsigned n,z,v,c;
` + load + "\nx=live;\nswitch(which){\n")
	for j, payload := range [][]byte{
		{0xb5, 0x2a, 0x0a, 0x0a, 0x8d, 0, 0x60, 0xb5, 0x15, 0x0a, 0x8d, 0, 0x60, 0xa9, 0x77, 0x81, 0x8d, 0, 0x60},
		{0xa9, 0, 0, 0x8d, 0, 0x60, 0xb5, 0, 0x8d, 0, 0x60, 0xb5, 0xff, 0x0a, 0x0a, 0x8d, 0, 0x60},
		{0xa9, 1, 0, 0x8d, 0, 0x60, 0xa9, 0, 0x80, 0x8d, 0, 0x60, 0xa9, 0, 0, 0x8d, 0, 0x60},
	} {
		p, b := inputFixture(t, payload...)
		prefix := fmt.Sprintf("t%d_", j)
		code := p.inputCode(b, b.head, prefix)
		if code == "" {
			t.Fatalf("missing case %d", j)
		}
		fmt.Fprintf(&src, "case %d: if(fast){\n%s\nreturn 0;}\n", j, code)
		for pc := b.head; ; {
			st := b.ops[pc]
			if st.i.Opcode == 0x60 {
				fmt.Fprintf(&src, "%s%04x: break;\n", prefix, pc)
				break
			}
			src.WriteString(st.code + "\n")
			pc = st.next
		}
	}
	src.WriteString("}\nassert(cpu->X==0xf123 && x==live);\n" + save + `
    return 1;
}
int main(void){
    static _Alignas(2) uint8 ram[8192],before[8192];
    unsigned indices[]={0,1,2,0x3e0,0x1efe,0x1eff,0x1f00,0xffff};
    for (unsigned k=0;k<256;k++){
        for (unsigned i=0;i<sizeof ram;i++) ram[i]=i*41u+k*17u;
        memcpy(before,ram,sizeof ram);
        for(unsigned j=0;j<sizeof indices/sizeof *indices;j++) for(int test=0;test<3;test++) for(enabled=0;enabled<=1;enabled++){
            live=indices[j];
            CpuState got={.ram=ram,.A=0xab12,.X=0xf123,.Y=k*811u,.P=k,.DB=(k&1)?0x80:0,
                          ._flag_C=k&1,._flag_I=(k>>1)&1,._flag_V=(k>>2)&1,._flag_N=1,._flag_Z=1};
            CpuState ref; memcpy(&ref,&got,sizeof got);
            count=begins=0;
            int hit=run(&got,test,1);
#ifdef SNESRECOMP_DSP1_DIRECT_PROJECTION
            assert(begins==(live<0x1f00 && (test==2 || !(live&1u))));
#else
            assert(!begins);
#endif
            assert(hit==(begins && enabled) && count==7*hit);
            assert(!memcmp(before,ram,sizeof ram));
            if(hit) {
                uint8 packet[7]; memcpy(packet,bus,7); count=0;
                assert(run(&ref,test,0));
                assert(count==7 && !memcmp(packet,bus,7));
            }
            assert(!memcmp(&ref,&got,sizeof got));
        }
    }
}
`)
	dir := t.TempDir()
	file, bin := filepath.Join(dir, "inputs.c"), filepath.Join(dir, "inputs")
	if err := os.WriteFile(file, []byte(src.String()), 0600); err != nil {
		t.Fatal(err)
	}
	for _, enabled := range []bool{true, false} {
		args := []string{"-std=c11", "-O2", "-DSNESRECOMP_COMPACT_SHIPPING=1", "-DSNESRECOMP_FAST_BUS=0", "-I../../runtime/include", file, "-o", bin}
		if enabled {
			args = append(args, "-DSNESRECOMP_DSP1_DIRECT_PROJECTION=1")
		}
		if out, err := exec.CommandContext(t.Context(), cc, args...).CombinedOutput(); err != nil {
			t.Fatalf("cc: %v\n%s", err, out)
		}
		if out, err := exec.CommandContext(t.Context(), bin).CombinedOutput(); err != nil {
			t.Fatalf("machine: %v\n%s", err, out)
		}
	}
}
