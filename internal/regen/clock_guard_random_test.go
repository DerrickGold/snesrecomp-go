package regen

import (
	"math/rand"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// Evaluate the emitted predicate on entry values, before any guest writes.
func admitsClockGuard(g ir.ClockGuard, a, x, y, d, db int) bool {
	if g.Inputs == 0 || g.Inputs&ir.ClockDB != 0 && db&0x7f >= 0x40 {
		return false
	}
	sum := 0
	for _, reg := range [...]struct {
		flag  uint8
		value int
	}{{ir.ClockA, a}, {ir.ClockX, x}, {ir.ClockY, y}, {ir.ClockD, d}} {
		if g.Inputs&reg.flag != 0 {
			sum += reg.value
		}
	}
	return sum <= int(g.Limit)
}

// Check actual bus bytes independently of the decoder's range analysis.
// Only the stock CPU's synchronous math ports are exempt, in one direction.
func clockDeviceByte(addr, width int, write bool) int {
	for i := range width {
		at := (addr + i) & 0xffffff
		bank, off := at>>16, at&0xffff
		if bank >= 0x70 && bank <= 0x7d {
			return at
		}
		if bank&0x7f >= 0x40 || off < 0x2000 || off >= 0x8000 {
			continue
		}
		if write && off >= 0x4202 && off <= 0x4206 || !write && off >= 0x4214 && off <= 0x4217 {
			continue
		}
		return at
	}
	return -1
}

func TestClockGuardRandom(t *testing.T) {
	rng := rand.New(rand.NewSource(65816))
	choose := func(v ...int) int { return v[rng.Intn(len(v))] }
	value := func() int {
		return choose(0, 1, 0xff, 0x100, 0x219, 0x1ffe, 0x1fff, 0x2000, 0x2118, 0xffff, rng.Intn(65536))
	}
	mask := [...]int{0, 0xff, 0xffff}
	const pc = 0x8000
	for mx := uint8(0); mx < 4; mx++ {
		var static, guarded, rejected int
		for range 2048 {
			// MVN/MVP can leave both live indexes above $ff even with X=1.
			// D and DB obey the coarse contract. Only long operands may
			// explicitly address banks mapped to cartridge devices.
			a0, x0, y0 := value(), value(), value()
			d := choose(0, 1, 0x1e00, 0x1eff, rng.Intn(0x1f00))
			db := choose(0, 0x3f, 0x7e, 0x80, 0xbf)
			a, x, y := a0, x0, y0
			aw, iw := 2-int(mx>>1), 2-int(mx&1)
			var code []byte
			emit := func(op byte, operand, size int) {
				code = append(code, op)
				for range size {
					code = append(code, byte(operand))
					operand >>= 8
				}
			}

			// Execute the prefix as we generate it. Narrow A writes preserve B.
			for range rng.Intn(5) {
				v := value()
				switch rng.Intn(10) {
				case 0: // LDX
					emit(0xa2, v, iw)
					x = v & mask[iw]
				case 1: // AND
					emit(0x29, v, aw)
					a &= v | ^mask[aw]
				case 2: // TAX
					code = append(code, 0xaa)
					x = a & mask[iw]
				case 3: // TAY
					code = append(code, 0xa8)
					y = a & mask[iw]
				case 4: // TXA
					code = append(code, 0x8a)
					a = a&^mask[aw] | x&mask[aw]
				case 5: // TYX
					code = append(code, 0xbb)
					x = y & mask[iw]
				case 6: // INX
					code = append(code, 0xe8)
					x = (x + 1) & mask[iw]
				case 7: // DEX
					code = append(code, 0xca)
					x = (x - 1) & mask[iw]
				case 8: // SEP
					code = append(code, 0xe2, 0x10)
					iw, x, y = 1, x&0xff, y&0xff
				case 9: // REP
					code = append(code, 0xc2, 0x30)
					aw, iw = 2, 2
				}
			}

			// Stores and compares preserve the registers for the next access.
			device := -1
			for range 1 + rng.Intn(2) {
				off := choose(value(), 0x1f00, 0x8000, 0xf000, 0xfffe, 0xffff)
				bank := choose(db, 0x6f, 0x70, 0x7d, 0x7f, 0xff)
				addr, width, write := 0, aw, true
				switch rng.Intn(8) {
				case 0: // STA dp,X
					emit(0x95, off, 1)
					addr = (d + (off & 0xff) + x) & 0xffff
				case 1: // STX dp,Y
					emit(0x96, off, 1)
					addr, width = (d+(off&0xff)+y)&0xffff, iw
				case 2: // STA abs,X
					emit(0x9d, off, 2)
					addr = (db << 16) + off + x
				case 3: // CMP abs,Y
					emit(0xd9, off, 2)
					addr, write = (db<<16)+off+y, false
				case 4: // STA long,X
					emit(0x9f, bank<<16|off, 3)
					addr = (bank << 16) + off + x
				case 5: // CMP long
					emit(0xcf, bank<<16|off, 3)
					addr, write = (bank<<16)+off, false
				case 6: // STA abs
					off = choose(0x4201, 0x4202, 0x4206, 0x4214)
					emit(0x8d, off, 2)
					addr = (db << 16) + off
				case 7: // CMP abs
					off = choose(0x4202, 0x4213, 0x4214, 0x4217)
					emit(0xcd, off, 2)
					addr, write = (db<<16)+off, false
				}
				if device < 0 {
					device = clockDeviceByte(addr, width, write)
				}
			}

			row := guardRow(t, pc, mx, append(code, 0x60)...)
			tags, guards := map[uint32]uint8{}, map[uint32]ir.ClockGuard{}
			priceCoarse([]clockBlock{row}, map[uint32]bool{pc: true}, tags, guards, nil)
			tag, g := tags[pc], guards[pc]
			if tag == 0 {
				t.Fatalf("missing price for % x", code)
			}
			if tag&coarseExact != 0 && !admitsClockGuard(g, a0, x0, y0, d, db) {
				if device >= 0 && (g.Inputs&ir.ClockX != 0 && x0 > 255 || g.Inputs&ir.ClockY != 0 && y0 > 255) {
					rejected++
				}
				continue
			}
			if tag&coarseExact != 0 {
				guarded++
			} else if row.device {
				static++
			}
			if device >= 0 {
				t.Fatalf("MX=%d code=% x A=%04x X=%04x Y=%04x D=%04x DB=%02x tag=%02x guard=%+v admitted device $%06x",
					mx, code, a0, x0, y0, d, db, tag, g, device)
			}
		}
		if static == 0 || guarded == 0 || rejected == 0 {
			t.Fatalf("MX=%d static=%d guarded=%d rejected device accesses with full indexes=%d", mx, static, guarded, rejected)
		}
	}
}
