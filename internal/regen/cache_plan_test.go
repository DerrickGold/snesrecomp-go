package regen

import (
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
	for _, txt := range []string{`{}`, `{"version":1,"routines":[{}]}`, `{"version":1,"routines":[{"inventory":{"blocks":[{"pc":1}],"loops":[{"blocks":[1]}]}}]}`} {
		put(report, txt)
		if _, err = NativeCachePlan(report, records, l); err == nil {
			t.Fatal("accepted", txt)
		}
	}
}
