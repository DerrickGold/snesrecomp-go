package ir

import "testing"

func TestPackedAddressRejectsUnsafeForms(t *testing.T) {
	base := SegRef{Kind: Direct}
	read := Read{Seg: base, Width: 1}
	bank := byte(2)
	for _, ops := range [][]Op{
		{}, {read, read}, {read, Goto{}}, {Read{Seg: base, Width: 1, SitePC: 1}},
		{Read{Seg: base, Width: 1, SiteParameter: &Parameter{}}},
		{Write{Seg: SegRef{Kind: WorkRAM}, Width: 1}},
		{Write{Seg: SegRef{Kind: Direct, Bank: &bank}, Width: 1}},
		{Write{Seg: SegRef{Kind: Direct, Offset: 256}, Width: 1}},
		{Read{Seg: SegRef{Kind: AbsoluteBank, AddressParameter: &Parameter{}}, Width: 2}},
		{Read{Seg: SegRef{Kind: AbsoluteBank, Offset: 65536}, Width: 2}},
	} {
		if _, _, ok := PackedAddress(ops); ok {
			t.Fatalf("accepted %+v", ops)
		}
	}
}
