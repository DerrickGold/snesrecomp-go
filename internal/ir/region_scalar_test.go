package ir

import "testing"

func TestRegionAddressContracts(t *testing.T) {
	x, y, bank := X, Y, byte(0x7f)
	v := Value{ID: 1}
	for _, test := range []struct {
		what           string
		seg            SegRef
		valid, checkDB bool
	}{
		{"indexed", SegRef{Kind: AbsoluteBank, Offset: 0x1ffe, Index: &x}, true, true},
		{"bank edge", SegRef{Kind: AbsoluteBank, Offset: 0x1fff}, false, false},
		{"direct", SegRef{Kind: Direct, Offset: 255, Index: &x}, true, false},
		{"pointer", SegRef{Kind: DPIndirect, Offset: 255, Index: &y}, true, true},
		{"pre-index", SegRef{Kind: DPIndirect, Index: &x}, false, false},
		{"physical", SegRef{Kind: WorkRAM, Offset: 0x1fffe}, true, false},
		{"upper", SegRef{Kind: Long, Bank: &bank, Index: &x}, true, false},
		{"unbound", SegRef{Kind: Long}, false, false},
	} {
		t.Run(test.what, func(t *testing.T) {
			r := Read{Seg: test.seg, Width: 2, Out: v}
			e, ok := RegionInstruction([]Op{r}, 0, 0)
			if ok != test.valid || e.CheckDB != test.checkDB {
				t.Fatalf("effect %+v, valid %t", e, ok)
			}
			if ok && r.Seg.Index != nil && !e.Uses.Has(*r.Seg.Index) {
				t.Fatal("dropped address dependency")
			}
			r.SitePC = 0x808000
			if _, ok := RegionInstruction([]Op{r}, 0, 0); ok {
				t.Fatal("lost site-sensitive read")
			}
		})
	}
	for _, seg := range []SegRef{{Kind: Long, Bank: &bank}, {Kind: WorkRAM, Offset: 0x2000}} {
		if _, ok := RegionInstruction([]Op{ConstI{Out: v, Width: 2}, Write{Seg: seg, Width: 2, Src: v}}, 0, 0); ok {
			t.Fatal("write outside undo log")
		}
	}
	bank = 0x80
	if _, ok := RegionInstruction([]Op{Read{Seg: SegRef{Kind: Long, Bank: &bank}, Width: 1, Out: v}}, 0, 0); ok {
		t.Fatal("mapper-dependent long read")
	}
}

func TestRegionInputsAndOutputs(t *testing.T) {
	for _, m := range []uint8{0, 1} {
		for _, x := range []uint8{0, 1} {
			s, ok := RegionInstruction([]Op{PushReg{Reg: X, StaticX: &x}}, m, x)
			if !ok || s.Stack.Width != 2-int(x) || s.Uses != ChangedX || s.Defs != 0 {
				t.Fatal(s)
			}
			a, ok := RegionInstruction([]Op{PullReg{Reg: A, StaticM: &m}}, m, x)
			if !ok || a.Stack.Width != 2-int(m) || a.Uses.Has(A) != (m == 1) || CPUFields(a.Defs) != ChangedP|ChangedN|ChangedZ|ChangedA {
				t.Fatal(a)
			}
		}
	}
	for _, op := range []Op{RepFlags{Mask: 0x30}, SepFlags{Mask: 8}, SetFlag{Flag: DF, Value: 0}} {
		if _, ok := RegionInstruction([]Op{op}, 0, 0); ok {
			t.Fatalf("unmodeled status change %T", op)
		}
	}
}
