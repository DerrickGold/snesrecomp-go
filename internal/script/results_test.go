package script

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func resultFixture(t *testing.T, body ...byte) *block {
	t.Helper()
	// LDA $00:7000 / BPL back. The payload ends just before RTS.
	code := append([]byte{0xaf, 0, 0x70, 0, 0x10, 0xfa}, body...)
	return fieldBlock(t, append(code, 0x60)...)
}

func TestScriptResultReusesGuardedFields(t *testing.T) {
	p := &planner{Program: New(0x80), Config: Config{DSP1: true}}
	// LDX dp, poll, then three responses separated by stores to
	// even and odd fields of that same record.
	b := fieldBlock(t, 0xa6, 0x32, 0xaf, 0, 0x70, 0, 0x10, 0xfa,
		0xad, 0, 0x60, 0x95, 4, 0xad, 0, 0x60, 0x95, 7, 0xad, 0, 0x60, 0x60)
	dead, fields := b.deadCachedNZ(), map[uint16]bool{}
	if b.prepareFields(dead, fields) == "" {
		t.Fatal("missing preflight")
	}
	code := p.emitResults(b, b.head+2, "t", dead, fields)
	if !strings.Contains(code, "sr_sc_put(cpu,x+4u") || !strings.Contains(code, "sr_sc_put_odd(cpu,x+7u") ||
		strings.Count(code, "p = (uint8)") != 1 {
		t.Fatal("specialized response lost field or status proof: " + code)
	}
	// Without an issued guard use the full, unaligned implementation.
	if code := p.resultCode(b, b.head+2, "t"); strings.Count(code, "sr_sc_store(") != 2 {
		t.Fatal(code)
	}
}

func TestScriptResultProof(t *testing.T) {
	p := &planner{Program: New(0x80), Config: Config{DSP1: true}}
	makeBlock := func(extra ...byte) *block {
		code := append([]byte{0xad, 0, 0x60}, extra...)
		return resultFixture(t, append(code, 0x6d, 0, 0x60, 0xad, 0, 0x60)...)
	}
	b := makeBlock()
	if p.resultCode(b, b.head, "t") == "" {
		t.Fatal("missed a straight polling sequence")
	}
	p.DSP1 = false
	if p.resultCode(b, b.head, "t") != "" {
		t.Fatal("DSP-1 disabled")
	}
	p.DSP1 = true
	for name, mid := range map[string][]byte{
		"index changed":        {0xe8, 0x95, 8},
		"index reloaded":       {0xa6, 3, 0x95, 8},
		"wrong indirect index": {0xb1, 5},
		"indirect store":       {0x91, 4},
		"indexed data port":    {0xbd, 0, 0x60},
		"second status":        {0xaf, 0, 0x70, 0},
		"write to data port":   {0x8d, 0, 0x60},
		"long WRAM crossing":   {0xaf, 0xff, 0x1f, 0},
		"long bank mismatch":   {0xaf, 0x10, 0, 0x40},
		"observed register":    {0xad, 0, 0x42},
		"conditional join":     {0xd0, 2},
		"cycle":                {0x80, 0xfe},
		"call":                 {0x20, 0, 0x90},
		"width change":         {0xe2, 0x20},
	} {
		b := makeBlock(mid...)
		if p.resultCode(b, b.head, "t") != "" {
			t.Errorf("accepted %s", name)
		}
	}
	for name, mutate := range map[string]func(*block){
		"wrong status bank":     func(b *block) { b.ops[b.head].i.Operand |= 0x800000 },
		"wrong ready condition": func(b *block) { b.ops[b.head+4].i.Opcode = 0x30 },
		"wrong loop target":     func(b *block) { b.ops[b.head+4].i.Operand++ },
		"wrong data port":       func(b *block) { b.ops[b.head+9].i.Operand++ },
		"wrong data width":      func(b *block) { b.ops[b.head+9].i.M = 1 },
		"hidden entry":          func(b *block) { b.ops[b.head+9].i.DispatchOpen = true },
		"folded step":           func(b *block) { st := b.ops[b.head+6]; st.next++; b.ops[b.head+6] = st },
		"missing third word":    func(b *block) { delete(b.ops, b.head+12) },
		"no exit":               func(b *block) { delete(b.ops, b.head+15) },
	} {
		b := makeBlock()
		mutate(b)
		if p.resultCode(b, b.head, "t") != "" {
			t.Errorf("accepted %s", name)
		}
	}
}

