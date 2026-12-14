package ir

import "testing"

func TestWriteProof(t *testing.T) {
	setup := func(r Reg, width int, source SegRef) WriteSpan {
		return WriteSpan{Program: RegisterProgram{HasDMA: true, Count: 3, Writes: []RegisterStore{
			{Reg: r, Width: width, Load: &RegisterLoad{Source: source}, Address: 0x4302},
			{Reg: Y, Width: 1, Address: 0x4304},
		}}}
	}
	x := X
	table := WriteSpan{PPU: PPUWriteRun{Direct: true, Index: X, Count: 9, Writes: []PPUWrite{
		{Port: 13, Offset: 1}, {Port: 13, Offset: 255}, {Port: 14, Zero: true}, {Port: 14, Offset: 23}, {Port: 14, Offset: 42},
	}}}
	a := setup(A, 1, SegRef{Kind: Direct, Index: &x, Offset: 27})
	p, ok := ProveWrites([]WriteSpan{a, table})
	if !ok || p.Accesses != 7 || !p.PPU || !p.DMA || p.M != 1 || p.X != 0 || p.SourceChecks != 5 ||
		len(p.Bounds) != 1 || p.Bounds[0] != (BaseLimit{Direct: true, Index: X, Max: 0x1f00}) {
		t.Fatalf("unexpected proof %+v", p)
	}
	p, ok = ProveWrites([]WriteSpan{table, setup(X, 2, SegRef{Kind: AbsoluteBank, Index: &x, Offset: 0x1ffe})})
	if !ok || len(p.Bounds) != 2 || p.Bounds[1].Max != 0 || p.X != 2 {
		t.Fatalf("lost distinct index or word bound %+v", p)
	}
	trigger := setup(X, 1, SegRef{})
	trigger.Program.Writes[0].Address = 0x420b
	for name, rejected := range map[string][]WriteSpan{
		"trigger":             {trigger},
		"index changed":       {setup(X, 1, SegRef{}), table},
		"wrong width":         {setup(A, 2, SegRef{}), table},
		"word crosses mirror": {setup(A, 2, SegRef{Kind: AbsoluteBank, Offset: 0x1fff})},
		"unknown":             {{}},
		"two plans":           {{Program: a.Program, PPU: table.PPU}},
	} {
		if _, ok := ProveWrites(rejected); ok {
			t.Errorf("accepted %s", name)
		}
	}
}
