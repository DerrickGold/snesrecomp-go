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

// Exercise both sides of callbacks, stale packed P, aliased WRAM, arithmetic
// handoffs and a mode change in one function. Both helpers execute the same
// input and see identical independent register files and memory.
func TestWholeRunLocalsExecution(t *testing.T) {
	checkWholeRunLocals(t, false)
}

func TestProofWholeRunLocals(t *testing.T) {
	checkWholeRunLocals(t, true)
}

func checkWholeRunLocals(t *testing.T, proofs bool) {
	if testing.Short() {
		t.Skip("C differential execution")
	}
	cc, err := exec.LookPath("cc")
	if err != nil {
		t.Skip("no C compiler")
	}
	fixture, err := os.ReadFile("testdata/whole_locals.c")
	if err != nil {
		t.Fatal(err)
	}
	for _, shared := range []bool{false, true} {
		cat := NewCompactCatalog()
		cat.Semantic.Proofs = proofs
		cat.SharePackedALU = shared
		cat.ShareNZ = shared
		cat.PackedRunPairs = shared
		cat.WholeRuns = 2
		v, b, r := ir.Value{ID: 1}, ir.Value{ID: 2}, ir.Value{ID: 3}
		x := ir.X
		ram := ir.SegRef{Kind: ir.WorkRAM, Offset: 0xffff, Index: &x}
		bus := ir.SegRef{Kind: ir.Direct, Offset: 0x33}
		for _, width := range []int{1, 2} {
			ins := [][]ir.Op{
				{ir.Read{Seg: bus, Width: width, Out: v}, ir.WriteReg{Reg: ir.A, Src: v}, ir.SetNZ{Src: v, Width: width}},
				{ir.IncReg{Reg: ir.X, Delta: -2}},
				{ir.ReadReg{Reg: ir.A, Out: v}, ir.Write{Seg: ram, Width: 2, Src: v}},
				{ir.Read{Seg: ram, Width: width, Out: v}, ir.WriteReg{Reg: ir.Y, Src: v, Width: width}, ir.SetNZ{Src: v, Width: width}},
				{ir.SetFlag{Flag: ir.C, Value: 1}},
				{ir.ReadReg{Reg: ir.Y, Out: v}, ir.ReadReg{Reg: ir.A, Out: b}, ir.Alu{Kind: ir.Add, LHS: v, RHS: b, Width: width, Out: &r}, ir.WriteReg{Reg: ir.A, Src: r}},
				{ir.ReadReg{Reg: ir.A, Out: v}, ir.Shift{Kind: ir.ROR, Width: width, Src: v, Out: r}, ir.WriteReg{Reg: ir.A, Src: r, Width: width}},
				{ir.ReadReg{Reg: ir.A, Out: v}, ir.ConstI{Value: 0x59, Width: width, Out: b}, ir.Alu{Kind: ir.Sub, LHS: v, RHS: b, Width: width, Out: &r}, ir.WriteReg{Reg: ir.A, Src: r}},
				{ir.Transfer{Source: ir.A, Destination: ir.X}},
				{ir.ReadReg{Reg: ir.X, Out: v}, ir.Write{Seg: bus, Width: width, Src: v}},
				{ir.IncReg{Reg: ir.A, Delta: 1}},
				{ir.ReadReg{Reg: ir.A, Out: v}, ir.BitTest{Operand: v, Width: width}},
				{ir.SepFlags{Mask: 0x30}},
				{ir.ShiftRun{Kind: ir.LSR, Width: width, Count: 3}},
				{ir.Transfer{Source: ir.A, Destination: ir.Y}},
			}
			if proofs {
				// Read hooks mutate the index used by the following write. The
				// updated flags must still win over the write hook's changes.
				ins[9] = []ir.Op{ir.IncMem{Seg: ir.SegRef{Kind: ir.Direct, Index: &x, Offset: 0x33}, Width: width, Delta: 2*width - 3}}
			}
			var ops []CompactRunOp
			for _, step := range ins {
				op, ok := cat.BuildCompactRunOp(step)
				if !ok {
					t.Fatalf("not packable %v", step)
				}
				ops = append(ops, op)
			}
			// Use stable block IDs to force a single shared body per width.
			for i := range uint32(18) {
				pc := uint32(width)*0x10000 + i
				cat.CompactRun(ops, &pc)
			}
		}
		var sites strings.Builder
		for name := range cat.runs {
			fmt.Fprintf(&sites, "sr_compact_run_block(cpu, %s, 0x100000u);\n", name)
		}
		emit := func(locals bool) (string, string) {
			cat.WholeRunLocals = locals
			return cat.SourcesWithRunSites(nil, nil, map[string]string{"bank": sites.String()})
		}
		_, base := emit(false)
		h, updated := emit(true)
		if !strings.Contains(h, "WHOLE_RUNS 2\n") || strings.Count(updated, "} local;") != 2 ||
			!strings.Contains(updated, "local.A = cpu->A;") || !strings.Contains(updated, "cpu->P = local.P;") ||
			strings.Contains(base, "} local;") {
			t.Fatal("expected two local helpers")
		}
		if proofs && !strings.Contains(updated, "local._flag_Z = ((_im) == 0)") {
			t.Fatal("missing post-store RMW flags")
		}
		// The first declaration begins the region containing only the two
		// direct helpers. The support routines remain single definitions.
		start := strings.Index(base, "NOINLINE void sr_compact_whole_")
		if start < 0 || strings.Contains(h, "sr_compact_run_data") {
			t.Fatal("unexpected data or missing direct bodies")
		}
		old := strings.ReplaceAll(base[start:], "sr_compact_whole_", "old_")
		helpers := "#include \"compact_v2.c\"\n" + old + `
ADAPTER(0, cpu)
ADAPTER(1, cpu)
static const struct Sample samples[] = {{run0,{0}}, {run1,{0}}};
`
		dir := t.TempDir()
		for name, content := range map[string]string{"compact_v2.h": h, "compact_v2.c": updated, "helpers.inc": helpers, "test.c": string(fixture)} {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0600); err != nil {
				t.Fatal(err)
			}
		}
		path := filepath.Join(dir, "test")
		args := []string{"-std=c11", "-O2", "-Werror=uninitialized", "-I../../runtime/include", "-DSNESRECOMP_COMPACT_SHIPPING=1", "-DSNESRECOMP_FAST_BUS=0", "-DSEEDS=512", filepath.Join(dir, "test.c"), "-o", path}
		if out, err := exec.CommandContext(t.Context(), cc, args...).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		if out, err := exec.CommandContext(t.Context(), path).CombinedOutput(); err != nil {
			t.Fatalf("sharing %v: %v %s", shared, err, out)
		}
	}
}
