package promote

import (
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

func TestSharedDispatchRequiresSelectedCallers(t *testing.T) {
	target := &routine{Unit: &Unit{Blocks: []Block{{Indirect: 0x7c, Code: []Instr{{}}}}}, in: []facts{{seen: true}}, stop: []string{""}}
	p := &Program{routines: map[ir.HandlerKey]*routine{}}
	for j := range 3 {
		key := ir.HandlerKey{Address: 0x8000 + uint32(j)}
		r := &routine{Unit: &Unit{Key: key, Blocks: []Block{{}}}, in: []facts{{seen: true}}, stop: []string{""}, tails: [][]tail{{{target: target}, {target: target}}}}
		p.order = append(p.order, r)
		p.routines[key] = r
	}
	if !p.sharedDispatch(p)[target] {
		t.Fatal("missed shared indexed tail")
	}
	target.Hooked = true
	if p.sharedDispatch(p)[target] {
		t.Fatal("selected hooked target")
	}
	target.Hooked = false
	p.order[0].reason = leftByBudget
	if p.sharedDispatch(p)[target] {
		t.Fatal("counted duplicate edges or unselected caller")
	}
}

func TestRecordSpanBounds(t *testing.T) {
	x, y := ir.X, ir.Y
	input := func(reg *ir.Reg, offset uint32, width int) ir.Read {
		return ir.Read{Seg: ir.SegRef{Kind: ir.AbsoluteBank, Index: reg, Offset: offset}, Width: width}
	}
	var record recordSpan
	for _, read := range []ir.Read{input(&y, 6, 1), input(&y, 3, 2), input(&y, 4, 2)} {
		if !record.add(read) {
			t.Fatal("rejected same-index overlap")
		}
	}
	if record.first != 3 || record.end != 7 {
		t.Fatal(record)
	}
	for _, bad := range []ir.Read{input(&x, 5, 1), input(nil, 3, 1), input(&y, 12, 1), input(&y, 0xffff, 2), input(&y, 3, 3)} {
		r := record
		if r.add(bad) {
			t.Errorf("accepted %+v", bad)
		}
	}
}
