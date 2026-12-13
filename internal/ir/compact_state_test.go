package ir

import "testing"

func TestCompactStateProvesRegisterWrites(t *testing.T) {
	var facts CompactState
	a := WriteReg{Reg: A, Src: Value{1}}
	x := WriteReg{Reg: X, Src: Value{1}}
	writeWidth := func(prefix []Op, op WriteReg) int {
		t.Helper()
		ops := append(prefix, op)
		facts.Specialize(ops)
		return ops[len(ops)-1].(WriteReg).Width
	}
	if got := writeWidth(nil, a); got != 0 {
		t.Fatalf("unknown entry width = %d", got)
	}
	facts.Specialize([]Op{SepFlags{Mask: 0x30}})
	if got := writeWidth(nil, a); got != 1 {
		t.Fatalf("after SEP, A width = %d", got)
	}
	if got := writeWidth(nil, x); got != 1 {
		t.Fatalf("after SEP, X width = %d", got)
	}
	facts.Specialize([]Op{RepFlags{Mask: 0x20}})
	if got := writeWidth(nil, a); got != 2 {
		t.Fatalf("after REP, A width = %d", got)
	}
	mmio := Read{Seg: SegRef{Kind: Direct, Offset: 0x10}, Width: 1, Out: a.Src}
	if got := writeWidth([]Op{mmio}, a); got != 0 {
		t.Fatalf("bus read could change M, got width %d", got)
	}
	if got := writeWidth([]Op{mmio}, x); got != 2 {
		t.Fatalf("a byte already zero-extends X in either mode, got width %d", got)
	}
	for _, barrier := range []Op{PullReg{Reg: P}, ExchangeCarryEmulation{}, Call{}, Write{}} {
		facts.Specialize([]Op{SepFlags{Mask: 0x30}, barrier})
		if got := writeWidth(nil, a); got != 0 {
			t.Errorf("%T carried a stale M proof (width %d)", barrier, got)
		}
	}
}

func TestCompactStateDirectWRAM(t *testing.T) {
	var facts CompactState
	a := Value{1}
	facts.Specialize([]Op{RepFlags{Mask: 0x20}})
	facts.Specialize([]Op{ConstI{Value: 0x100, Width: 2, Out: a}, WriteReg{Reg: A, Src: a}})
	facts.Specialize([]Op{Transfer{Source: A, Destination: D}})
	ops := []Op{Read{Seg: SegRef{Kind: Direct, Offset: 0x2f}, Width: 2}}
	facts.Specialize(ops)
	if seg := ops[0].(Read).Seg; seg.Kind != WorkRAM || seg.Offset != 0x12f {
		t.Fatalf("known D address lowered to %+v", seg)
	}
	facts.Specialize([]Op{BlockMove{DestinationBank: 0x80}})
	ops = []Op{Read{Seg: SegRef{Kind: AbsoluteBank, Offset: 0x130}, Width: 2}}
	facts.Specialize(ops)
	if seg := ops[0].(Read).Seg; seg.Kind != WorkRAM || seg.Offset != 0x130 {
		t.Fatalf("known DB address lowered to %+v", seg)
	}
	facts.Specialize([]Op{PullReg{Reg: DB}})
	ops = []Op{Read{Seg: SegRef{Kind: AbsoluteBank, Offset: 0x130}, Width: 2}}
	facts.Specialize(ops)
	if ops[0].(Read).Seg.Kind != AbsoluteBank {
		t.Fatal("DB proof survived a stack pull")
	}
}

