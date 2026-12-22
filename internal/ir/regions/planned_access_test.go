package regions

import (
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// TSB and TRB belong to algorithms, which prove their own windows. The other
// planners must neither count nor guard them, unlike INC with both cycles.
func TestPlannedAccessExcludesBitUpdates(t *testing.T) {
	s := ir.SegRef{Kind: ir.Direct, Offset: 4}
	for _, tc := range []struct {
		op          ir.Op
		read, write bool
	}{
		{ir.Read{Seg: s, Width: 2}, true, false},
		{ir.Write{Seg: s, Width: 2}, false, true},
		{ir.IncMem{Seg: s, Width: 2, Delta: 1}, true, true},
		{ir.BitSetMem{Seg: s, Width: 2}, false, false},
		{ir.BitClearMem{Seg: s, Width: 2}, false, false},
	} {
		if _, _, read, write := plannedAccess(tc.op); read != tc.read || write != tc.write {
			t.Errorf("%T: read=%t write=%t", tc.op, read, write)
		}
		p := StatePlan{Blocks: []StateNode{{Body: [][]ir.Op{{tc.op}}, Next: Leave}}}
		a := &AddressPlan{}
		if events := p.addressEvents(a); len(events[0]) != a.Checks || (a.Checks == 1) != (tc.read || tc.write) {
			t.Errorf("%T: %d checks", tc.op, a.Checks)
		}
	}
}
