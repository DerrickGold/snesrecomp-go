package regen

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/cfg"
	"github.com/DerrickGold/snesrecomp-go/internal/cpu65816"
	"github.com/DerrickGold/snesrecomp-go/internal/decoder"
	"github.com/DerrickGold/snesrecomp-go/internal/emitter"
)

func TestClockReport(t *testing.T) {
	for _, compact := range []bool{false, true} {
		opts := promotedOptions(t, choiceProgram, choiceConfig)
		opts.CompactCode = compact
		opts.PromotedReport = ""
		before, err := Run(opts)
		if err != nil {
			t.Fatal(err)
		}
		source := outputOf(t, opts)
		opts.ClockReport = filepath.Join(t.TempDir(), "clock.json")
		read := func() []byte {
			t.Helper()
			if _, err := Run(opts); err != nil {
				t.Fatal(err)
			}
			if source != outputOf(t, opts) {
				t.Fatal("clock report changed output")
			}
			data, err := os.ReadFile(opts.ClockReport)
			if err != nil {
				t.Fatal(err)
			}
			return data
		}
		data := read()
		opts.Jobs = 1
		if !bytes.Equal(data, read()) {
			t.Fatal("report depended on worker count")
		}
		var report clockReport
		if err := json.Unmarshal(data, &report); err != nil {
			t.Fatal(err)
		}
		if report.Version != 1 || report.Source != before.SemanticSourceSHA256 || len(report.Blocks) == 0 {
			t.Fatalf("invalid metadata: %+v", report)
		}
		seen := map[uint32]bool{}
		for _, b := range report.Blocks {
			if b.End <= b.PC || b.Ops == 0 || b.Base == 0 {
				t.Fatal(b)
			}
			if b.End == 0x8109 && b.Stop && b.Taken == 6 {
				seen[b.End] = true
			}
			if b.PC == 0x8002 && b.ExitMX == 0 {
				seen[b.PC] = true
			}
		}
		if len(seen) != 2 {
			t.Fatalf("missing width change or branch: %+v", report.Blocks)
		}
		for _, path := range []string{opts.ROMPath, filepath.Join(opts.OutputDir, "header.h")} {
			opts.ClockReport = path
			if _, err := Run(opts); err == nil {
				t.Fatalf("accepted %s", path)
			}
		}
	}
}

func TestClockBlockOverlap(t *testing.T) {
	// At a nonzero bank, a second entry splits a longer block after REP
	// and a 16-bit literal. A conditional transfer terminates the estimate.
	routine := func(pc uint32, mx uint8, data ...byte) *emitter.FunctionResult {
		t.Helper()
		g := &decoder.Graph{Instructions: map[decoder.DecodeKey]*decoder.DecodedInstruction{}}
		for len(data) > 0 {
			key := decoder.DecodeKey{PC: pc, M: mx >> 1, X: mx & 1}
			i, err := cpu65816.Decode(data, 0, uint16(pc), byte(pc>>16), key.M, key.X)
			if err != nil {
				t.Fatal(err)
			}
			g.Instructions[key] = &decoder.DecodedInstruction{Key: key, Instruction: i}
			g.Order = append(g.Order, key)
			data = data[i.Length:]
			if i.Opcode == 0xc2 {
				mx = 0
			}
			pc += uint32(i.Length)
		}
		return &emitter.FunctionResult{Graph: g, CFG: &cfg.Graph{Order: g.Order[:1]}}
	}
	a := routine(0x7e8010, 3, 0xc2, 0x30, 0xa9, 0x34, 0x12, 0xa5, 0x80, 0xad, 0x10, 0x42, 0xd0, 0xfc, 0x60)
	b := routine(0x7e8015, 0, 0xa5, 0x80, 0xad, 0x10, 0x42, 0xd0, 0xfc)
	rows, err := clockBlocks(map[byte][]*emitter.FunctionResult{0: {a, b, a, nil}})
	if err != nil {
		t.Fatal(err)
	}
	var decoded []clockBlock
	found := false
	for _, r := range rows {
		if !r.Alternate {
			decoded = append(decoded, r)
		}
		if r.PC == 0x7e8015 && r.MX == 3 && r.Alternate && r.IORebate == 2 && r.Ops == 3 {
			found = true
		}
	}
	if !found {
		t.Fatalf("missing narrow estimate: %+v", rows)
	}
	rows = decoded
	if len(rows) != 3 || rows[0].Ops != 2 || rows[0].End != 0x7e8015 || rows[0].ExitMX != 0 ||
		rows[1].MX != 0 || rows[1].Ops != 3 || rows[1].DirectPage != 6 || rows[1].IORebate != 4 || !rows[1].Stop || rows[1].Taken != 6 || rows[2].Ops != 1 {
		t.Fatalf("wrong overlap: %+v", rows)
	}
	wide := routine(0x8000, 0, 0xa9, 0x55, 0x11, 0x60)
	variants, err := clockBlocks(map[byte][]*emitter.FunctionResult{0: {wide}})
	if err != nil || len(variants) != 2 || variants[0].MX != 0 || variants[1].MX != 1 {
		t.Fatalf("immediate width: %+v %v", variants, err)
	}
	conflict := routine(0x7e8015, 0, 0xea)
	if _, err := clockBlocks(map[byte][]*emitter.FunctionResult{0: {a, conflict}}); err == nil {
		t.Fatal("ambiguous timing accepted")
	}
}
