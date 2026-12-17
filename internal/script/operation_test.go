package script_test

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
	"github.com/DerrickGold/snesrecomp-go/internal/script"
)

func wideInstruction(t *testing.T, opcode byte, operand uint32) *cpu65816.Instruction {
	t.Helper()
	data := []byte{opcode, byte(operand), byte(operand >> 8), byte(operand >> 16)}
	i, err := cpu65816.Decode(data, 0, 0x9000, 0x80, 0, 0)
	if err != nil || i == nil {
		t.Fatalf("%02x: %v", opcode, err)
	}
	i.M, i.X = 0, 0
	return i
}

func TestOperationGuards(t *testing.T) {
	for _, opcode := range []byte{0x08, 0x20, 0x40, 0x4c, 0x60, 0x6b, 0x7c, 0x80, 0xd0, 0xda, 0xc2, 0xe2, 0xf8, 0xfb, 0xfc, 0x9a, 0x5b, 0xcb, 0xdb} {
		i := wideInstruction(t, opcode, 0)
		if got, ok := script.Operation(i); ok || got != "" {
			t.Errorf("%s escaped control/stack/width boundary", i.Mnemonic)
		}
	}
	for _, mutate := range []func(*cpu65816.Instruction){
		func(i *cpu65816.Instruction) { i.M = 1 },
		func(i *cpu65816.Instruction) { i.X = 1 },
		func(i *cpu65816.Instruction) { i.DispatchOpen = true },
		func(i *cpu65816.Instruction) { i.Operand = 0x100 },
		func(i *cpu65816.Instruction) { i.Mnemonic = "invalid" },
		func(i *cpu65816.Instruction) { i.Mode = cpu65816.IMP },
		func(i *cpu65816.Instruction) { i.Length++ },
	} {
		i := wideInstruction(t, 0xa5, 3)
		mutate(i)
		if _, ok := script.Operation(i); ok {
			t.Errorf("unexpectedly accepted %+v", i)
		}
	}
	for _, tc := range []struct {
		op       byte
		value    uint32
		contains string
	}{
		{0xad, 0x1ffe, "sr_sc_word("}, {0xad, 0x1fff, "cpu_read16("}, {0x8d, 0x1ffe, "sr_sc_store("}, {0x8d, 0x2000, "cpu_write16("},
		{0xb5, 0xff, "sr_sc_read("}, {0x95, 0xff, "sr_sc_write("}, {0xbd, 0xffff, "sc_addr >> 16"}, {0xd1, 3, "sr_sc_word("},
		{0xaf, 0x123456, "cpu_read16(cpu, 0x12u"}, {0x6a, 0, "c << 15"}, {0x2a, 0, " | c"}, {0xeb, 0, "(uint8)a"},
	} {
		i := wideInstruction(t, tc.op, tc.value)
		got, ok := script.Operation(i)
		if !ok || !strings.Contains(got, tc.contains) {
			t.Errorf("%02x wanted %q: %s", tc.op, tc.contains, got)
		}
	}
}

