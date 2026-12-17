package script

import (
	"encoding/binary"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/rom"
)

func scanFixture(t *testing.T, post bool, ptr uint16, limits []uint16) (*planner, *block, uint16) {
	t.Helper()
	// Use odd addresses for both the ROM row and the direct-page pointer.
	buf := []byte{0xbd, 3, 0, 0x85, 0x29, 0xa0, 0xfe, 0xff, 0xa5, 0x12}
	cmp := uint16(12)
	if post {
		buf[6], buf[7], cmp = 0, 0, 10
		buf = append(buf, 0xd1, 0x29, 0xc8, 0xc8)
	} else {
		buf = append(buf, 0xc8, 0xc8, 0xd1, 0x29)
	}
	b := fieldBlock(t, append(buf, 0x90, 0xfa, 0x60)...)
	p := &planner{Program: New(0x80), image: make(rom.Image, 0x8000)}
	b.loads = map[uint16]map[uint16]uint16{b.head: {0x9000: ptr, 0x9008: ptr}}
	for i := range b.loads[b.head] {
		binary.LittleEndian.PutUint16(p.image[i+3-0x8000:], ptr)
	}
	for j, v := range limits {
		off := int(ptr) - 0x8000 + 2*j
		if off >= 0 && off+1 < len(p.image) {
			binary.LittleEndian.PutUint16(p.image[off:], v)
		}
	}
	return p, b, b.head + cmp
}

func TestScriptThresholdProof(t *testing.T) {
	limits := []uint16{192, 112, 96, 24, 0}
	for _, post := range []bool{true, false} {
		p, b, cmp := scanFixture(t, post, 0x9503, limits)
		for _, bank := range []byte{0, 0x80} {
			p.Bank = bank
			if code := p.tableCode(b, cmp, "t"); !strings.Contains(code, "sc_rank") || !strings.Contains(code, "goto t8210;") {
				t.Fatalf("missing quantized scan for bank %02x: %s", bank, code)
			}
		}
		for _, addr := range []uint16{0x1fe0, 0x7fff, 0xfff7, 0xffff} {
			p, b, cmp := scanFixture(t, post, addr, limits)
			if p.tableCode(b, cmp, "t") != "" {
				t.Fatalf("unsafe table at %04x", addr)
			}
		}
		for name, mutate := range map[string]func(*planner, *block){
			"bank":                func(p *planner, b *block) { p.Bank = 0x40 },
			"unknown provenance":  func(p *planner, b *block) { b.loads = nil },
			"wrong ROM value":     func(p *planner, b *block) { p.image[0x1003]++ },
			"different pointer":   func(p *planner, b *block) { p.image[0x100b]++; b.loads[b.head][0x9008]++ },
			"wrong DP slot":       func(p *planner, b *block) { b.ops[b.head+3].i.Operand++ },
			"wrong branch target": func(p *planner, b *block) { b.ops[b.head+14].i.Operand++ },
			"wrong width":         func(p *planner, b *block) { b.ops[cmp].i.M = 1 },
			"other step":          func(p *planner, b *block) { delete(b.ops, b.head+10) },
			"no continuation":     func(p *planner, b *block) { delete(b.ops, b.head+16) },
			"ascending":           func(p *planner, b *block) { p.image[0x1505] = 255 },
		} {
			p, b, cmp := scanFixture(t, post, 0x9503, limits)
			mutate(p, b)
			if p.tableCode(b, cmp, "t") != "" {
				t.Fatalf("unsafe scan for %s (post=%v)", name, post)
			}
		}
		var long []uint16
		for j := 32; j >= 0; j-- {
			long = append(long, uint16(j))
		}
		p, b, cmp = scanFixture(t, post, 0x9503, long)
		if p.tableCode(b, cmp, "t") != "" {
			t.Fatal("exceeded scan bound")
		}
	}
}

func strideFixture(t *testing.T, same bool) (*planner, *block) {
	t.Helper()
	// LDX abs,Y or LDY abs,X.
	op := byte(0xbc)
	if same {
		op = 0xbe
	}
	b := fieldBlock(t, op, 3, 0, 0x60)
	p := &planner{Program: New(0x80), image: make(rom.Image, 0x8000)}
	b.loads = map[uint16]map[uint16]uint16{b.head: {}}
	for j := 0; j < 7; j++ {
		index := uint16(0x9040 + 8*j)
		value := uint16(j * 12000)
		if same {
			value = 0xcafe
		}
		binary.LittleEndian.PutUint16(p.image[index+3-0x8000:], value)
		b.loads[b.head][index] = value
	}
	return p, b
}

