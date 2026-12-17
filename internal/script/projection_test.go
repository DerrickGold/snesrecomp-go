package script

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/codegen"
	"github.com/DerrickGold/snesrecomp-go/internal/cpu65816"
	"github.com/DerrickGold/snesrecomp-go/internal/ir"
	"github.com/DerrickGold/snesrecomp-go/internal/lowering"
)

// Synthetic fixed-point inputs, including independent offsets, nonzero
// constants and overlap between the scratch word and subsequent reads.
func projectionBody(t *testing.T, variant int) []*cpu65816.Instruction {
	t.Helper()
	data := []byte{0x9b, 0xa6, 0x91, 0xe2, 0x20, 0xa9, 6, 0x8d, 0, 0x60, 0xc2, 0x20}
	axis := func(low, high, scratch byte, shift int) {
		data = append(data, 0xb5, low, 0x85, scratch, 0xb5, high)
		for range shift {
			data = append(data, 0x06, scratch, 0x2a)
		}
		data = append(data, 0x8d, 0, 0x60)
	}
	if variant == 2 {
		axis(0x34, 0x22, 0x23, 7)
		axis(0x22, 0x21, 0x23, 1)
	} else {
		axis(0x1f, 0x33, 0x05, 2)
		axis(0x4a, 0x50, 0x05, 2)
	}
	switch variant {
	case 0:
		data = append(data, 0xa9, 0xc3, 0xab)
	case 1:
		data = append(data, 0xb5, 0xff, 0x4a, 0x4a, 0x4a, 0x4a, 0x4a, 0x4a,
			0x18, 0x69, 0, 0xfe, 0x49, 0, 0xfe)
	case 2:
		data = append(data, 0xb5, 0x22, 0x18, 0x69, 0xff, 0x7f, 0x49, 0xab, 0xcd)
	}
	data = append(data, 0x8d, 0, 0x60, 0x64, 0x2a, 0xbb, 0xe8, 0xe8, 0x7c, 0x11, 0x04)
	var result []*cpu65816.Instruction
	var m uint8
	for offset := 0; offset < len(data); {
		i, err := cpu65816.Decode(data, offset, uint16(0xa100+offset), 0x87, m, 0)
		if err != nil || i == nil {
			t.Fatalf("decode at %d: %v", offset, err)
		}
		i.M, i.X = m, 0
		result = append(result, i)
		switch i.Mnemonic {
		case "SEP":
			m = 1
		case "REP":
			m = 0
		}
		offset += int(i.Length)
	}
	return result
}

func TestProjectionBoundaries(t *testing.T) {
	body := projectionBody(t, 1)
	want := len(body) - 3
	if out, count := Projection(body); count != want || out == "" {
		t.Fatalf("matched %d instructions, want %d", count, want)
	}
	reject := func(b []*cpu65816.Instruction) {
		t.Helper()
		if out, count := Projection(b); count != 0 || out != "" {
			t.Fatalf("accepted an unsafe prefix (%d instructions)", count)
		}
	}
	for pos, item := range body[:want] {
		reject(body[:pos])
		old := *item
		item.M ^= 1
		reject(body)
		*item = old
		item.DispatchOpen = true
		reject(body)
		*item = old
		if item.Mode == cpu65816.ABS || item.Mnemonic == "ASL" || item.Mnemonic == "SEP" ||
			item.Mnemonic == "REP" || item.M == 1 && item.Mnemonic == "LDA" {
			item.Operand ^= 1
			reject(body)
			*item = old
		}
	}
}