// Compare every accepted decoded opcode with ordinary IR emission. Vary
// both carry inputs, ROM/WRAM bank aliases, index carry, and stale P bits.
func TestOperationMatchesOrdinaryEmission(t *testing.T) {
	cc, err := exec.LookPath("cc")
	if err != nil {
		t.Skip("C compiler required")
	}
	var reference, fast, checks strings.Builder
	for opcode := range 256 {
		i := wideInstruction(t, byte(opcode), 0xfffff7)
		body, ok := script.Operation(i)
		if !ok {
			continue
		}
		fmt.Fprintf(&fast, "case %d: %s break;\n", opcode, body)
		fmt.Fprintf(&reference, "case %d: {\n", opcode)
		id := 0
		ops := lowering.Lower(i, func() ir.Value { id++; return ir.Value{ID: id} })
		for _, op := range ops {
			lines, err := codegen.EmitOperation(nil, op)
			if err != nil {
				t.Fatal(err)
			}
			reference.WriteString(strings.Join(lines, "\n") + "\n")
		}
		reference.WriteString("}break;\n")
		fmt.Fprintf(&checks, "check(%d);\n", opcode)
	}
	if n := strings.Count(checks.String(), "check("); n < 183 {
		t.Fatalf("lost wide opcode coverage: %d forms", n)
	}
	program := `
#include <snesrecomp/game/cpu.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
static uint8 ram[0x2000];
static uint32 target;
static uint16 written;
uint8 cpu_read8(CpuState *cpu, uint8 bank, uint16 addr) {
    if (!(bank & 0x40u) && addr<0x2000) return cpu->ram[addr];
    return (uint8)((addr^((unsigned)bank*79u)) + (addr>>8));
}
uint16 cpu_read16(CpuState *cpu,uint8 bank,uint16 addr){
    return (uint16)(cpu_read8(cpu,bank,addr) | (cpu_read8(cpu,bank+(addr==0xffff),addr+1)<<8));
}
void cpu_write16(CpuState *cpu,uint8 bank,uint16 addr,uint16 val) {
    if (!(bank & 0x40u) && addr<0x1fff) bank=0;
    target=((uint32)bank<<16)|addr; written=val;
}
static uint16 sr_sc_word(CpuState *cpu,uint16 addr){
    if(addr>=0x1fff) abort();
    return (uint16)(ram[addr]|(ram[addr+1]<<8));
}
static void sr_sc_store(CpuState *cpu,uint16 addr,uint16 value){
    if(addr>=0x1fff) abort();
    cpu_write16(cpu,0,addr,value);
}
static uint16 sr_sc_read(CpuState *cpu,uint16 addr){return cpu_read16(cpu,0,addr);}
static void sr_sc_write(CpuState *cpu,uint16 addr,uint16 value){cpu_write16(cpu,0,addr,value);}
static void ordinary(CpuState *cpu,int opcode){
    switch(opcode){` + reference.String() + `}
}
static void local(CpuState *cpu,int opcode){
    uint16 a=cpu->A,x=cpu->X,y=cpu->Y;
    unsigned n=cpu->_flag_N,z=cpu->_flag_Z,v=cpu->_flag_V,c=cpu->_flag_C;
    uint8 p=cpu->P;
    switch(opcode){` + fast.String() + `}
    cpu->A=a;cpu->X=x;cpu->Y=y;cpu->_flag_N=n;cpu->_flag_Z=z;cpu->_flag_V=v;cpu->_flag_C=c;cpu->P=p;
}
static void check(int op){
    const uint16 cases[]={0,1,8,9,0x7fff,0x8000,0xff08,0xff09,0xfffe,0xffff};
    for(unsigned k=0;k<sizeof cases/sizeof cases[0];k++) for(unsigned bits=0;bits<32;bits++){
        CpuState r={0},s;
        r.ram=ram;r.A=cases[k];r.X=cases[(k+1)%10];r.Y=cases[(k+4)%10];
        r.DB=bits&16?0x80:0;r.P=(uint8)((k*73)&0xc7);
        r._flag_C=bits&1;r._flag_Z=(bits>>1)&1;r._flag_N=(bits>>2)&1;r._flag_V=(bits>>3)&1;
        memcpy(&s,&r,sizeof s);
        ram[0xf7]=(uint8)r.A;ram[0xf8]=r.A>>8;
        target=~0u;written=0;
        ordinary(&r,op);
        uint32 destination=target;uint16 value=written;
        target=~0u;written=0;
        local(&s,op);
        if(memcmp(&r,&s,sizeof s)||destination!=target||written!=value) {
            fprintf(stderr,"opcode %02x, case %u, flags %u\n",op,k,bits);
            abort();
        }
    }
}
int main(void){
    for(unsigned i=0;i<sizeof ram;i++)ram[i]=(uint8)(i*15);
` + checks.String() + `return 0;}`
	dir := t.TempDir()
	source, exe := filepath.Join(dir, "machine.c"), filepath.Join(dir, "machine")
	if err := os.WriteFile(source, []byte(program), 0600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.CommandContext(t.Context(), cc, "-std=c11", "-O1", "-DSNESRECOMP_FAST_BUS=0", "-I../../runtime/include", source, "-o", exe).CombinedOutput(); err != nil {
		t.Fatalf("cc: %v\n%s", err, out)
	}
	if out, err := exec.CommandContext(t.Context(), exe).CombinedOutput(); err != nil {
		t.Fatalf("machine: %v\n%s", err, out)
	}
}
