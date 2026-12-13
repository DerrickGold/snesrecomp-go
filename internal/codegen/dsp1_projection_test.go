package codegen

import (
	"fmt"
	"github.com/DerrickGold/snesrecomp-go/internal/ir"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// This tests the generated transaction's API contract, CPU effects, input
// words and guarded fallback order. DSP arithmetic is checked separately
// against the firmware interpreter by the runtime's lockstep mode.
func TestProjectionPackedTransactionContract(t *testing.T) {
	for _, share := range []bool{false, true} {
		t.Run(fmt.Sprintf("shared_nz_%t", share), func(t *testing.T) { checkProjectionTransaction(t, share) })
	}
}

func checkProjectionTransaction(t *testing.T, share bool) {
	cc, err := exec.LookPath("cc")
	if err != nil {
		t.Skip("requires C compiler")
	}
	ops := []ir.Op{ir.ReadReg{Reg: ir.A, Out: ir.Value{ID: 1}}, ir.Write{Seg: ir.SegRef{Kind: ir.AbsoluteBank, Offset: 0x6000}, Width: 1, Src: ir.Value{ID: 1}}, ir.RepFlags{Mask: 0x20}}
	index := ir.X
	for i := 0; i < 3; i++ {
		v, w := ir.Value{ID: 2 + i*2}, ir.Value{ID: 3 + i*2}
		ops = append(ops, ir.Read{Seg: ir.SegRef{Kind: ir.Direct, Index: &index, Offset: uint32(0xfb + 2*i)}, Width: 2, Out: v},
			ir.Write{Seg: ir.SegRef{Kind: ir.Direct, Offset: uint32(1 + 2*i)}, Width: 2, Src: v},
			ir.WriteReg{Reg: ir.A, Src: v}, ir.SetNZ{Width: 2, Src: v}, ir.ReadReg{Reg: ir.A, Out: w},
			ir.Write{Seg: ir.SegRef{Kind: ir.AbsoluteBank, Offset: 0x6000}, Width: 2, Src: w})
	}
	catalog := NewCompactCatalog()
	var source strings.Builder
	source.WriteString("#include <snesrecomp/game/cpu.h>\n#include <snesrecomp/game/generated_support.h>\n#include \"compact_v2.h\"\n")
	for i, sequence := range [][]ir.Op{ops, {ir.DSP1Projection{Ops: ops}}} {
		fmt.Fprintf(&source, "static void run%d(CpuState *cpu) {\n", i)
		for _, op := range sequence {
			lines, err := EmitOperation(&Context{}, op)
			if err != nil {
				t.Fatal(err)
			}
			source.WriteString(strings.Join(lines, "\n") + "\n")
		}
		source.WriteString("}\n")
	}
	catalog.ShareNZ = share
	packed, ok := catalog.BuildCompactRunOp([]ir.Op{ir.DSP1Projection{Ops: ops}})
	if !ok {
		t.Fatal("cannot pack transaction")
	}
	fmt.Fprintf(&source, "static void run2(CpuState *cpu) {%s}\n", catalog.CompactRun([]CompactRunOp{packed}, nil))
	source.WriteString(`
#include <stdio.h>
#include <string.h>
#undef cpu_read8
#undef cpu_read16
#undef cpu_write8
#undef cpu_write16
static uint8 ram[0x2000];
static uint16 input[3], bus[7];
static unsigned count, trace[32], traces, enabled, submissions, begins;
struct Dsp1 { unsigned unused; };
static struct Dsp1 device;
uint8 cpu_read8(CpuState *cpu,uint8 bank,uint16 address) {
 (void)cpu;(void)bank; trace[traces++]=0x10000u|address;
 return ram[address];
}
uint16 cpu_read16(CpuState *cpu,uint8 bank,uint16 address) {
 uint16 low=cpu_read8(cpu,bank,address); return low|((uint16)cpu_read8(cpu,bank,address+1)<<8);
}
uint16 sr_bus_read16_fallback(CpuState *cpu,uint8 bank,uint16 address) {return cpu_read16(cpu,bank,address);}
void cpu_write8(CpuState *cpu,uint8 bank,uint16 address,uint8 value) {
 (void)cpu;(void)bank;trace[traces++]=0x20000u|address;
 if (bank==0 && address<sizeof ram) {ram[address]=value;return;}
 if(count==7)__builtin_trap();
 bus[count++]=value;
}
void cpu_write16(CpuState *cpu,uint8 bank,uint16 address,uint16 value) {
 cpu_write8(cpu,bank,address,value);cpu_write8(cpu,bank,address+1,value>>8);
}
void sr_bus0_write16(CpuState *cpu,uint16 address,uint16 value) {cpu_write16(cpu,0,address,value);}
struct Dsp1 *sr_dsp1_project06_begin(CpuState *cpu,uint8 command) {
 (void)cpu;begins++;return enabled&&command==6?&device:0;
}
void sr_dsp1_project06_submit(struct Dsp1 *dsp,uint16 x,uint16 y,uint16 z) {
 if(dsp!=&device) __builtin_trap();
 submissions++; bus[count++]=6;
 uint16 words[]={x,y,z};for(unsigned i=0;i<3;i++){bus[count++]=words[i]&255;bus[count++]=words[i]>>8;}
}
static void (*const runs[])(CpuState *)={run0,run1,run2};
int main(void) {
 for(unsigned mode=0;mode<4;mode++) for(unsigned value=0;value<65536;value++) {
  input[0]=value;input[1]=value^0x55aa;input[2]=~value;
  // REP applies X width. A 16-bit index reaches the final mirrored word.
  const unsigned base=(mode&1)?0x1fa:0x1ffa;
  for(unsigned i=0;i<3;i++){ram[base+2*i]=input[i];ram[base+2*i+1]=input[i]>>8;}
  for(unsigned fast=0;fast<2;fast++) {
   CpuState expected={0};uint16 expected_bus[7];unsigned expected_trace[32],expected_traces=0;
   for(unsigned run=0;run<3;run++) {
    CpuState cpu={.A=6,.ram=ram,.X=0x1eff,.Y=0xabcd,.DB=0x80,.m_flag=mode>>1,.x_flag=mode&1,
      .P=(uint8)(mode<<4),._flag_C=value&1,._flag_V=(value>>1)&1};
    memset(ram+1,0x55,6);
    count=traces=submissions=begins=0;enabled=fast;runs[run](&cpu);
    if(count!=7 || memcmp(ram+1,ram+base,6)){
     fprintf(stderr,"WRAM mismatch mode=%u value=%u fast=%u run=%u\n",mode,value,fast,run);return 2;
    }
    if(!run){expected=cpu;memcpy(expected_bus,bus,sizeof bus);expected_traces=traces;memcpy(expected_trace,trace,sizeof trace);}
    else if(memcmp(&expected,&cpu,sizeof cpu) || memcmp(expected_bus,bus,sizeof bus) ||
      begins!=1 || submissions!=fast || (!fast && (traces!=expected_traces || memcmp(expected_trace,trace,traces*sizeof *trace)))) {
     fprintf(stderr,"transaction mismatch mode=%u value=%u fast=%u run=%u\n",mode,value,fast,run);return 1;
    }
   }
  }
 }
 return 0;
}
`)
	work := t.TempDir()
	header, support := catalog.Sources(nil)
	for name, contents := range map[string]string{"test.c": source.String(), "compact_v2.h": header, "compact_v2.c": support} {
		if err := os.WriteFile(filepath.Join(work, name), []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if strings.Contains(support, "sr_read_wram16") != share {
		t.Fatal("unexpected guarded read policy")
	}
	for _, threaded := range []string{"0", "1"} {
		for _, bus := range []string{"0", "2"} {
			binary := filepath.Join(work, "test")
			args := []string{"-DSNESRECOMP_FAST_BUS=" + bus, "-DSNESRECOMP_COMPACT_SHIPPING=1", "-O2", "-std=gnu11", "-DSNESRECOMP_COMPACT_THREADED_RUN=" + threaded, "-I", "../../runtime/include", filepath.Join(work, "test.c"), filepath.Join(work, "compact_v2.c"), "-o", binary}
			if output, err := exec.Command(cc, args...).CombinedOutput(); err != nil {
				t.Fatalf("compile: %v\n%s", err, output)
			}
			if output, err := exec.Command(binary).CombinedOutput(); err != nil {
				t.Fatalf("transaction: %v\n%s", err, output)
			}
		}
	}
}