func TestCompactStateChecksWRAMReadBounds(t *testing.T) {
	x := X
	mirror, sram, first, last := byte(0x80), byte(0x40), byte(0x7e), byte(0x7f)
	for _, tc := range []struct {
		name       string
		state      CompactState
		read       Read
		want       uint32
		specialize bool
	}{
		{"mirror byte", CompactState{}, Read{Seg: SegRef{Kind: Long, Bank: &mirror, Offset: 0x1fff}, Width: 1}, 0x1fff, true},
		{"mirror word crosses IO", CompactState{}, Read{Seg: SegRef{Kind: Long, Bank: &mirror, Offset: 0x1fff}, Width: 2}, 0, false},
		{"nonmirror bank", CompactState{}, Read{Seg: SegRef{Kind: Long, Bank: &sram, Offset: 0x1ffe}, Width: 2}, 0, false},
		{"RDNMI provenance retained", CompactState{}, Read{Seg: SegRef{Kind: Long, Bank: &mirror, Offset: 0x1ffe}, Width: 2, SitePC: 0x8010}, 0, false},
		{"wide index unproven", CompactState{}, Read{Seg: SegRef{Kind: Long, Bank: &mirror, Offset: 0x1eff, Index: &x}, Width: 2}, 0, false},
		{"narrow index proven", CompactState{x: 1}, Read{Seg: SegRef{Kind: Long, Bank: &mirror, Offset: 0x1eff, Index: &x}, Width: 2}, 0x1eff, true},
		{"narrow index crosses IO", CompactState{x: 1}, Read{Seg: SegRef{Kind: Long, Bank: &mirror, Offset: 0x1f00, Index: &x}, Width: 2}, 0, false},
		{"second WRAM bank", CompactState{}, Read{Seg: SegRef{Kind: Long, Bank: &first, Offset: 0xffff}, Width: 2}, 0xffff, true},
		{"end of physical WRAM", CompactState{}, Read{Seg: SegRef{Kind: Long, Bank: &last, Offset: 0xffff}, Width: 2}, 0, false},
		{"wide index into the second bank", CompactState{}, Read{Seg: SegRef{Kind: AbsoluteBank, Offset: 0xffff, Index: &x}, Width: 2}, 0, false},
		{"known DB, wide index", CompactState{db: constantValue(0x7e)}, Read{Seg: SegRef{Kind: AbsoluteBank, Offset: 0xffff, Index: &x}, Width: 2}, 0xffff, true},
		{"DP bank wrap", CompactState{d: constantValue(0xffff)}, Read{Seg: SegRef{Kind: Direct, Offset: 1}, Width: 2}, 0, true},
		{"unknown D", CompactState{}, Read{Seg: SegRef{Kind: Direct, Offset: 0x10}, Width: 1}, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := tc.state.workRAM(tc.read)
			if ok != tc.specialize || (ok && (got.Offset != tc.want || got.Index != tc.read.Seg.Index)) {
				t.Fatalf("resolution = %+v, %t; want offset %#x, %t", got, ok, tc.want, tc.specialize)
			}
		})
	}
}

func TestCompactStateProvesWRAMStores(t *testing.T) {
	index := X
	for _, tc := range []struct {
		name  string
		state CompactState
		seg   SegRef
		width int
		want  uint32
		ok    bool
	}{
		{"known direct page", CompactState{d: constantValue(0x100)}, SegRef{Kind: Direct, Offset: 0x2f}, 2, 0x12f, true},
		{"known data bank", CompactState{db: constantValue(0x7f)}, SegRef{Kind: AbsoluteBank, Offset: 0xf00}, 2, 0x10f00, true},
		{"byte index within the mirror", CompactState{db: constantValue(0x80), x: 1}, SegRef{Kind: AbsoluteBank, Offset: 0x1eff, Index: &index}, 2, 0x1eff, true},
		{"wide index can leave the mirror", CompactState{db: constantValue(0x80)}, SegRef{Kind: AbsoluteBank, Offset: 0x1eff, Index: &index}, 2, 0, false},
		{"unknown data bank", CompactState{}, SegRef{Kind: AbsoluteBank, Offset: 0xf00}, 1, 0, false},
		{"end of physical WRAM", CompactState{db: constantValue(0x7f)}, SegRef{Kind: AbsoluteBank, Offset: 0xffff}, 2, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ops := []Op{Write{Seg: tc.seg, Width: tc.width}}
			tc.state.Specialize(ops)
			got := ops[0].(Write).Seg
			if tc.ok {
				if got.Kind != WorkRAM || got.Offset != tc.want || got.Index != tc.seg.Index {
					t.Fatalf("store resolved to %+v, want WRAM offset %x", got, tc.want)
				}
			} else if got != tc.seg {
				t.Fatalf("unproved store changed from %+v to %+v", tc.seg, got)
			}
			if tc.state.db.known || tc.state.d.known || tc.state.x != 0 {
				t.Fatal("store retained facts across a possible memory observer")
			}
		})
	}
}

func TestRevisitFusedShiftPreservesWidthButInvalidatesA(t *testing.T) {
	for _, wantX := range []int{1, 2} {
		var s CompactState
		s.Specialize([]Op{RepFlags{Mask: 0x30}, ConstI{Value: 16, Width: 2, Out: Value{1}}, WriteReg{Reg: A, Src: Value{1}}, Transfer{Source: A, Destination: D}})
		if wantX == 1 {
			s.Specialize([]Op{SepFlags{Mask: 0x10}})
		}
		s.Specialize([]Op{ShiftRun{Kind: LSR, Width: 2, WriteWidth: 2, Count: 4}})
		if s.a.known || !s.d.known || s.d.value != 16 {
			t.Fatalf("incorrect facts after fused shift: %+v", s)
		}
		writes := []Op{WriteReg{Reg: A, Src: Value{2}}, WriteReg{Reg: X, Src: Value{3}}}
		s.Specialize(writes)
		if writes[0].(WriteReg).Width != 2 || writes[1].(WriteReg).Width != wantX {
			t.Fatalf("lost width proof after fused shift: %v", writes)
		}
	}
}
