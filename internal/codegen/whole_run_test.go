package codegen

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

func wholeFixture(t *testing.T, c *CompactCatalog, addr uint32, pc *uint32) string {
	t.Helper()
	a, b, r := ir.Value{ID: 1}, ir.Value{ID: 2}, ir.Value{ID: 3}
	var run []CompactRunOp
	for _, ops := range [][]ir.Op{
		{ir.Read{Seg: ir.SegRef{Kind: ir.AbsoluteBank, Offset: addr}, Width: 2, Out: a}, ir.WriteReg{Reg: ir.A, Src: a}, ir.SetNZ{Src: a, Width: 2}},
		{ir.ReadReg{Reg: ir.A, Out: a}, ir.ConstI{Value: addr, Width: 2, Out: b}, ir.Alu{Kind: ir.Add, Width: 2, Out: &r, LHS: a, RHS: b}, ir.WriteReg{Reg: ir.A, Src: r}},
		{ir.ReadReg{Reg: ir.A, Out: a}, ir.Write{Seg: ir.SegRef{Kind: ir.AbsoluteBank, Offset: addr + 2}, Width: 2, Src: a}},
	} {
		op, ok := c.BuildCompactRunOp(ops)
		if !ok {
			t.Fatal("missing fixture record")
		}
		run = append(run, op)
	}
	return c.CompactRun(run, pc)
}

func TestWholeRunOwner(t *testing.T) {
	c := NewCompactCatalog()
	c.WholeRuns = 5
	pc := uint32(0x812345)
	a, b := wholeFixture(t, c, 5, &pc), wholeFixture(t, c, 7, nil)
	name := strings.Split(a, ", ")[1]
	for _, extra := range []string{"alias = " + name + ";", strings.Replace(a, "0x812345u", "pc + 1", 1)} {
		src := a + "\n" + a + "\n" + extra + "\n" + b + "\n" + b
		files := map[string]string{"unit": src}
		header, _ := c.SourcesWithRunSites(nil, nil, files)
		if !strings.Contains(header, "WHOLE_SITES 2\n") || strings.Count(files["unit"], a) != 2 || !strings.Contains(files["unit"], extra) || !strings.Contains(header, "#define "+name+" ") {
			t.Fatal("escaped sequence must stay packed", files["unit"])
		}
	}
}

func TestWholeRunExecution(t *testing.T) {
	t.Run("original", func(t *testing.T) { checkWholeRunExecution(t, false) })
	t.Run("boundaries", func(t *testing.T) { checkWholeRunExecution(t, true) })
}

func checkWholeRunExecution(t *testing.T, trim bool) {
	if testing.Short() {
		t.Skip("C differential execution")
	}
	cc, err := exec.LookPath("cc")
	if err != nil {
		t.Skip("C compiler unavailable")
	}
	src, err := os.ReadFile("testdata/whole_run.c")
	if err != nil {
		t.Fatal(err)
	}
	for _, paired := range []bool{false, true} {
		c := NewCompactCatalog()
		c.Semantic.Boundaries = trim
		c.WholeRuns = 1
		c.PackedRunPairs = paired
		c.ShareNZ = paired
		c.SharePackedALU = paired
		c.PackedFastCount = 1
		c.PackedSecondaryCalls = true
		c.LayoutPackedRecords = true
		c.LayoutPackedHandlers = true
		var calls []string
		for i := range uint32(17) {
			pc := 0x100000 + i
			call := wholeFixture(t, c, 0x2100+i, &pc)
			if i == 0 {
				call = strings.Replace(call, "0x100000u", "pc", 1)
			}
			calls = append(calls, call)
		}
		calls = append(calls, wholeFixture(t, c, 0x21fe, nil))
		files := map[string]string{"calls.inc": strings.Join(calls, "\n")}
		// One anonymous sequence that escapes to another user stays packed.
		alias := strings.TrimSuffix(strings.TrimPrefix(calls[17], "sr_compact_run(cpu, "), ");")
		files["other"] = "const uint8 *escaped = " + alias + ";"
		dir := t.TempDir()
		run := func(h, body, calls string) []byte {
			t.Helper()
			for file, data := range map[string]string{"compact_v2.h": h, "compact_v2.c": body, "calls.inc": calls, "test.c": string(src)} {
				if err := os.WriteFile(filepath.Join(dir, file), []byte(data), 0600); err != nil {
					t.Fatal(err)
				}
			}
			path := filepath.Join(dir, "test")
			args := []string{"-I../../runtime/include", "-std=c11", "-O2", "-DSNESRECOMP_COMPACT_SHIPPING=1", fmt.Sprintf("-DSNESRECOMP_COMPACT_THREADED_RUN=%d", c.PackedFastCount), "-o", path, filepath.Join(dir, "test.c")}
			if out, err := exec.CommandContext(t.Context(), cc, args...).CombinedOutput(); err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			out, err := exec.CommandContext(t.Context(), path).CombinedOutput()
			if err != nil {
				t.Fatalf("fixture %v\n%s", err, out)
			}
			return out
		}
		h, body := c.Sources(nil)
		want := run(h, body, files["calls.inc"])
		h, body = c.SourcesWithRunSites(nil, nil, files)
		if !strings.Contains(h, "WHOLE_SITES 17\n") || !strings.Contains(files["calls.inc"], "sr_compact_run_enter_block(cpu, pc);") || !strings.Contains(h, "sr_compact_whole_0(CpuState *cpu, uint32 arg0, uint32 arg1);") {
			t.Fatal("unexpected direct ABI", files["calls.inc"])
		}
		if got := run(h, body, files["calls.inc"]); !bytes.Equal(got, want) {
			t.Fatal("CPU, bus or observer sequence diverged")
		}
	}
}

