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

func TestCompactNZIR(t *testing.T) {
	v, w := ir.Value{ID: 1}, ir.Value{ID: 2}
	write := ir.WriteReg{Reg: ir.A, Src: v}
	flags := ir.SetNZ{Src: v, Width: 1}
	for _, ops := range [][]ir.Op{
		{write}, {write, ir.SetNZ{Src: w, Width: 1}},
		{write, ir.Nop{}, flags},
		{ir.WriteReg{Reg: ir.X, Src: v}, flags},
		{ir.WriteReg{Reg: ir.A, Src: v, Width: 1}, flags},
		{ir.WriteReg{Reg: ir.A, Src: v, Width: 2}, flags},
		{ir.SetNZ{Width: 4, Src: v}},
	} {
		if call, n := compactNZ(ops); n != 0 || call != "" {
			t.Fatalf("unexpected fusion %q for %#v", call, ops)
		}
	}
	ops := []ir.Op{ir.ConstI{Out: v, Width: 1, Value: 12}, write, flags}
	a, b := NewCompactCatalog(), NewCompactCatalog()
	b.ShareNZ = true
	plain, ok1 := a.BuildCompactRunOp(ops)
	shared, ok2 := b.BuildCompactRunOp(ops)
	if !ok1 || !ok2 || plain.key != shared.key || strings.Contains(plain.body, "sr_compact_a_nz") || !strings.Contains(shared.body, "sr_compact_a_nz8(cpu, _value0)") {
		t.Fatalf("packed shape changed: %#v %#v", plain, shared)
	}
	if a.CompactRun([]CompactRunOp{plain}, nil) != b.CompactRun([]CompactRunOp{shared}, nil) {
		t.Fatal("packed run identity changed")
	}
	ctx := &Context{Compact: a}
	x, ok1 := ctx.CompactInstruction(ops)
	ctx.Compact = b
	y, ok2 := ctx.CompactInstruction(ops)
	if !ok1 || !ok2 || x != y {
		t.Fatalf("native helper key changed: %s %s", x, y)
	}
	_, support := b.Sources(nil)
	if strings.Count(support, "sr_compact_a_nz8(cpu, _value0)") != 2 {
		t.Fatal("expected shared helper in both native and packed code")
	}
}

func TestCompactNZNativeEquivalence(t *testing.T) {
	cc, err := exec.LookPath("cc")
	if err != nil {
		t.Skip("C compiler unavailable")
	}
	catalog := NewCompactCatalog()
	catalog.ShareNZ = true
	var cases strings.Builder
	v := ir.Value{ID: 1}
	for _, width := range []int{1, 2} {
		for _, write := range []int{-1, 0, 1, 2} {
			ops := []ir.Op{ir.ReadReg{Reg: ir.X, Out: v}}
			if write >= 0 {
				ops = append(ops, ir.WriteReg{Src: v, Reg: ir.A, Width: write})
			}
			ops = append(ops, ir.SetNZ{Src: v, Width: width})
			op, ok := catalog.BuildCompactRunOp(ops)
			if !ok {
				t.Fatal("expected packable operation")
			}
			call := catalog.CompactRun([]CompactRunOp{op}, nil)
			native, ok := (&Context{Compact: catalog}).CompactInstruction(ops)
			if !ok {
				t.Fatal("missing native operation")
			}
			for _, line := range []string{call, native} {
				cases.WriteString("{ CpuState expected=initial, actual=initial; CpuState *cpu=&expected;\n")
				for _, operation := range ops {
					lines, err := EmitOperation(&Context{}, operation)
					if err != nil {
						t.Fatal(err)
					}
					cases.WriteString(strings.Join(lines, "\n") + "\n")
				}
				cases.WriteString("cpu=&actual; " + line + "\n")
				fmt.Fprintf(&cases, "if (cpu->A!=expected.A || cpu->P!=expected.P || cpu->_flag_N!=expected._flag_N || cpu->_flag_Z!=expected._flag_Z || cpu->_flag_C!=expected._flag_C || cpu->_flag_V!=expected._flag_V) return %d; }\n", width*10+write+1)
			}
		}
	}
	header, support := catalog.Sources(nil)
	source := "#include \"compact_v2.h\"\nint main(void){ for(unsigned m=0;m<4;m++) for(unsigned v=0;v<65536;v++){ CpuState initial = {.X=v,.A=0xa53c,.P=(v>>5),.m_flag=m>>1,.x_flag=m&1,._flag_C=v&1,._flag_V=(v>>1)&1};\n" + cases.String() + "}return 0;}\n"
	dir := t.TempDir()
	for name, text := range map[string]string{"main.c": source, "compact_v2.c": support, "compact_v2.h": header} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	binary := filepath.Join(dir, "nz")
	for _, thread := range []string{"0", "1"} {
		if output, err := exec.Command(cc, "-std=gnu11", "-O2", "-DSNESRECOMP_COMPACT_THREADED_RUN="+thread, "-I", "../../runtime/include", filepath.Join(dir, "main.c"), filepath.Join(dir, "compact_v2.c"), "-o", binary).CombinedOutput(); err != nil {
			t.Fatalf("compile: %v %s", err, output)
		}
		if err := exec.Command(binary).Run(); err != nil {
			t.Fatal(err)
		}
	}
}
