package gsu

import (
	"bytes"
	"strings"
	"testing"
)

func TestIndexedWordPairs(t *testing.T) {
	for _, c := range []struct {
		name          string
		ops           []byte
		pairs, copies int
	}{
		{"copy", []byte{0x41, 0x32, 0xd1, 0xd1, 0xd2, 0xd2, 0x41, 0x32}, 1, 1},
		{"reverse updates", []byte{0x41, 0x32, 0xd2, 0xd2, 0xd1, 0xd1, 0x41, 0x32, 0x90}, 2, 2},
		{"math", []byte{0x41, 0xd1, 0xd1, 0x52, 0x41}, 1, 0},
		{"odd stride", []byte{0x41, 0xd1, 0x41}, 0, 0},
		{"same address reg", []byte{0x41, 0x31, 0xd1, 0xd1, 0xd1, 0xd1, 0x41, 0x31}, 0, 0},
		{"address changes", []byte{0x11, 0x41, 0xd1, 0xd1, 0x41}, 0, 0},
		{"aliased multiplier", []byte{0x44, 0xd4, 0xd4, 0x3d, 0x9f, 0x44}, 0, 0},
		{"q15 destination", []byte{0x43, 0xd3, 0xd3, 0x9f, 0x13, 0x04, 0x43}, 0, 0},
		{"intervening store", []byte{0x41, 0x32, 0xd1, 0xd1, 0x41}, 0, 0},
		{"byte", []byte{0x3d, 0x41, 0xd1, 0xd1, 0x41}, 0, 0},
		{"callback", []byte{0x41, 0xd1, 0xd1, 0xde, 0x41}, 0, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			rom := make([]byte, 32768)
			copy(rom, c.ops)
			p, err := Compile(rom, []uint32{0x8000}, 64)
			if err != nil {
				t.Fatal(err)
			}
			if p.Report.WordPairs != c.pairs || p.Report.WordCopies != c.copies {
				t.Fatalf("got %d pairs (%d copies)", p.Report.WordPairs, p.Report.WordCopies)
			}
			var out bytes.Buffer
			if err := p.Emit(&out); err != nil {
				t.Fatal(err)
			}
			if strings.Count(out.String(), "= fx_ram_read_pair(") != c.pairs-c.copies || strings.Count(out.String(), "= fx_ram_copy_pair(") != c.copies {
				t.Fatal("missing generated word helper")
			}
			if c.pairs == 0 {
				return
			}
			for j := range c.ops {
				cut, err := Compile(rom, []uint32{0x8000}, 64, 0x8000+uint32(j))
				if err != nil {
					t.Fatal(err)
				}
				if cut.Report.WordPairs != 0 && c.ops[j] != 0x90 {
					t.Errorf("pair executed across hook %d", j)
				}
			}
		})
	}
}
