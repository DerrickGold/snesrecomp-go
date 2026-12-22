package promote

import (
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

func TestKnownPLDClearsRestoredHint(t *testing.T) {
	for _, v := range []uint32{0, 1, 0x1fff, 0xffff} {
		f := facts{restored: true}
		f.push(exactly(v), 2)
		f.step(ir.PullReg{Reg: ir.D}, newValues(), 1, 1, 0)
		if f.d.kind != baseConst || f.d.c != v || f.restored || f.entryD || f.depth != 0 {
			t.Fatalf("%+v", f)
		}
	}
}

func TestCountRAMSeparatesWRAMBanks(t *testing.T) {
	var ins []Instr
	for _, b := range []byte{0x7e, 0x7f} {
		ins = append(ins, Instr{Ops: []ir.Op{ir.Read{Seg: ir.SegRef{Kind: ir.Long, Bank: &b, Offset: 0}, Width: 2}}})
	}
	r := routine{Unit: &Unit{Blocks: []Block{{Code: ins}}}, in: []facts{{seen: true}}, stop: []string{""}}
	lines, hw := map[uint32]*RAMUse{}, map[uint32]*RAMUse{}
	r.countRAM([]float64{1}, 1, lines, hw)
	if len(lines) != 2 || len(hw) != 0 || lines[0] == nil || lines[0x10000/RAMLine] == nil || lines[0].Reads != 1 || lines[0x10000/RAMLine].Reads != 1 {
		t.Fatal(lines, hw)
	}
}

func TestExplicitByteWritePreservesAccumulatorHigh(t *testing.T) {
	for i := uint32(0); i < 65536; i++ {
		f := facts{a: exactly(i)}
		w, ok := ir.WriteFacts(ir.A, 1, 0, 0)
		f.assign(w, exactly(i^0xffff), 0)
		if !ok || !f.a.Known() || f.a.Min != i^255 {
			t.Fatalf("%x %+v", i, f.a)
		}
	}
}

func TestIgnoresStopsAtRecursiveCalls(t *testing.T) {
	for _, n := range []int{1, 2} {
		p := &Program{routines: map[ir.HandlerKey]*routine{}}
		for i := 0; i < n; i++ {
			address := uint32(0x8000 + i*8)
			dest := uint32(0x8000 + ((i+1)%n)*8)
			key := ir.HandlerKey{Address: address}
			b := Block{PC: address, Code: []Instr{{PC: address, Ops: []ir.Op{ir.Call{SourcePC: &address, Target: &dest}}}}}
			p.routines[key] = &routine{Unit: &Unit{Key: key, Blocks: []Block{b}}}
		}
		tr := tracer{Program: p}

		if tr.ignores(p.routines[ir.HandlerKey{Address: 0x8000}], 0, 3, 12) {
			t.Errorf("accepted a call cycle of length %d", n)
		}
	}
}

func TestIgnoresAcceptsCalleeSettingWidths(t *testing.T) {
	dest := uint32(0x8800)
	key := ir.HandlerKey{Address: dest}
	p := &Program{routines: map[ir.HandlerKey]*routine{key: {Unit: &Unit{Blocks: []Block{{Code: []Instr{{Sets: 3}}}}}}}}
	r := &routine{Unit: &Unit{Blocks: []Block{{Code: []Instr{{Ops: []ir.Op{ir.Call{Target: &dest}}}}}}}}
	tr := tracer{Program: p}
	if !tr.ignores(r, 0, 3, 12) {
		t.Fatal("valid immediate width setter rejected")
	}
}
