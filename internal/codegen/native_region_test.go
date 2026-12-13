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

// Compile the original and optimized forms with the actual register helpers.
// Exercise mismatched live and decoded widths, especially a preserved B
// byte after a 16-bit result is written in 8-bit accumulator mode.
func TestNativeRegionRegisterContract(t *testing.T) {
	if testing.Short() {
		t.Skip("host C contract")
	}
	cc, err := exec.LookPath("cc")
	if err != nil {
		t.Skip("needs a C compiler")
	}
	var source strings.Builder
	source.WriteString("#include <string.h>\n#include <stdio.h>\n#include \"snesrecomp/game/cpu.h\"\n")
	count := 0
	for _, reg := range []ir.Reg{ir.A, ir.X, ir.Y} {
		for _, first := range []int{0, 1, 2} {
			for _, second := range []int{0, 1, 2} {
				for _, width := range []int{1, 2} {
					v, r, z := ir.Value{ID: 1}, ir.Value{ID: 2}, ir.Value{ID: 3}
					original := []ir.Op{
						ir.ReadParameter{Parameter: ir.Parameter{Slot: 0, Width: 2}, Out: v},
						ir.WriteReg{Reg: reg, Width: first, Src: v}, ir.SetNZ{Src: v, Width: 2},
						ir.ReadReg{Reg: reg, Out: r}, ir.Shift{Kind: ir.ROR, Src: r, Width: width, Out: z},
						ir.WriteReg{Reg: reg, Width: second, Src: z}, ir.SetNZ{Src: z, Width: width},
					}
					opt, _ := ir.CollapseRegionState(original)
					fmt.Fprintf(&source, "static void run%d(CpuState *cpu, uint16 _operand0, int trial) {\nif (!trial) {\n", count)
					for j, ops := range [][]ir.Op{original, opt} {
						if j > 0 {
							source.WriteString("} else {\n")
						}
						for _, op := range ops {
							lines, err := EmitOperation(&Context{}, op)
							if err != nil {
								t.Fatal(err)
							}
							source.WriteString(strings.Join(lines, "\n") + "\n")
						}
					}
					source.WriteString("}\n}\n")
					count++
				}
			}
		}
	}
	source.WriteString("int main(void) {\nvoid (*run[])(CpuState*,uint16,int)={")
	for i := 0; i < count; i++ {
		fmt.Fprintf(&source, "run%d,", i)
	}
	source.WriteString(`
};
for(unsigned fn=0;fn<sizeof(run)/sizeof(*run);fn++) {
    for(unsigned i=0;i<65536;i++) {
        CpuState a,b;
        memset(&a,0,sizeof(a));
        a.A=i^0xa500u; a.X=i^0x6300u; a.Y=i^0xcc00u;
        a.P=i>>8; a._flag_C=(i>>2)&1;
        a.m_flag=i&1; a.x_flag=(i>>1)&1;
        memcpy(&b,&a,sizeof(a));
        uint16 data=(uint16)(i*257u+0x7183u);
        run[fn](&a,data,0);
        run[fn](&b,data,1);
        if(memcmp(&a,&b,sizeof(a))) {
            fprintf(stderr,"native region %u case %u\n",fn,i);
            return 1;
        }
    }
}
return 0;
}
`)
	root := t.TempDir()
	path := filepath.Join(root, "test.c")
	if err := os.WriteFile(path, []byte(source.String()), 0600); err != nil {
		t.Fatal(err)
	}
	binary := filepath.Join(root, "contract")
	if out, err := exec.Command(cc, "-std=c11", "-O2", "-I../../runtime/include", path, "-o", binary).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if out, err := exec.Command(binary).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

func TestNativeRegionSelectionLimitAndOrder(t *testing.T) {
	c := NewCompactCatalog()
	c.NativeRegions = 1
	for _, name := range []string{"z", "a", "short", "macro"} {
		c.macroSites[name] = map[uint32]struct{}{1: {}, 2: {}, 3: {}, 4: {}}
	}
	c.regionLength = map[string]int{"a": 8, "z": 8, "short": 6}
	for range 10 {
		chosen := c.RepeatedMacros()
		if len(chosen) != 2 || !chosen["a"] || !chosen["macro"] {
			t.Fatalf("unexpected region selection: %v", chosen)
		}
	}
	c.NativeRegions = 0
	if chosen := c.RepeatedMacros(); len(chosen) != 1 || !chosen["macro"] {
		t.Fatal("region limit changed ordinary macro selection")
	}
}
