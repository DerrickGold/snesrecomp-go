package regen

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/ir/regionfx"
)

func TestEffectReport(t *testing.T) {
	// The main loop calls Worker -> Store before decrementing X. The
	// separate transfer loop uses no guest stack. Both handlers are RTIs.
	program := map[uint32][]byte{
		0x8000: {0xa2, 8, 0x20, 0, 0x81, 0xca, 0xd0, 0xfa, 0x60},
		0x8100: {0x20, 0, 0x82, 0x60},
		0x8200: {0x8f, 0x34, 0x92, 0x7e, 0x60},
		0x8300: {0xaf, 0x80, 0x83, 0x7e, 0x8f, 0x30, 0x43, 0x7f, 0xca, 0xd0, 0xf5, 0x60},
		0x8400: {0xca, 0xd0, 0xfd, 0x60},
		0xffee: {0xe0, 0xff}, 0xffe0: {0x40},
	}
	cfg := "auto_vectors\nfunc Worker 8100 entry_mx:1,1\nfunc Store 8200 entry_mx:1,1\nfunc Transfer 8300 entry_mx:1,1\nfunc Delay 8400 entry_mx:1,1\n"
	for _, compact := range []bool{false, true} {
		o := promotedOptions(t, program, cfg)
		o.PromotedReport = ""
		o.CompactCode = compact
		base, err := Run(o)
		if err != nil {
			t.Fatal(err)
		}
		original := outputOf(t, o)
		o.EffectReport = filepath.Join(t.TempDir(), "effects.json")
		run := func() []byte {
			t.Helper()
			if _, err := Run(o); err != nil {
				t.Fatal(err)
			}
			if outputOf(t, o) != original {
				t.Fatal("report changed generated code")
			}
			data, err := os.ReadFile(o.EffectReport)
			if err != nil {
				t.Fatal(err)
			}
			return data
		}
		data := run()
		o.Jobs = 1
		if !bytes.Equal(data, run()) {
			t.Fatal("report changed with worker count")
		}
		var report regionfx.Report
		if err := json.Unmarshal(data, &report); err != nil {
			t.Fatal(err)
		}
		if report.Source != base.SemanticSourceSHA256 || report.Version != 1 || !report.Interrupts.StackRead || !report.Interrupts.StackWrite || len(report.Interrupts.Unknown) != 0 {
			t.Fatalf("incomplete vectors: %+v %+v", report.InterruptEntries, report.Interrupts)
		}
		at := func(pc uint32) regionfx.Routine {
			t.Helper()
			for _, r := range report.Routines {
				if r.PC == pc && r.M == 1 && r.X == 1 {
					return r
				}
			}
			t.Fatalf("missing %x", pc)
			return regionfx.Routine{}
		}
		root, worker, leaf := at(0x8000), at(0x8100), at(0x8200)
		if worker.Fixed == nil || leaf.Fixed == nil || worker.Fixed.Base != worker.Terms[0].Base+worker.Terms[1].Base+leaf.Fixed.Base {
			t.Fatalf("incomplete straight cost %+v %+v", worker, leaf)
		}
		if root.Fixed != nil || len(root.Loops) != 1 || !root.StackRead || !root.StackWrite {
			t.Fatalf("bad root %+v", root)
		}
		loop := root.Loops[0]
		if loop.PerLap == nil || loop.PerLap.Taken != 6 || loop.TakenOnExit || loop.InterruptMemory != "possible-overlap" || !slices.Equal(loop.Writes, []regionfx.Span{{Space: "wram", Start: 0x9234, End: 0x9235}}) {
			t.Fatalf("bad effects or cost %+v %+v", root, loop.PerLap)
		}
		want := worker.Fixed.Base
		for _, idx := range loop.Blocks {
			want += root.Terms[idx].Base
		}
		if want != loop.PerLap.Base {
			t.Fatal("call not counted exactly once")
		}
		transfer := at(0x8300)
		if len(transfer.Loops) != 1 || transfer.Loops[0].InterruptMemory != "disjoint" || transfer.InterruptMemory != "possible-overlap" {
			t.Fatalf("loop and outer frame confused: %+v", transfer)
		}
		if !at(0x8400).Wait {
			t.Fatal("countdown missed")
		}
		o.EffectReport = o.ROMPath
		if _, err := Run(o); err == nil {
			t.Fatal("allowed report to overwrite input")
		}
	}
}
