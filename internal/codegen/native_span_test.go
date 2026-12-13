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

func TestNativeSpanPrefix(t *testing.T) {
	table := spanTable{prefixes: map[ir.SpanSite]int{{Run: 1, Start: 2}: 255}, bodies: make([]string, 256)}
	if b := table.prefix(nil, 1, 2); string(b) != "\x01\xff" {
		t.Fatalf("small index %x", b)
	}
	table.bodies = append(table.bodies, "")
	table.prefixes[ir.SpanSite{Run: 1, Start: 2}] = 256
	if b := table.prefix(nil, 1, 2); string(b) != "\x01\x00\x01" {
		t.Fatalf("large index %x", b)
	}
	if len(table.prefix(nil, 2, 1)) != 0 {
		t.Fatal("prefixed unrelated site")
	}
}

func TestNativeSpanExecution(t *testing.T) {
	t.Run("original", func(t *testing.T) { checkNativeSpanExecution(t, false) })
	t.Run("boundaries", func(t *testing.T) { checkNativeSpanExecution(t, true) })
}

func checkNativeSpanExecution(t *testing.T, trim bool) {
	if testing.Short() {
		t.Skip("native C contract")
	}
	cc, err := exec.LookPath("cc")
	if err != nil {
		t.Skip("C compiler unavailable")
	}
	fixture, err := os.ReadFile("testdata/native_span.c")
	if err != nil {
		t.Fatal(err)
	}
	for trial := range 4 {
		c := NewCompactCatalog()
		c.Semantic.Boundaries = trim
		c.NativeSpans = 1
		c.PackedRunPairs = trial == 2
		if trial != 0 {
			c.PackedFastCount = 6
			c.PackedSecondaryCalls = true
			c.PackedSecondarySplit = 4
			c.LayoutPackedRecords = true
			c.LayoutPackedHandlers = true
			for i := range 255 {
				entry := CompactRunOp{key: fmt.Sprintf("filler-%03d", i), body: "(void)cpu;"}
				c.CompactRun([]CompactRunOp{entry, entry, entry}, nil)
			}
		}
		a, b, r := ir.Value{ID: 3}, ir.Value{ID: 7}, ir.Value{ID: 4}
		x := ir.X
		var names []string
		for _, base := range []uint32{1, 5} {
			dp := ir.SegRef{Kind: ir.Direct, Offset: base, Index: &x}
			steps := [][]ir.Op{
				{ir.IncReg{Reg: ir.X, Delta: 1}},
				{ir.SetFlag{Flag: ir.C, Value: 1}},
				{ir.Read{Seg: dp, Out: a, Width: 2}, ir.WriteReg{Reg: ir.A, Src: a}, ir.SetNZ{Src: a, Width: 2}},
				{ir.ReadReg{Reg: ir.A, Out: a}, ir.ConstI{Value: 0x7213 + base, Width: 2, Out: b}, ir.Alu{LHS: a, RHS: b, Kind: ir.Add, Width: 2, Out: &r}, ir.WriteReg{Reg: ir.A, Src: r}},
				{ir.ShiftRun{Kind: ir.LSR, Count: 3, Width: 2}},
				{ir.ReadReg{Reg: ir.A, Out: a}, ir.Write{Seg: dp, Src: a, Width: 2}},
				{ir.IncMem{Seg: dp, Width: 2, Delta: 1}},
				{ir.Read{Seg: ir.SegRef{Kind: ir.AbsoluteBank, Offset: 0x207 + base}, Width: 2, Out: a}, ir.WriteReg{Reg: ir.Y, Src: a}},
			}
			if trial == 3 {
				// Fill the complete 24-record budget. Include a three-byte
				// packed WRAM offset and overlapping byte and word accesses.
				for k := range 4 {
					seg := ir.SegRef{Kind: ir.WorkRAM, Offset: 0x10200 + base + uint32(k)}
					w := k%2 + 1
					steps = append(steps,
						[]ir.Op{ir.ReadReg{Reg: ir.A, Out: a}, ir.Write{Seg: seg, Width: w, Src: a}},
						[]ir.Op{ir.Read{Seg: seg, Width: 2, Out: a}, ir.WriteReg{Reg: ir.A, Src: a, Width: w}},
						[]ir.Op{ir.ReadReg{Reg: ir.A, Out: a}, ir.ConstI{Width: 1, Out: b, Value: base}, ir.Alu{Kind: ir.Sub, LHS: a, RHS: b, Out: &r, Width: w}, ir.WriteReg{Reg: ir.A, Src: r, Width: w}},
						[]ir.Op{ir.Transfer{Source: ir.A, Destination: ir.Y}})
				}
			}
			var ops []CompactRunOp
			for _, step := range steps {
				op, ok := c.BuildCompactRunOp(step)
				if !ok {
					t.Fatalf("unpacked %v", step)
				}
				ops = append(ops, op)
			}
			// Verify the cursor resumes after the span at an ineligible operation.
			ops = append(ops, CompactRunOp{key: "last", body: "cpu->P ^= 1u;"})
			if c.PackedRunPairs {
				// Repeated guest sites cross the pair selection threshold.
				for k := range uint32(16) {
					pc := base*256 + k
					c.CompactRun(ops, &pc)
				}
			}
			call := c.CompactRun(ops, nil)
			names = append(names, strings.TrimSuffix(strings.TrimPrefix(call, "sr_compact_run(cpu, "), ");"))
		}
		var h, code strings.Builder
		c.writeCompactRuns(&h, &code, nil)
		sites := 2
		if c.PackedRunPairs {
			sites = 34
		}
		if !strings.Contains(h.String(), fmt.Sprintf("SNESRECOMP_COMPACT_SPAN_SITES %d\n", sites)) {
			t.Fatal("missed typed spans")
		}
		_, tail, ok := strings.Cut(code.String(), "/* native span ")
		prefix, _, closed := strings.Cut(tail, " */")
		length := len(strings.Fields(prefix))
		if !ok || !closed || trial == 3 && length != 24 || trial == 2 && length >= 8 {
			t.Fatalf("trial %d emitted unexpected length %d", trial, length)
		}
		dir := t.TempDir()
		support := strings.Replace(code.String(), "                code += ", "                ++hits; code += ", 1)
		inc := h.String() + support + "\nstatic const uint8 *samples[] = {" + strings.Join(names, ",") + "};\n"
		for name, data := range map[string]string{"test.c": string(fixture), "runs.inc": inc} {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0600); err != nil {
				t.Fatal(err)
			}
		}
		for _, bus := range []string{"0", "2"} {
			exe := filepath.Join(dir, "test")
			args := []string{"-std=c11", "-O1", "-I../../runtime/include", "-DSNESRECOMP_COMPACT_SHIPPING=1", "-DSNESRECOMP_FAST_BUS=" + bus, "-DSNESRECOMP_TRACE=0", "-DSNESRECOMP_TRACE_RECORDER=0", "-DSNESRECOMP_COUNT_WATCHDOG_HEADERS=0", fmt.Sprintf("-DSNESRECOMP_COMPACT_THREADED_RUN=%d", trial%2), filepath.Join(dir, "test.c"), "-o", exe}
			if out, err := exec.CommandContext(t.Context(), cc, args...).CombinedOutput(); err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			if out, err := exec.CommandContext(t.Context(), exe).CombinedOutput(); err != nil {
				t.Fatalf("threaded=%d bus=%s %v\n%s", trial, bus, err, out)
			}
		}
	}
}
