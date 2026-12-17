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

func TestProjectionReadWindows(t *testing.T) {
	for bank := range 256 {
		b := byte(bank)
		want := bank <= 0x1f || (bank >= 0x80 && bank <= 0x9f)
		for _, offset := range []uint32{0x6000, 0x7000} {
			for _, width := range []int{1, 2} {
				read := Read{Seg: SegRef{Kind: Long, Bank: &b, Offset: offset}, Width: width}
				if IsDSP1ProjectionRead(read) != want {
					t.Fatalf("bank %02x offset %04x width %d: want %v", bank, offset, width, want)
				}
			}
		}
	}
	bank, index := byte(0), X
	read := Read{Seg: SegRef{Kind: Long, Bank: &bank, Offset: 0x7000}, Width: 2}
	for name, change := range map[string]func(*Read){
		"unknown bank":   func(r *Read) { r.Seg.Bank = nil },
		"indexed":        func(r *Read) { r.Seg.Index = &index },
		"parameter":      func(r *Read) { r.Seg.AddressParameter = &Parameter{Width: 4} },
		"site":           func(r *Read) { r.SitePC = 0x808000 },
		"site parameter": func(r *Read) { r.SiteParameter = &Parameter{Width: 4} },
		"invalid width":  func(r *Read) { r.Width = 3 },
		"data offset":    func(r *Read) { r.Seg.Offset = 0x6001 },
		"status offset":  func(r *Read) { r.Seg.Offset = 0x7001 },
		"indirect":       func(r *Read) { r.Seg.Kind = DPIndirectLong },
	} {
		bad := read
		change(&bad)
		if IsDSP1ProjectionRead(bad) {
			t.Errorf("%s: unsafe read accepted", name)
		}
	}
}