// Compare every register, cached P, live flags, and the whole WRAM mirror
// with the ordinary script emitter. Exercise exact and partial aliases as
// well as high indices where the device may not be touched at all.
func TestScriptResultMachine(t *testing.T) {
	cc, err := exec.LookPath("cc")
	if err != nil {
		t.Skip("C compiler required")
	}
	p := &planner{Program: New(0x80), Config: Config{DSP1: true}}
	cases := []*block{
		// Forward join over a separate arm. A store via X can change
		// either byte of the next ADC operand.
		resultFixture(t, 0xa9, 0x17, 0xff, 0x6d, 0, 0x60, 0x49, 0x5a, 0xf4, 0x38, 0xe9, 0x25, 0,
			0x85, 0x21, 0x95, 0x0d, 0x80, 3, 0xad, 0, 0x42, 0x18, 0xa9, 0x10, 0xff, 0x65, 0x22,
			0x6d, 0, 0x60, 0x85, 0x31, 0x95, 0x13, 0xad, 0, 0x60),
		// Feed status to arithmetic, preserving stale packed bits.
		resultFixture(t, 0x6d, 0, 0x60, 0x95, 0x13, 0xb5, 0x12, 0x6d, 0, 0x60, 0x38, 0xed, 0, 0x60),
		// Unindexed WRAM reads do not constrain X.
		resultFixture(t, 0xad, 0, 0x60, 0xaf, 0x21, 0, 0, 0x6d, 0, 0x60, 0xaf, 0x22, 0, 0, 0x6d, 0, 0x60),
	}
	var src strings.Builder
	src.WriteString(runtimeHeader + `
#endif
#include <assert.h>
#include <stdlib.h>
static uint16 words[4];
static unsigned count,ready,attempts;
#ifdef SNESRECOMP_DSP1_DIRECT_PROJECTION
bool sr_dsp1_project06_results(CpuState *cpu,uint16 *out) {
    assert(!attempts && !count);
    ++attempts;
    if (!ready) return false;
    memcpy(out,words,sizeof words);
    count=4;
    return true;
}
#endif
uint16 cpu_read16(CpuState *cpu,uint8 bank,uint16 addr) {
    if (!bank && addr<=0x1ffe) return sr_sc_word(cpu,addr);
    assert(count<4);
    assert(count ? (bank==cpu->DB && addr==0x6000) : (!bank && addr==0x7000));
    return words[count++];
}
void cpu_write16(CpuState *cpu,uint8 bank,uint16 addr,uint16 value) {abort();}
static int run(CpuState *cpu,int which,int fast){
    uint16 a,x,y,sp;uint8 p;unsigned n,z,v,c;
` + load + "\nswitch(which){\n")
	for j, b := range cases {
		prefix := fmt.Sprintf("t%d_", j)
		code := p.resultCode(b, b.head, prefix)
		if code == "" {
			t.Fatalf("missed case %d", j)
		}
		fmt.Fprintf(&src, "case %d: if(fast){\n%s\nreturn 0;}\n", j, code)
		for pc := b.head; ; {
			st := b.ops[pc]
			switch st.i.Opcode {
			case 0x60:
				fmt.Fprintf(&src, "%s%04x: break;\n", prefix, pc)
			case 0x10:
				src.WriteString("assert(n);\n")
			case 0x80:
				pc = uint16(st.i.Operand)
				continue
			default:
				if st.code == "" {
					t.Fatalf("missing reference for %s", st.i.Mnemonic)
				}
				src.WriteString(st.code + "\n")
			}
			if st.i.Opcode == 0x60 {
				break
			}
			pc = st.next
		}
	}
	src.WriteString("}\n" + save + `
    return 1;
}
int main(void) {
    static _Alignas(2) uint8 initial[8192],actual[8192],expected[8192];
    static const uint16 ix[]={0,1,0x14,0x15,0x16,0x1feb,0x1fec,0xffff};
    for(unsigned j=0;j<sizeof initial;j++) initial[j]=j*31+7;
    for(unsigned k=0;k<256;k++) {
        words[0]=0x8080u | k*257u;
        words[1]=k*511u; words[2]=65535u-k*655u; words[3]=k*2048u;
        for(unsigned i=0;i<sizeof ix/sizeof *ix;i++) for(int test=0;test<3;test++) for(ready=0;ready<=1;ready++) {
            CpuState cpu={.ram=actual,.P=k,.A=k*317u,.X=ix[i],.Y=0xff31,.S=0x1f00,.DB=(k&1)?0x80:0,
                          ._flag_C=k&1,._flag_N=(k>>1)&1,._flag_Z=(k>>2)&1,._flag_V=(k>>3)&1};
            CpuState before; memcpy(&before,&cpu,sizeof before);
            memcpy(actual,initial,sizeof actual);
            count=attempts=0;
            int hit=run(&cpu,test,1);
#ifdef SNESRECOMP_DSP1_DIRECT_PROJECTION
            assert(attempts==(test==2 || ix[i]<=0x1feb));
#else
            assert(!attempts);
#endif
            assert(hit==(ready && attempts));
            if(!hit) {
                assert(!count && !memcmp(&before,&cpu,sizeof cpu) && !memcmp(actual,initial,sizeof actual));
                continue;
            }
            assert(count==4);
            count=0; before.ram=expected; memcpy(expected,initial,sizeof expected);
            assert(run(&before,test,0) && count==4);
            before.ram=actual;
            assert(!memcmp(&before,&cpu,sizeof cpu) && !memcmp(actual,expected,sizeof actual));
        }
    }
}
`)
	dir := t.TempDir()
	file, bin := filepath.Join(dir, "results.c"), filepath.Join(dir, "results")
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
