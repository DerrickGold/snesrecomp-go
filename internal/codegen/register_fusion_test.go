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

// Check the emitted C in addition to the IR rule. Iterate every argument
// value and all live M/X combinations, including a mismatched decoded width.
func TestRegisterFusionNativeEquivalence(t *testing.T) {
	cc, err := exec.LookPath("cc")
	if err != nil {
		t.Skip("native IR conformance requires a C compiler")
	}
	catalog := NewCompactCatalog()
	var source strings.Builder
	source.WriteString("#include <snesrecomp/game/cpu.h>\n#include \"compact_v2.h\"\n")
	var cases []string
	emit := func(testCase, index int, sequence [][]ir.Op) {
		t.Helper()
		fmt.Fprintf(&source, "static void step_%d_%d(CpuState *cpu) {\n", testCase, index)
		for _, step := range sequence {
			source.WriteString("{\n")
			for _, op := range step {
				lines, err := EmitOperation(&Context{}, op)
				if err != nil {
					t.Fatal(err)
				}
				source.WriteString(strings.Join(lines, "\n") + "\n")
			}
			source.WriteString("}\n")
		}
		source.WriteString("}\n")
	}
	addCase := func(instructions [][]ir.Op) {
		t.Helper()
		steps := ir.TuneBlock(instructions)
		if len(steps) != 1 || len(steps[0].Ops) != 1 {
			t.Fatalf("expected one composed register operation, got %v", steps)
		}
		fused := steps[0].Ops[0]
		if len(instructions) <= ir.MaxRegisterFusion {
			if legacy, ok := ir.FuseRegisterRun(instructions); !ok || legacy != fused {
				t.Fatalf("disagreement with native-only fusion: %v, %v", legacy, fused)
			}
		}
		testCase := len(cases)
		emit(testCase, 0, instructions)
		emit(testCase, 1, [][]ir.Op{{fused}})
		cases = append(cases, fmt.Sprintf("{step_%d_0,step_%d_1}", testCase, testCase))
		for route, emit := range []func() ([]string, error){
			func() ([]string, error) { return DecisionInstruction([]ir.Op{fused}, 0, 0, "reject") },
			func() ([]string, error) { return WRAMInstruction([]ir.Op{fused}, 0, 0) },
		} {
			lines, err := emit()
			if err != nil {
				t.Fatal(err)
			}
			fmt.Fprintf(&source, "static void step_%d_scalar%d(CpuState *cpu) { %s }\n", testCase, route, strings.Join(lines, "\n"))
			cases = append(cases, fmt.Sprintf("{step_%d_0,step_%d_scalar%d}", testCase, testCase, route))
		}
		packed, ok := BuildCompactRunOp([]ir.Op{fused})
		if !ok {
			t.Fatal("fused IR cannot be represented by a packed handler")
		}
		call := catalog.CompactRun([]CompactRunOp{packed}, nil)
		fmt.Fprintf(&source, "static void step_%d_packed(CpuState *cpu) { %s }\n", testCase, call)
		cases = append(cases, fmt.Sprintf("{step_%d_0,step_%d_packed}", testCase, testCase))
	}
	for count := 2; count <= 8; count++ {
		for _, reg := range []ir.Reg{ir.A, ir.X, ir.Y} {
			for minus := 0; minus <= count; minus++ {
				var steps [][]ir.Op
				for i := 0; i < count; i++ {
					delta := 1
					if i < minus {
						delta = -1
					}
					steps = append(steps, []ir.Op{ir.IncReg{Reg: reg, Delta: delta}})
				}
				addCase(steps)
			}
		}
		for _, kind := range []ir.ShiftKind{ir.ASL, ir.LSR} {
			for width := 1; width <= 2; width++ {
				for writeWidth := 0; writeWidth <= 2; writeWidth++ {
					var steps [][]ir.Op
					for i := 0; i < count; i++ {
						before, shifted := ir.Value{ID: 2*i + 1}, ir.Value{ID: 2*i + 2}
						steps = append(steps, []ir.Op{
							ir.ReadReg{Reg: ir.A, Out: before},
							ir.Shift{Kind: kind, Width: width, Src: before, Out: shifted},
							ir.WriteReg{Reg: ir.A, Width: writeWidth, Src: shifted},
						})
					}
					addCase(steps)
				}
			}
		}
	}
	// Compare mixed, already tuned input as both a packed sequence and a
	// selected native region. Two shifts in one template need distinct C
	// scopes. A transfer commits N/Z to P, a shift only updates the mirrors.
	catalog.NativeRegions = 4
	for _, reg := range []ir.Reg{ir.A, ir.Y} {
		for _, target := range []ir.Reg{ir.X, ir.A} {
			v, w := ir.Value{ID: 1}, ir.Value{ID: 2}
			raw := [][]ir.Op{
				{ir.ConstI{Value: 0x91bd, Width: 2, Out: v}, ir.WriteReg{Reg: reg, Src: v, Width: 2}, ir.SetNZ{Src: v, Width: 2}},
				{ir.IncReg{Reg: ir.X, Delta: 4}}, {ir.IncReg{Reg: ir.X, Delta: 1}},
				{ir.ShiftRun{Kind: ir.ASL, Width: 2, Count: 5}},
				{ir.ShiftRun{Kind: ir.LSR, Width: 1, Count: 3}},
				{ir.ReadReg{Reg: reg, Out: w}, ir.WriteReg{Reg: reg, Src: w, Width: 2}, ir.SetNZ{Src: w, Width: 1}},
				{ir.Transfer{Source: ir.Y, Destination: target}},
				{ir.IncReg{Reg: ir.Y, Delta: 0}},
			}
			testCase := len(cases)
			emit(testCase, 0, raw)
			steps := ir.TuneBlock(raw)
			var ops []ir.Op
			var run []CompactRunOp
			for _, step := range steps {
				packed, ok := BuildCompactRunOp(step.Ops)
				if !ok {
					t.Fatalf("cannot pack: %+v", step)
				}
				ops = append(ops, step.Ops...)
				run = append(run, packed)
			}
			template, ok := ir.BindTemplate(ops)
			if !ok {
				t.Fatal("cannot bind region")
			}
			ctx := Context{Compact: catalog, ComposeCompactIR: true}
			for site := uint32(1); site <= 4; site++ {
				ctx.CurrentSite = site
				ctx.CompactRegion(template, len(steps))
			}
			catalog.SetMacroSelection(catalog.RepeatedMacros())
			region, ok := ctx.CompactRegion(template, len(steps))
			if !ok {
				t.Fatal("region not selected")
			}
			for k, call := range []string{region, catalog.CompactRun(run, nil)} {
				fmt.Fprintf(&source, "static void step_%d_mixed%d(CpuState *cpu) { %s }\n", testCase, k, call)
				cases = append(cases, fmt.Sprintf("{step_%d_0,step_%d_mixed%d}", testCase, testCase, k))
			}
		}
	}
	fmt.Fprintf(&source, "static void (*const cases[][2])(CpuState *) = {%s};\n", strings.Join(cases, ","))
	source.WriteString(`
#include <stdio.h>
int main(void) {
    for (unsigned site = 0; site < sizeof cases / sizeof cases[0]; site++) {
        for (unsigned mode = 0; mode < 4; mode++) {
            for (unsigned value = 0; value <= 0xffffu; value++) {
                CpuState original = { .A = value, .X = value ^ 0x1234, .Y = ~value,
                     .m_flag = mode >> 1, .x_flag = mode & 1,
                     .P = value >> 5, ._flag_C = value & 1, ._flag_V = (value >> 1) & 1 };
                CpuState fused = original;
                cases[site][0](&original);
                cases[site][1](&fused);
                if (original.A != fused.A || original.X != fused.X || original.Y != fused.Y ||
                    original.P != fused.P || original._flag_C != fused._flag_C ||
                    original._flag_V != fused._flag_V || original._flag_N != fused._flag_N ||
                    original._flag_Z != fused._flag_Z || original.m_flag != fused.m_flag ||
                    original.x_flag != fused.x_flag) {
                    fprintf(stderr, "case %u mode %u value %04x\n", site, mode, value);
                    return 1;
                }
            }
        }
    }
    return 0;
}
`)
	work := t.TempDir()
	input, binary := filepath.Join(work, "test.c"), filepath.Join(work, "test")
	header, support := catalog.Sources(nil)
	for name, contents := range map[string]string{"compact_v2.h": header, "compact_v2.c": support} {
		if err := os.WriteFile(filepath.Join(work, name), []byte(contents), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(input, []byte(source.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, threaded := range []string{"0", "1"} {
		args := []string{"-O2", "-std=gnu11", "-DSNESRECOMP_COMPACT_THREADED_RUN=" + threaded,
			"-I", "../../runtime/include", input, filepath.Join(work, "compact_v2.c"), "-o", binary}
		if output, err := exec.Command(cc, args...).CombinedOutput(); err != nil {
			t.Fatalf("compile fusion fixture (threaded=%s): %v\n%s", threaded, err, output)
		}
		if output, err := exec.Command(binary).CombinedOutput(); err != nil {
			t.Fatalf("fusion mismatch (threaded=%s): %v\n%s", threaded, err, output)
		}
	}
}