func TestScriptStrideProof(t *testing.T) {
	for _, same := range []bool{false, true} {
		p, b := strideFixture(t, same)
		code := p.tableCode(b, b.head, "t")
		if code == "" || strings.Contains(code, "sc_row") == same {
			t.Fatalf("bad specialization: %s", code)
		}
		delete(b.loads[b.head], 0x9058)
		if p.tableCode(b, b.head, "t") != "" {
			t.Fatal("accepted a hole in the stride")
		}
		p, b = strideFixture(t, same)
		p.image[0x1043]++
		if p.tableCode(b, b.head, "t") != "" {
			t.Fatal("cached row disagrees with the immutable image")
		}
		p, b = strideFixture(t, same)
		b.ops[b.head].i.Operand = 0x8000
		if p.tableCode(b, b.head, "t") != "" {
			t.Fatal("allowed a bank crossing")
		}
	}
}

func TestScriptTableMachine(t *testing.T) {
	cc, err := exec.LookPath("cc")
	if err != nil {
		t.Skip("C compiler required")
	}
	var src strings.Builder
	src.WriteString(runtimeHeader + "\n#endif\n#include <assert.h>\n")
	var calls strings.Builder
	for j, limits := range [][]uint16{{192, 112, 96, 24, 0}, {65535, 44001, 35000, 438, 0}} {
		for k, post := range []bool{false, true} {
			p, b, cmp := scanFixture(t, post, 0x9503, limits)
			code := p.tableCode(b, cmp, "t")
			if code == "" {
				t.Fatal("missing threshold lowering")
			}
			name := fmt.Sprintf("scan%d%d", j, k)
			fmt.Fprintf(&calls, "%s(&cpu,key,0,0x9503);%s(&cpu,key,2,0x9503);%s(&cpu,key,0,0x9504);\n", name, name, name)
			fmt.Fprintf(&src, "static void %s(CpuState* cpu,uint16 key,uint16 start,uint16 ptr){ const uint16 limits[]={", name)
			for _, w := range limits {
				fmt.Fprintf(&src, "%d,", w)
			}
			fmt.Fprintf(&src, `};
    uint16 a=key,y=start; uint8 p=0x83; unsigned v=1,n=1,z=1,c=0;
    sr_sc_store(cpu,0x29,ptr);
    %s
    assert((start || ptr!=0x9503) && a==key && y==start && n && z && !c && v && p==0x83);
    return;
t8210:;
    unsigned i=0;
    while(key<limits[i]) ++i;
    assert(!start && ptr==0x9503 && a==key && c==1 && v==1 && p==0x83);
    assert(y==2*(i+%d));
    uint16 last=%d ? y : (uint16)(key-limits[i]);
    assert(z==(last==0) && n==(last>>15));
}
`, code, k, k)
		}
	}
	for j, same := range []bool{false, true} {
		p, b := strideFixture(t, same)
		code := p.tableCode(b, b.head, "t")
		fmt.Fprintf(&calls, "stride%d(key);\n", j)
		fmt.Fprintf(&src, `static void stride%d(uint16 key){
    uint16 x=key,y=key; uint8 p=0xc3; unsigned n=1,z=1;
    unsigned pos=(unsigned)key-0x9040u;
    int hit=pos<=48u && !(pos&7u);
    %s
    assert(!hit && x==key && y==key && n && z && p==0xc3);
    return;
t8203:;
    uint16 result=%d ? 0xcafeu : (uint16)(12000u*(pos/8u));
    assert(hit && x==(%d ? result : key) && y==(%d ? key : result));
    assert(n==(result>>15) && z==(result==0) && p==(0x41u|(n<<7)|(z<<1)));
}
`, j, code, j, j, j)
	}
	fmt.Fprintf(&src, `int main(void) {
    static uint8 ram[0x2000]; CpuState cpu={.ram=ram};
    for (unsigned key=0;key<65536;key++){ %s }
    return 0;
}
`, calls.String())
	dir := t.TempDir()
	file, bin := filepath.Join(dir, "tables.c"), filepath.Join(dir, "tables")
	if err := os.WriteFile(file, []byte(src.String()), 0600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.CommandContext(t.Context(), cc, "-std=c11", "-O2", "-DSNESRECOMP_COMPACT_SHIPPING=1", "-DSNESRECOMP_FAST_BUS=0", "-I../../runtime/include", file, "-o", bin).CombinedOutput(); err != nil {
		t.Fatalf("cc: %v\n%s", err, out)
	}
	if out, err := exec.CommandContext(t.Context(), bin).CombinedOutput(); err != nil {
		t.Fatalf("machine: %v\n%s", err, out)
	}
}
