package codegen

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// Compare the generated helper with the ordinary instruction emitter. Use
// the same value IDs in each instruction to exercise instruction-local SSA.
func TestWRAMGatherExecution(t *testing.T) {
	cc, err := exec.LookPath("cc")
	if err != nil || testing.Short() {
		t.Skip("host C contract")
	}
	var source strings.Builder
	source.WriteString(`
#include <stdio.h>
#include <string.h>
#include "snesrecomp/game/cpu.h"
#include "snesrecomp/game/trace.h"
static unsigned watched, accesses, factor, product;
int sr_unobserved_wram(unsigned math) { return !watched; }
void sr_commit_multiply(uint8 f, uint16 v, unsigned n) {
    factor=f; product=v; accesses+=n;
}
static unsigned offset(unsigned b, unsigned a) {
    return (b==0x7f ? 0x10000 : 0) + a;
}
uint8 (cpu_read8)(CpuState *cpu, uint8 b, uint16 a) {
    if (!(b&64) && a==0x4217) { accesses++; return product>>8; }
    return cpu->ram[offset(b,a)];
}
uint16 sr_bus_read16_fallback(CpuState *cpu, uint8 b, uint16 a) {
    if (!(b&64) && a==0x4216) { accesses++; return product; }
    return (cpu_read8)(cpu,b,a) | ((cpu_read8)(cpu,b+(a==65535),(uint16)(a+1))<<8);
}
void (cpu_write8)(CpuState *cpu, uint8 b, uint16 a, uint8 v) {
    if (!(b&64) && a==0x4202) { accesses++; factor=v; }
    else if (!(b&64) && a==0x4203) { accesses++; product=factor*v; }
    else cpu->ram[offset(b,a)]=v;
}
void (cpu_write16)(CpuState *cpu,uint8 b,uint16 a,uint16 v) {
    (cpu_write8)(cpu,b,a,v); (cpu_write8)(cpu,b,a+1,v>>8);
    if (!(b&64) && a==0x4202) accesses--;
}
void sr_bus0_write8(CpuState *cpu,uint16 a,uint8 v) { (cpu_write8)(cpu,0,a,v); }
uint8 sr_bus0_read8(CpuState *cpu,uint16 a) { return (cpu_read8)(cpu,0,a); }
void sr_bus0_write16(CpuState *cpu,uint16 a,uint16 v) { (cpu_write16)(cpu,0,a,v); }
uint16 sr_bus0_read16_dp(CpuState *cpu,uint16 a) { return sr_bus_read16_fallback(cpu,0,a); }
`)
	x, y := ir.X, ir.Y
	v, w, z := ir.Value{ID: 1}, ir.Value{ID: 2}, ir.Value{ID: 3}
	load := func(seg ir.SegRef, width int) []ir.Op {
		return []ir.Op{
			ir.Read{Seg: seg, Width: width, Out: v}, ir.WriteReg{Reg: ir.A, Src: v}, ir.SetNZ{Src: v, Width: width}}
	}
	store := func(seg ir.SegRef, width int) []ir.Op {
		return []ir.Op{
			ir.ReadReg{Reg: ir.A, Out: v}, ir.Write{Seg: seg, Width: width, Src: v}}
	}
	abs := func(off uint32) ir.SegRef { return ir.SegRef{Kind: ir.AbsoluteBank, Offset: off} }
	bodies := [][][]ir.Op{
		{
			{ir.RepFlags{Mask: 0x20}},
			load(ir.SegRef{Kind: ir.DPIndirect, Offset: 2, Index: &y}, 2),
			store(ir.SegRef{Kind: ir.Direct, Offset: 4}, 2),
			{ir.SepFlags{Mask: 0x20}},
			load(ir.SegRef{Kind: ir.DPIndirect, Offset: 4, Index: &y}, 1),
			store(ir.SegRef{Kind: ir.AbsoluteBank, Offset: 0x4000, Index: &x}, 1),
			{ir.IncReg{Reg: ir.X, Delta: 1}},
			{ir.IncMem{Seg: ir.SegRef{Kind: ir.Direct, Offset: 4}, Width: 1, Delta: -1}},
		},
		{
			store(abs(0x4202), 2),
			load(abs(0x4216), 2),
			store(abs(0x4203), 1),
			load(abs(0x4217), 1),
			{ir.ReadReg{Reg: ir.A, Out: v}, ir.ConstI{Value: 0x80, Width: 1, Out: w},
				ir.Alu{Kind: ir.Add, LHS: v, RHS: w, Width: 1, Out: &z}, ir.WriteReg{Reg: ir.A, Src: z}},
			store(abs(0x4202), 1), // changes the latch, leaves the last product intact
		},
	}
	for i, body := range bodies {
		p, ok := ir.PlanWRAMGather(body)
		if !ok || p.Count != len(body) {
			t.Fatalf("incomplete plan %+v", p)
		}
		c := NewCompactCatalog()
		name := c.WRAMGatherHelper(p, body)
		if name == "" {
			t.Fatal("missing helper")
		}
		fmt.Fprintf(&source, "static int fast%d(CpuState *state) {\n%s\n}\nstatic void slow%d(CpuState *cpu) {\n", i, c.helpers[name].body, i)
		for _, ins := range body {
			source.WriteString("{\n")
			for _, op := range ins {
				lines, err := EmitOperation(nil, op)
				if err != nil {
					t.Fatal(err)
				}
				source.WriteString(strings.Join(lines, "\n") + "\n")
			}
			source.WriteString("}\n")
		}
		source.WriteString("}\n")
	}
	source.WriteString(`
static uint8 ram[131072], other[131072];
int main(void) {
    for (unsigned n=0; n<sizeof ram; ++n) ram[n]=(n*71u)^(n>>4);
    for (unsigned m=0; m<2; ++m) for (unsigned n=0; n<512; ++n) {
        CpuState a={0},b;
        a.ram=ram; a.A=n*127u; a.X=(uint8)n; a.Y=(uint8)(n>>1);
        a.P=(n&0xe7)|0x10; cpu_p_to_mirrors(&a);
        a.DB=m?(n&1?0xbf:0):(0x7e + (n&1)); a.D=(n&4)?0x1ffa:0;
        ram[a.D+2]=0xff; ram[a.D+3]=0xff; /* word crosses a bank, with and without index */
        watched=0;
        for(unsigned bad=0;bad<7;bad++) {
            CpuState x=a,copy;
            switch(bad) {
            case 0: x.DB=m?0x7e:0; break;
            case 1: x.X=256; break;
            case 2: x.x_flag=0; break;
            case 3: x.emulation=1; break;
            case 4: x.D=0x2000; break;
            case 5: watched=1; break;
            case 6: if (!m) continue; x._flag_D=1; break;
            }
            memcpy(&copy,&x,sizeof x); memcpy(other,ram,sizeof ram);
            accesses=0;
            if ((m?fast1:fast0)(&x) || accesses || memcmp(&copy,&x,sizeof x) || memcmp(ram,other,sizeof ram)) return 2;
            watched=0;
        }
        memcpy(other,ram,sizeof ram); memcpy(&b,&a,sizeof b); b.ram=other;
        factor=product=accesses=0;
        (m?slow1:slow0)(&a);
        unsigned f=factor,v=product,k=accesses;
        factor=product=accesses=0;
        if (!(m?fast1:fast0)(&b)) return 3;
        b.ram=ram;
        if (memcmp(&a,&b,sizeof a) || memcmp(ram,other,sizeof ram) || f!=factor || v!=product || k!=accesses) {
            fprintf(stderr,"body %u case %u\n",m,n); return 4;
        }
    }
    return 0;
}
`)
	dir := t.TempDir()
	file, exe := filepath.Join(dir, "main.c"), filepath.Join(dir, "contract")
	if err := os.WriteFile(file, []byte(source.String()), 0600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(cc, "-std=c11", "-O2", "-DSNESRECOMP_COMPACT_SHIPPING=1", "-DSNESRECOMP_FAST_BUS=2", "-I../../runtime/include", file, "-o", exe).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if out, err := exec.Command(exe).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}
