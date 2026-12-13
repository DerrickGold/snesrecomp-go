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

func TestPackedALU(t *testing.T) {
	a, b, out := ir.Value{ID: 1}, ir.Value{ID: 2}, ir.Value{ID: 3}
	for _, op := range []ir.Alu{{Kind: ir.Compare, Width: 2, Out: &out}, {Kind: ir.Add, Width: 1}, {Kind: ir.Sub, Width: 2}, {Kind: ir.Add, Width: 4, Out: &out}} {
		if sharePackedALU(op) {
			t.Fatalf("unexpected shared ALU: %+v", op)
		}
	}
	for _, native := range []bool{false, true} {
		t.Run(fmt.Sprintf("native=%t", native), func(t *testing.T) { testPackedALU(t, native, a, b, out) })
	}
}

func testPackedALU(t *testing.T, native bool, a, b, out ir.Value) {
	plain, shared := NewCompactCatalog(), NewCompactCatalog()
	shared.ShareNativeALU = native
	shared.SharePackedALU = true
	var tests strings.Builder
	for _, kind := range []ir.AluKind{ir.Add, ir.Sub} {
		for _, width := range []int{1, 2} {
			op := ir.Alu{Kind: kind, Width: width, LHS: a, RHS: b, Out: &out}
			ops := []ir.Op{ir.ReadReg{Reg: ir.A, Out: a}, ir.ReadReg{Reg: ir.X, Out: b}, op, ir.WriteReg{Reg: ir.A, Src: out}}
			x, ok := plain.BuildCompactRunOp(ops)
			y, ok2 := shared.BuildCompactRunOp(ops)
			if !ok || !ok2 || x.key != y.key || strings.Contains(x.body, "sr_packed_") || !strings.Contains(y.body, packedALUName(op)) {
				t.Fatalf("bad packed operation %v %v", x, y)
			}
			call := shared.CompactRun([]CompactRunOp{y}, nil)
			if plain.CompactRun([]CompactRunOp{x}, nil) != call {
				t.Fatal("changed record identity")
			}
			tests.WriteString("{ CpuState expected=initial,actual=initial; CpuState *cpu=&expected;\n")
			for _, step := range ops {
				lines, err := EmitOperation(&Context{}, step)
				if err != nil {
					t.Fatal(err)
				}
				tests.WriteString(strings.Join(lines, "\n") + "\n")
			}
			tests.WriteString("cpu=&actual; " + call + "\n")
			check := "if(cpu->A!=expected.A||cpu->P!=expected.P||cpu->_flag_C!=expected._flag_C||cpu->_flag_V!=expected._flag_V||cpu->_flag_N!=expected._flag_N||cpu->_flag_Z!=expected._flag_Z) return %d;\n"
			fmt.Fprintf(&tests, check, width)
			if native {
				tests.WriteString("{actual=initial;\n")
				for _, step := range ops {
					lines, err := EmitOperation(&Context{Compact: shared}, step)
					if err != nil {
						t.Fatal(err)
					}
					code := strings.Join(lines, "\n")
					if _, ok := step.(ir.Alu); ok && !strings.Contains(code, packedALUName(op)) {
						t.Fatal("missing native call")
					}
					tests.WriteString(code + "\n")
				}
				fmt.Fprintf(&tests, check, width+2)
				tests.WriteString("}\n")
			}
			tests.WriteString("}\n")
		}
	}
	header, support := shared.Sources(nil)
	original, baseline := plain.Sources(nil)
	if (!native && original != header) || strings.Contains(header, "sr_packed_add") != native || strings.Contains(baseline, "sr_packed_add") {
		t.Fatal("feature leaked or record metadata changed")
	}
	cc, err := exec.LookPath("cc")
	if err != nil {
		t.Skip("C compiler unavailable")
	}
	// Sweep every 8-bit operand pair and every 16-bit lhs with boundary and mixed rhs values.
	main := `#include "compact_v2.h"
int main(void) {
    for (unsigned flags = 0; flags < 8; flags++) {
        for (unsigned v = 0; v < 65536; v++) {
            unsigned rhs[] = {v >> 8, 0, 1, 0x7fff, 0x8000, 0xffff, v * 421u + 19u};
            for (unsigned j = 0; j < sizeof rhs / sizeof rhs[0]; j++) {
                CpuState initial = {
                    .A = v, .X = rhs[j], .P = (v >> 6), ._flag_C = flags & 1,
                    ._flag_D = (flags >> 1) & 1, .m_flag = (flags >> 2) & 1
                };
` + tests.String() + `
            }
        }
    }
    return 0;
}
`
	dir := t.TempDir()
	for name, text := range map[string]string{"compact_v2.c": support, "compact_v2.h": header, "main.c": main} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, thread := range []string{"0", "1"} {
		binary := filepath.Join(dir, "alu")
		if output, err := exec.Command(cc, "-std=gnu11", "-O2", "-DSNESRECOMP_COMPACT_THREADED_RUN="+thread, "-I", "../../runtime/include", filepath.Join(dir, "main.c"), filepath.Join(dir, "compact_v2.c"), "-o", binary).CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, output)
		}
		if err := exec.Command(binary).Run(); err != nil {
			t.Fatal(err)
		}
	}
}