func TestWholeRunResidualSpans(t *testing.T) {
	c := NewCompactCatalog()
	c.WholeRuns = 1
	c.NativeSpans = 1
	high := wholeFixture(t, c, 7, nil)
	files := map[string]string{"banks": strings.Repeat(high+"\n", 4)}
	// A different, less reused sequence stays packed. Its repeated records
	// can still be combined by the in-stream span pass.
	for i := range uint32(2) {
		pc := 0x108000 + i
		inc, ok := c.BuildCompactRunOp([]ir.Op{ir.IncReg{Reg: ir.X, Delta: 1}})
		if !ok {
			t.Fatal("missing increment")
		}
		files["banks"] += c.CompactRun([]CompactRunOp{inc, inc, inc, inc}, &pc) + "\n"
	}
	h, _ := c.SourcesWithRunSites(nil, nil, files)
	for _, text := range []string{"WHOLE_SITES 4\n", "SPAN_SITES 2\n", "NATIVE_SPANS 1\n"} {
		if !strings.Contains(h, text) {
			t.Fatal(h)
		}
	}
	if strings.Count(files["banks"], "sr_compact_whole_") != 4 || strings.Count(files["banks"], "sr_compact_run_block(") != 2 {
		t.Fatal(files["banks"])
	}
}

func TestWholeRunInternOrder(t *testing.T) {
	// One sequence has two owners with different incoming M widths. Both
	// generate the same PLX. Which one interns it last must not influence
	// whether the second sequence joins its group.
	generate := func(m0, m1 uint8) string {
		c := NewCompactCatalog()
		c.WholeRuns = 1
		emit := func(pc uint32, m uint8) string {
			x := uint8(0)
			a, ok := c.BuildCompactRunOp([]ir.Op{ir.PullReg{Reg: ir.X, StaticX: &x, StaticM: &m}})
			if !ok {
				t.Fatal("missing pull")
			}
			b, ok := c.BuildCompactRunOp([]ir.Op{ir.IncReg{Reg: ir.X, Delta: 2}})
			if !ok {
				t.Fatal("missing increment")
			}
			return c.CompactRun([]CompactRunOp{a, b}, &pc)
		}
		a := emit(0x810000, m0)
		b := emit(0x810100, 0)
		if emit(0x810000, m1) != a {
			t.Fatal("different packed sequences for the same operation")
		}
		files := map[string]string{"bank": a + "\n" + b}
		h, body := c.SourcesWithRunSites(nil, nil, files)
		if !strings.Contains(h, "WHOLE_SITES 2\n") {
			t.Fatal("lost a call site", files["bank"])
		}
		return h + body + files["bank"]
	}
	if generate(1, 0) != generate(0, 1) {
		t.Fatal("last writer affected helper selection")
	}
}
