package ir

import "testing"

func TestProjectionIdentityAndCanonicalValues(t *testing.T) {
	rep := []Op{DSP1Projection{Ops: []Op{RepFlags{Mask: 0x20}}}}
	sep := []Op{DSP1Projection{Ops: []Op{SepFlags{Mask: 0x20}}}}
	if OperationKey(rep) == OperationKey(sep) {
		t.Fatal("transaction identity lost operation kinds")
	}
	ops := CanonicalValues([]Op{DSP1ProjectionRead{Read: Read{Out: Value{ID: 99}}}, WriteReg{Reg: A, Src: Value{ID: 99}}})
	if ops[0].(DSP1ProjectionRead).Out != ops[1].(WriteReg).Src {
		t.Fatal("projection read lost dataflow")
	}
	left := CanonicalValues([]Op{DSP1Projection{Ops: []Op{ReadReg{Reg: A, Out: Value{ID: 99}}, WriteReg{Reg: A, Src: Value{ID: 99}}}}})
	right := CanonicalValues([]Op{DSP1Projection{Ops: []Op{ReadReg{Reg: A, Out: Value{ID: 22}}, WriteReg{Reg: A, Src: Value{ID: 22}}}}})
	if OperationKey(left) != OperationKey(right) {
		t.Fatal("equivalent transactions not canonicalized")
	}
}

func TestGuardedProjectionRequiresClosedPayload(t *testing.T) {
	x, y := X, Y
	word := Write{Seg: SegRef{Kind: AbsoluteBank, Offset: 0x6000}, Width: 2}
	read := Read{Seg: SegRef{Kind: Direct, Offset: 0xff, Index: &x}, Width: 2}
	write := Write{Seg: read.Seg, Width: 2}
	payload := []Op{read, word, write, word, word}
	got, ok := GuardedProjection(payload)
	if !ok || got[0].(Read).Seg.Kind != WorkRAM || got[2].(Write).Seg.Kind != WorkRAM ||
		got[1] != word || got[3] != word || got[4] != word || payload[0] != read || payload[2] != write {
		t.Fatal("rewrite must preserve the original payload and all three ports")
	}
	for _, bad := range []Op{
		Read{Seg: read.Seg, Width: 2, SitePC: 1},
		Read{Seg: SegRef{Kind: Direct, Index: &y}, Width: 2},
		Read{Seg: SegRef{Kind: Direct, Offset: 0x100}, Width: 1},
		WriteReg{Reg: X}, WriteReg{Reg: D}, Write{Seg: word.Seg, Width: 1},
	} {
		if _, ok := GuardedProjection([]Op{word, bad, word, word}); ok {
			t.Errorf("accepted unsafe operation %+v", bad)
		}
	}
	for _, bad := range [][]Op{{word, word}, {word, word, word, word}, {word, word, word, read}} {
		if _, ok := GuardedProjection(bad); ok {
			t.Error("accepted an incomplete or open transaction")
		}
	}
}
