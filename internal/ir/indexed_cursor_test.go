package ir

import "testing"

func TestIndexedCursorBoundaries(t *testing.T) {
	for _, x := range []uint8{0, 1} {
		for _, offset := range []uint32{0, 4, 0x104} {
			v := Value{ID: 7}
			r := X
			w := 2 - int(x)
			base := uint16(3)
			call := Call{Indirect: true, TableBase: &base}
			read := Read{Seg: SegRef{Kind: AbsoluteBank, Index: &r, Offset: offset}, Out: v, Width: w}
			b := FlowBlock{X: x, Instructions: [][]Op{
				{PushReg{Reg: X, StaticX: &x}},
				{read, WriteReg{Reg: Y, Src: v}, SetNZ{Src: v, Width: w}},
				{Transfer{Source: Y, Destination: X}}, {call},
			}, Exit: FlowExit{Call: &call}}
			if !b.IndexedCursor() {
				t.Fatal("valid indexed call")
			}
			b.Instructions[1][2] = SetNZ{Src: Value{ID: 8}, Width: w}
			if b.IndexedCursor() {
				t.Fatal("unbound flags")
			}
			b.Instructions[1] = b.Instructions[1][:2]
			if !b.IndexedCursor() {
				t.Fatal("dead flags should compose")
			}
			r = Y
			if b.IndexedCursor() {
				t.Fatal("wrong cursor")
			}
			b = FlowBlock{X: x, Instructions: [][]Op{
				{PullReg{Reg: X, StaticX: &x}}, {IncReg{Reg: X, Delta: 4}}, {IndirectGoto{}},
			}, Exit: FlowExit{Indexed: &HandlerKey{}}}
			if !b.IndexedCursor() {
				t.Fatal("combined stride")
			}
			b.Instructions[1] = []Op{IncReg{Reg: Y, Delta: 1}}
			if b.IndexedCursor() {
				t.Fatal("unrelated stride")
			}
			b.Instructions[1] = []Op{Write{}}
			if b.IndexedCursor() {
				t.Fatal("unexpected write")
			}
		}
	}
}
