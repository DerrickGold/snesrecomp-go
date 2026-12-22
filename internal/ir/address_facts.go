package ir

// SystemBank reports a CPU bank whose lower half has the low work RAM
// mirror and the hardware registers, independently of the cartridge.
func SystemBank(bank byte) bool { return bank&0x40 == 0 }

// WorkRAMWindow is the start of one CPU bank in the 128 KiB work RAM array.
// Limit is the first physical byte behind everything an access may touch,
// including the carry of an index. $7E runs into $7F, while $7F and the low
// mirror end where the bus continues with something else.
type WorkRAMWindow struct{ Base, Limit uint32 }

const (
	WorkRAMSize   = 0x20000
	LowMirrorSize = 0x2000
)

// WorkRAMBank maps a constant bank. It says nothing about an observer, a
// dynamic DB or an address that wraps, which remain the caller's proof.
func WorkRAMBank(bank byte) (WorkRAMWindow, bool) {
	switch {
	case bank == 0x7e:
		return WorkRAMWindow{0, WorkRAMSize}, true
	case bank == 0x7f:
		return WorkRAMWindow{0x10000, WorkRAMSize}, true
	case SystemBank(bank):
		return WorkRAMWindow{0, LowMirrorSize}, true
	}
	return WorkRAMWindow{}, false
}

// Full says that every address of the bank is work RAM.
func (w WorkRAMWindow) Full() bool { return w.Limit == WorkRAMSize }

// Low says that $0000-$1FFF of the bank are the low 8 KiB, which all system
// banks share. The two ends of the stack and the direct page are there.
func (w WorkRAMWindow) Low() bool { return w.Limit != 0 && w.Base == 0 }

// Address translates the first byte of an access. The caller must still
// check its last byte against Limit.
func (w WorkRAMWindow) Address(offset uint32) (uint32, bool) {
	return w.Base + offset, offset <= 0xffff && w.Base+offset < w.Limit
}

// FullWorkRAMBank accepts $7E and $7F only.
func FullWorkRAMBank(bank byte) (WorkRAMWindow, bool) {
	w, ok := WorkRAMBank(bank)
	return w, ok && w.Full()
}
