package rom

// BankWindow is the physically contiguous ROM visible through one CPU bank.
// The CPU address of Data[i] is Bank:Start+i even for mirrored banks.
type BankWindow struct {
	Bank  byte
	Start uint16
	Data  []byte
}

// Window uses the same mapping, mirroring and bounds as instruction fetches.
// It excludes WRAM and system-bank I/O and clips a partial final bank.
func (image Image) Window(bank byte) (BankWindow, bool) {
	if bank == 0x7e || bank == 0x7f {
		return BankWindow{}, false
	}
	start := uint16(0)
	offset, err := image.Offset(bank, start)
	if err != nil {
		start = 0x8000
		offset, err = image.Offset(bank, start)
	}
	if err != nil || offset >= len(image) {
		return BankWindow{}, false
	}
	end := min(len(image), offset+0x10000-int(start))
	return BankWindow{Bank: bank, Start: start, Data: image[offset:end]}, true
}

// PhysicalBanks enumerates each physical ROM bank once. Whole-image scans
// prefer full HiROM windows, leaving explicit bank queries to select mirrors.
func (image Image) PhysicalBanks() []byte {
	var count, first int
	switch image.Mapper() {
	case LoROM:
		count = min(128, (len(image)+0x7fff)/0x8000)
	case HiROM:
		first = 0xc0
		count = min(64, (len(image)+0xffff)/0x10000)
	}
	banks := make([]byte, count)
	for i := range banks {
		banks[i] = byte(first + i)
		if banks[i] == 0x7e || banks[i] == 0x7f {
			banks[i] |= 0x80
		}
	}
	return banks
}

// Contains reports whether pc addresses a byte in the bank window.
func (w BankWindow) Contains(pc uint16) bool {
	return pc >= w.Start && int(pc-w.Start) < len(w.Data)
}