// Compare the ordinary per-instruction emitter with the script fast path.
// Capture the actual seven port bytes rather than depending on DSP firmware.
func TestProjectionMatchesOrdinaryEmission(t *testing.T) {
	cc, err := exec.LookPath("cc")
	if err != nil {
		t.Skip("requires a C compiler")
	}
	var reference, fast strings.Builder
	for variant := range 3 {
		body := projectionBody(t, variant)
		out, consumed := Projection(body)
		if consumed != len(body)-3 || out == "" {
			t.Fatalf("variant %d consumed %d instructions", variant, consumed)
		}
		fmt.Fprintf(&fast, "case %d:\n%s\nbreak;\n", variant, out)
		aligned, n := alignedProjection(body)
		if n != consumed || strings.Contains(aligned, "sr_sc_word(") ||
			!strings.Contains(aligned, "sr_sc_even(cpu, sc_index + ") ||
			!strings.Contains(aligned, "sr_sc_odd(cpu, sc_index + ") {
			t.Fatalf("missing fixed-parity lowering for variant %d: %s", variant, aligned)
		}
		for _, i := range body[:n] {
			if i.Mode != cpu65816.DPX {
				continue
			}
			helper := "sr_sc_even"
			if i.Operand&1 != 0 {
				helper = "sr_sc_odd"
			}
			if !strings.Contains(aligned, fmt.Sprintf("%s(cpu, sc_index + 0x%02xu)", helper, i.Operand)) {
				t.Fatalf("incorrect alignment for X + %02x", i.Operand)
			}
		}
		fmt.Fprintf(&fast, "case %d:\n%s\nbreak;\n", variant+3, aligned)
		fmt.Fprintf(&reference, "case %d: {\n", variant)
		id := 0
		for _, i := range body[:consumed] {
			for _, op := range lowering.Lower(i, func() ir.Value { id++; return ir.Value{ID: id} }) {
				lines, err := codegen.EmitOperation(nil, op)
				if err != nil {
					t.Fatal(err)
				}
				reference.WriteString(strings.Join(lines, "\n") + "\n")
			}
		}
		reference.WriteString("}break;\n")
	}
	source := runtimeHeader + `
#endif
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
struct Dsp1 { unsigned unused; };
static struct Dsp1 device;
static _Alignas(2) uint8 ram[8192];
static uint8 initial[8192], expected[8192], bus[7], captured[7];
static unsigned enabled, begins, count;
uint16 cpu_read16(CpuState *cpu, uint8 bank, uint16 addr) {
    if (bank != 0) abort();
    return sr_sc_word(cpu, addr);
}
uint8 cpu_read8(CpuState *cpu, uint8 bank, uint16 addr) {
    if (bank != 0 || addr >= sizeof ram) abort();
    return cpu->ram[addr];
}
static void writeByte(uint8 value) {
    if (count >= sizeof bus) abort();
    bus[count++] = value;
}
void cpu_write8(CpuState *cpu, uint8 bank, uint16 addr, uint8 v) {
    if (bank != cpu->DB || addr != 0x6000) abort();
    writeByte(v);
}
void cpu_write16(CpuState *cpu, uint8 bank, uint16 addr, uint16 v) {
    if (!bank) sr_sc_store(cpu, addr, v);
    else { cpu_write8(cpu, bank, addr, v); writeByte(v >> 8); }
}
struct Dsp1 *sr_dsp1_project06_begin(CpuState *cpu, uint8 cmd) {
    if (cmd != 6 || cpu->X != sr_sc_word(cpu, 0x91) || cpu->X >= 0x1f00) abort();
    ++begins;
    return enabled ? &device : NULL;
}
void sr_dsp1_project06_submit(struct Dsp1 *d, uint16 sx, uint16 sy, uint16 sz) {
    if (d != &device) abort();
    writeByte(6); writeByte(sx); writeByte(sx >> 8);
    writeByte(sy); writeByte(sy >> 8); writeByte(sz); writeByte(sz >> 8);
}
static void ordinary(CpuState *cpu, unsigned variant) {
    switch (variant) { ` + reference.String() + ` }
}
static int fused(CpuState *cpu, unsigned variant) {
    uint16 a=cpu->A, x=cpu->X, y=cpu->Y;
    unsigned n=cpu->_flag_N, z=cpu->_flag_Z, v=cpu->_flag_V, c=cpu->_flag_C;
    uint8 p=cpu->P;
    switch (variant) { ` + fast.String() + ` }
    cpu->A=a; cpu->X=x; cpu->Y=y; cpu->P=p;
    cpu->_flag_N=n; cpu->_flag_Z=z; cpu->_flag_V=v; cpu->_flag_C=c;
    return 1;
slow:
    return 0;
}
int main(void) {
    for (unsigned test=0; test<3*0x1f02u; test++) {
        unsigned variant=test%3, index=test/3;
        if (index>0x1f00) index=0xffff;
        CpuState original={.A=0xbeef, .X=(uint16)(test*73), .Y=0xface, .ram=ram, .DB=0x87,
            .P=(uint8)(test*19), ._flag_V=test&1, ._flag_C=(test>>1)&1, ._flag_I=(test>>2)&1};
        if (test%11==0) original.X=0;
        for (unsigned i=0; i<sizeof ram; i++) ram[i]=(uint8)(i*71 + test*43);
        sr_sc_store(&original, 0x91, index);
        memcpy(initial, ram, sizeof ram);
        for (unsigned aligned=0; aligned<2; ++aligned) for (enabled=0; enabled<2; enabled++) {
            CpuState ref, got;
            memcpy(&ref, &original, sizeof ref); memcpy(&got, &original, sizeof got);
            memcpy(ram, initial, sizeof ram);
            count=begins=0;
            unsigned guarded=index<0x1f00 && !(aligned && (index&1u));
            unsigned accepted=enabled && guarded;
            if (accepted) ordinary(&ref, variant);
            if (count!=accepted*7) return 1;
            memcpy(captured, bus, count);
            memcpy(expected, ram, sizeof ram);
            memcpy(ram, initial, sizeof ram);
            count=begins=0;
            if (fused(&got, variant+3*aligned)!=accepted || count!=accepted*7 ||
                begins!=guarded || memcmp(captured,bus,count) ||
                memcmp(expected,ram,sizeof ram) || memcmp(&ref,&got,sizeof got)) {
                fprintf(stderr, "projection mismatch test=%u variant=%u index=%x enabled=%u aligned=%u\n",
                        test,variant,index,enabled,aligned);
                return 2;
            }
        }
    }
    return 0;
}
`
	dir := t.TempDir()
	src, exe := filepath.Join(dir, "projection.c"), filepath.Join(dir, "projection")
	if err := os.WriteFile(src, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.CommandContext(t.Context(), cc, "-std=c11", "-O2", "-DSNESRECOMP_FAST_BUS=0",
		"-DSNESRECOMP_DSP1_DIRECT_PROJECTION=1", "-DSNESRECOMP_COMPACT_SHIPPING=1", "-I../../runtime/include", src, "-o", exe).CombinedOutput(); err != nil {
		t.Fatalf("cc: %v\n%s", err, out)
	}
	if out, err := exec.CommandContext(t.Context(), exe).CombinedOutput(); err != nil {
		t.Fatalf("machine: %v\n%s", err, out)
	}
}
