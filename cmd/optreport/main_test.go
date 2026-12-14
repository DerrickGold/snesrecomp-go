package main

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/codegen"
)

func fixture(t *testing.T) (string, []string) {
	t.Helper()
	dir := t.TempDir()
	const h = "sr_compact_proof_0123456789abcdef01234567"
	files := map[string]string{
		"game.nm":     "00002010 00000020 T sr_begin_irq_writes\n00001000 00000010 T " + h + ".constprop.0\n00003000 00000100 T sr_compact_interrupt_from\n",
		"profile.csv": "start,end,entries,returns\n100,102,2,2\n",
		"sites.csv":   "phase,pc,steps,jumps,model,reads,stores,imiss,rmiss,wmiss\nframe,4096,2,1,4,0,0,0,1,0\noutside,4096,3,0,3,0,1,0,0,0\nframe,4110,7,0,10,1,0,0,0,0\nframe,4112,111,0,140,0,0,1,0,0\nframe,8208,2,0,4,1,0,0,0,0\n",
		"returns.csv": "pc,entries,zero,one,other,inclusive_steps,inclusive_model\n4096,5,1,2,1,13,20\n8208,2,0,2,0,2,4\n",
	}
	r := codegen.OptimizationReport{Version: 1, Source: "digest", Sites: map[string][]uint32{"IRQ_DMA": {123, 456}},
		Helpers: map[string]string{h: "SHARED_PROOF", "discarded": "IRQ_DMA"},
		Decisions: []codegen.Decision{
			{PC: 123, Helper: h, Lowering: "native", Pass: "WRITE_PROOF", Outcome: "selected", GuardsSaved: 1, SourceChecks: 5, Bounds: 2},
			{PC: 456, Helper: h, Lowering: "packed", Pass: "WRITE_PROOF", Outcome: "selected", GuardsSaved: 1, SourceChecks: 5, Bounds: 2},
			{PC: 125, Lowering: "packed", Pass: "DMA_STORE", Outcome: "covered_by_IRQ_DMA"},
			{PC: 125, Lowering: "packed", Pass: "DMA_STORE", Outcome: "covered_by_GATHERS"},
		},
	}
	data, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	files["report.json"] = string(data)
	for file, content := range files {
		if err := os.WriteFile(filepath.Join(dir, file), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	return dir, []string{"-nm", filepath.Join(dir, "game.nm"), "-report", filepath.Join(dir, "report.json"), "-profile", dir, "-watch", filepath.Join(dir, "watch"), "-out", filepath.Join(dir, "result")}
}

func TestMeasuredWork(t *testing.T) {
	dir, args := fixture(t)
	if err := run(args, io.Discard); err != nil {
		t.Fatal(err)
	}
	var s summary
	if err := readJSON(filepath.Join(dir, "result"), &s); err != nil {
		t.Fatal(err)
	}
	watch, err := os.ReadFile(filepath.Join(dir, "watch"))
	if err != nil || string(watch) != "00001000\n00002010\n" {
		t.Fatalf("watch %q %v", watch, err)
	}
	c := s.Families["SHARED_PROOF"]
	if c == nil || c.Calls != (calls{5, 1, 2, 1, 1}) || c.Exclusive.Steps != 12 || c.GuardsSaved != 2 || c.BoundsSaved != 6 ||
		s.Overall.Steps != 125 || !slices.Equal(s.Unlinked, []string{"discarded"}) || s.Stores["DMA_STORE/packed"]["covered_by_GATHERS+covered_by_IRQ_DMA"] != 1 {
		t.Fatalf("incorrect attribution %+v %+v", s, c)
	}
	// Equal counts do not prove that the same PCs survived.
	old := s
	old.Sites = map[string][]uint32{"IRQ_DMA": {123, 555}}
	if err := s.compare(old); err != nil || !slices.Equal(s.Difference.Lost["IRQ_DMA"], []uint32{555}) ||
		!slices.Equal(s.Difference.Added["IRQ_DMA"], []uint32{456}) || s.Difference.Families["SHARED_PROOF"].Calls.One != 0 {
		t.Fatalf("delta %+v %v", s.Difference, err)
	}
	old.Window = &window{101, 103, 2, 2}
	if s.compare(old) == nil {
		t.Fatal("accepted a different window")
	}
}

func TestRejectStaleMeasurements(t *testing.T) {
	for _, tc := range []struct{ file, old, new string }{
		{"returns.csv", "8208,2,0,2", "8180,2,0,2"},
		{"returns.csv", "8208,2,0,2", "8208,2,1,2"},
		{"returns.csv", "8208,2,0,2,0,2,4\n", ""},
		{"sites.csv", "4096,3,0", "4096,2,0"},
		{"profile.csv", "102,2,2", "102,2,1"},
		{"game.nm", "00002010", "0000100e"},
	} {
		dir, args := fixture(t)
		file := filepath.Join(dir, tc.file)
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(file, []byte(strings.Replace(string(data), tc.old, tc.new, 1)), 0600); err != nil {
			t.Fatal(err)
		}
		if err = run(args, io.Discard); err == nil {
			t.Errorf("accepted stale %s %s", tc.file, tc.new)
		}
	}
}

func TestStaticOnly(t *testing.T) {
	dir, _ := fixture(t)
	var buf strings.Builder
	if err := run([]string{"-report", filepath.Join(dir, "report.json")}, &buf); err != nil {
		t.Fatal(err)
	}
	var result summary
	if err := json.Unmarshal([]byte(buf.String()), &result); err != nil {
		t.Fatal(err)
	}
	if result.HasLink || len(result.Unlinked) != 0 || result.Window != nil || result.Counts["IRQ_DMA"] != 2 {
		t.Fatal("static census confused with link or execution")
	}
}
