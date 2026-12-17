package regen

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

func TestCachePlanFromRegionReport(t *testing.T) {
	dir := t.TempDir()
	report, records := filepath.Join(dir, "regions.json"), filepath.Join(dir, "records.json")
	put := func(path, s string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(s), 0600); err != nil {
			t.Fatal(err)
		}
	}
	put(records, `[{"pc":1,"bytes":8,"candidate":true},{"pc":2,"bytes":16}]`)
	put(report, `{"version":1,"routines":[{"inventory":{"blocks":[{"pc":1}],"loops":[{"blocks":[0]}],"references":[{"kind":"call","from":1,"to":2},{"kind":"dispatch","from":1,"to":3}]}}]}`)
	l := ir.CacheLimits{InstructionBytes: 256, DataBytes: 128, LineBytes: 32, NativeScale: 2, Budget: 10}
	p, err := NativeCachePlan(report, records, l)
	if err != nil || len(p.Selected) != 1 || !p.Groups[0].Loop || p.Groups[0].Callees != 1 {
		t.Fatalf("%+v %v", p, err)
	}
	for _, txt := range []string{
		`{"version":1,"routines":[{"inventory":{"blocks":[{"pc":1}],"references":[{"kind":"call","from_block":1}]}}]}`,
		`{"version":1,"routines":[{"inventory":{"blocks":[{"pc":1}],"references":[{"kind":"call","from_block":-1}]}}]}`,
		`{}`,
		`{"version":1,"routines":[{}]}`,
		`{"version":1,"routines":[{"inventory":{"blocks":[{"pc":1}],"loops":[{"blocks":[1]}]}}]}`,
	} {
		put(report, txt)
		if _, err = NativeCachePlan(report, records, l); err == nil {
			t.Fatal("accepted", txt)
		}
	}
}

// An instruction PC at the end of a block is not its header. REP also
// changes the callee width relative to the caller's decoded entry.
func TestPlacementCallContext(t *testing.T) {
	dir := t.TempDir()
	write := func(name string, data []byte) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	image := make([]byte, 0x8000)
	copy(image[0x100:], []byte{0xc2, 0x30, 0x20, 0x20, 0x81, 0x60})
	image[0x120] = 0x60
	rom := write("image.sfc", image)
	write("bank00.cfg", []byte("bank = 00\nfunc Caller 8100 entry_mx:1,1\nfunc Wider 8120 entry_mx:0,0\n"))
	write("compact-code.json", []byte(`"shipping"`))
	report := filepath.Join(dir, "regions.json")
	for _, packed := range []bool{false, true} {
		if packed {
			write("compact-hot-pcs.txt", []byte("008000\n"))
		}
		o := Options{ConfigDir: dir, ROMPath: rom, OutputDir: t.TempDir(), CompactCode: true, AllowStubs: true, ExperimentalPackedFlow: packed, RegionReport: report}
		if _, err := Run(o); err != nil {
			t.Fatal(err)
		}
		raw, err := os.ReadFile(report)
		if err != nil {
			t.Fatal(err)
		}
		var got regionReport
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Fatal(err)
		}
		found := false
		for _, r := range got.Routines {
			if r.PC != 0x8100 || r.M != 1 || r.X != 1 || r.Inventory == nil {
				continue
			}
			for _, ref := range r.Inventory.References {
				if ref.Kind != "call" || ref.From != 0x8102 || ref.To != 0x8120 {
					continue
				}
				if ref.FromBlock == nil || *ref.FromBlock != 0 || len(r.Inventory.Blocks) == 0 || r.Inventory.Blocks[*ref.FromBlock].PC != 0x8100 ||
					ref.TargetM == nil || *ref.TargetM != 0 || ref.TargetX == nil || *ref.TargetX != 0 {
					t.Fatalf("packed=%v lost call context: %+v blocks=%+v", packed, ref, r.Inventory.Blocks)
				}
				found = true
			}
		}
		if !found {
			t.Fatalf("packed=%v missing call", packed)
		}
	}
}

func TestCachePlanChargesOnlyCallingBlock(t *testing.T) {
	dir := t.TempDir()
	report, records := filepath.Join(dir, "regions.json"), filepath.Join(dir, "records.json")
	put := func(path, s string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(s), 0600); err != nil {
			t.Fatal(err)
		}
	}
	put(records, `[{"pc":10,"bytes":8,"candidate":true},{"pc":20,"bytes":8,"candidate":true},{"pc":30,"bytes":64}]`)
	// With room for one line only, charging the non-loop callee to the
	// whole routine rejects even the small independent loop at PC 20.
	limits := ir.CacheLimits{InstructionBytes: 32, DataBytes: 64, LineBytes: 32, NativeScale: 2, Budget: 16}
	for _, hint := range []string{"", `"from_block":0,`} {
		put(report, `{"version":1,"routines":[{"inventory":{"blocks":[{"pc":10},{"pc":20}],"loops":[{"blocks":[1]}],"references":[{`+hint+`"kind":"call","from":12,"to":30}]}}]}`)
		got, err := NativeCachePlan(report, records, limits)
		if err != nil {
			t.Fatal(err)
		}
		if hint == "" {
			if len(got.Selected) != 0 {
				t.Fatalf("changed legacy plan %+v", got)
			}
		} else if len(got.Selected) != 1 || got.Selected[0] != 20 {
			t.Fatalf("misattributed callee %+v", got)
		}
	}
}

func TestCachePlanIncludesPackedLoopCalls(t *testing.T) {
	dir := t.TempDir()
	report, records := filepath.Join(dir, "regions.json"), filepath.Join(dir, "records.json")
	if err := os.WriteFile(records, []byte(`[{"pc":10,"bytes":8,"candidate":true},{"pc":20,"bytes":8}]`), 0600); err != nil {
		t.Fatal(err)
	}
	// Only PC 10 can be promoted. PC 20 is in the loop and calls 40,
	// while PC 30 is outside the loop and calls 50.
	const input = `{"version":1,"routines":[{"inventory":{
		"blocks":[{"pc":10},{"pc":20},{"pc":30}],
		"loops":[{"blocks":[0,1]}],
		"references":[{"kind":"call","from_block":1,"from":22,"to":40},
		              {"kind":"call","from_block":2,"from":32,"to":50}]
	}}]}`
	if err := os.WriteFile(report, []byte(input), 0600); err != nil {
		t.Fatal(err)
	}
	limits := ir.CacheLimits{InstructionBytes: 64, DataBytes: 64, LineBytes: 32, NativeScale: 2, Budget: 16}
	got, err := NativeCachePlan(report, records, limits)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Selected) != 1 || got.Selected[0] != 10 || len(got.Groups) != 1 || got.Groups[0].Callees != 1 || got.Groups[0].InstructionLines != 2 || got.Groups[0].DataLines != 2 {
		t.Fatalf("wrong mixed-loop cost: %+v", got)
	}
}
