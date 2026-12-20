package rom

import "testing"

func TestSuperFXCPUWindows(t *testing.T) {
	data := make(Image, 0x40000)
	data[0x7fd5], data[0x7fd6], data[0x7fde], data[0x7fdf] = 0x20, 0x13, 0xff, 0xff
	if _, err := NewCodeMap(data, false, nil); err == nil {
		t.Fatal("board support must be explicit")
	}
	m, err := NewCodeMap(data, true, []Relocation{
		{0x018000, 0x7e3100, 0x30},
		{0x40eeee, 0x000100, 0x10},
	})
	if err != nil {
		t.Fatal(err)
	}
	for pc, want := range map[uint32]bool{
		0x7e30ff: false, 0x7e3100: true, 0x7e312f: true, 0x7e3130: false,
		0x00010f: true, 0x7e010f: false, 0x018000: false, 0x40eeee: false,
	} {
		if m.Relocated(pc) != want {
			t.Errorf("relocated %06x expected %t", pc, want)
		}
	}
	for pc, want := range map[uint32]int{
		0x008000: 0, 0x838001: 0x18001, 0x808123: 0x123,
		0x400010: 0x10, 0x41abba: 0x1abba, 0xc2abba: 0x2abba,
		0x5f8000: 0x38000, 0x7e3100: 0x8000, 0x7e312f: 0x802f, 0x00010f: 0xeefd,
	} {
		if got, err := m.Offset(data, byte(pc>>16), uint16(pc)); err != nil || got != want {
			t.Errorf("%06x got %06x, %v, want %06x", pc, got, err, want)
		}
	}
	for _, pc := range []uint32{0x0000ff, 0x000110, 0x003030, 0x006000, 0x7e3130, 0x7effff, 0x70a000, 0xf18000, 0x600000, 0x7f3100} {
		if m.ValidTarget(pc) {
			t.Errorf("%06x is not code", pc)
		}
	}
	if m.Contiguous(data, 0x7e, 0x312f, 0x802f, 2) {
		t.Error("word crosses copy boundary")
	}
	if data.IsROM(0x7e, 0x3100) || data.Chip() != SuperFX {
		t.Fatal("relocation leaked to ordinary data reads")
	}
	for _, chip := range []byte{0, 3, 0x14, 0x15, 0x1a} {
		data[0x7fd6] = chip
		if _, err := NewCodeMap(data, true, nil); err == nil {
			t.Errorf("accepted board %02x", chip)
		}
	}
}

func TestCodeRelocationBounds(t *testing.T) {
	data := make(Image, 0x8000)
	for _, rr := range [][]Relocation{
		{{0x008000, 0x7e1000, 0}},
		{{0x018000, 0x7e1000, 1}},
		{{0x008000, 0x7effff, 2}},
		{{0x00ffff, 0x000100, 2}},
		{{0x008000, 0x801fff, 2}},
		{{0x008000, 0x402000, 1}},
		{{0x008000, 0x002100, 1}},
		{{0x008000, 0x708000, 1}},
		{{0x7e8000, 0x7e8000, 1}},
		{{0x008000, 0x7e1000, 4}, {0x008100, 0x7e1003, 2}},
		{{0x008000, 0x000100, 4}, {0x008100, 0x7e0101, 2}},
	} {
		if _, err := NewCodeMap(data, false, rr); err == nil {
			t.Errorf("accepted invalid mapping %+v", rr)
		}
	}
	if _, err := NewCodeMap(data, false, []Relocation{{0x008000, 0x7f8000, 0x8000}}); err != nil {
		t.Fatal(err)
	}
}

func TestContiguousProgramBankEnd(t *testing.T) {
	image := make(Image, 0x10000)
	var code *CodeMap
	// The image has a physical neighbor, but the CPU wraps to $00:0000.
	if !code.Contiguous(image, 0, 0xfffe, 0x7ffe, 2) || !code.Contiguous(image, 0, 0xffff, 0x7fff, 1) {
		t.Fatal("lost bytes ending exactly at the bank limit")
	}
	if code.Contiguous(image, 0, 0xffff, 0x7fff, 2) || code.Contiguous(image, 0, 0xfffe, 0x7ffe, 3) {
		t.Fatal("physical adjacency cannot cross a program bank")
	}
}
