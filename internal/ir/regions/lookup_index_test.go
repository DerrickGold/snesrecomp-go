package regions

import (
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// A spilled contribution can be added on either side of ADC. Carry,
// width and overflow matter even though the access pattern looks identical.
func TestLookupIndexArithmetic(t *testing.T) {
	raw := lookupValue{width: 2, term: &LookupIndex{Mask: 0xffff, Scale: 1}}
	alu := ir.Alu{Width: 2, Kind: ir.Add}
	trace := lookupTrace{p: &LookupChain{}, regs: map[ir.Reg]lookupValue{}}
	for _, bits := range []uint32{7, 31, 127, 255} {
		low := trace.arithmetic(ir.Alu{Width: 2, Kind: ir.And}, raw, lookupValue{literal: true, value: bits})
		trace.regs[ir.A] = low
		trace.instruction([]ir.Op{ir.ExchangeAccumulatorBytes{}})
		swapped := trace.regs[ir.A]
		trace.instruction([]ir.Op{ir.ShiftRun{Kind: ir.LSR, Width: 2, Count: 4}})
		fused := trace.regs[ir.A]
		if !trace.carryClear || fused.term == nil {
			t.Fatal("missing masked shift")
		}
		for range 4 {
			swapped = trace.shift(swapped, ir.LSR, 2, 1)
		}
		if !trace.carryClear || swapped.term == nil || *swapped.term != *fused.term {
			t.Fatal("fused and individual shifts disagree")
		}
		offset := lookupValue{width: 2, term: &LookupIndex{OffsetMax: 15}}
		for _, first := range []bool{true, false} {
			x, y := offset, fused
			if first {
				x, y = y, x
			}
			trace.carryClear = true
			got := trace.arithmetic(alu, x, y).term
			if got == nil || got.Mask != bits || got.Scale != 16 || got.OffsetMax != 15 {
				t.Fatalf("bad scaled index %+v", got)
			}
			for v := uint32(0); v < 65536; v++ {
				actual := uint32(uint16((v&bits)<<8) >> 4)
				if actual != (v&got.Mask)*got.Scale || actual+15 > got.maxIndex() {
					t.Fatalf("input %x outside %+v", v, got)
				}
			}
			if trace.arithmetic(alu, x, y).term != nil {
				t.Fatal("reused carry across ADC")
			}
		}
	}
	trace.carryClear = true
	if trace.arithmetic(alu, raw, lookupValue{term: &LookupIndex{OffsetMax: 1}}).term != nil {
		t.Fatal("unbounded carry into the bank")
	}
	if trace.shift(raw, ir.ASL, 2, 16).term != nil || trace.shift(raw, ir.LSR, 2, 1).term != nil || trace.shift(raw, ir.ASL, 1, 1).term != nil {
		t.Fatal("retained invalid scale")
	}
}
