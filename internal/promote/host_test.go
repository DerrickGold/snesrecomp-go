package promote

import (
	"math/rand"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// touched lists the bytes an access really reaches, by the rules of the
// processor: D and the pages behind it stay in bank zero, everything else
// carries into the next bank. A pointer can be anything.
func touched(r *rand.Rand, s ir.SegRef, width int, db, d, x, y uint32) (out []uint32) {
	index := uint32(0)
	if s.Index != nil {
		index = map[ir.Reg]uint32{ir.X: x, ir.Y: y}[*s.Index]
	}
	pointer := uint32(r.Intn(0x1000000))
	if r.Intn(2) == 0 {
		near := []uint32{0x2100, 0x2140, 0x2143, 0x4210, 0x420b}[r.Intn(5)]
		pointer = uint32(r.Intn(2)<<23) | (near-index-uint32(r.Intn(3)))&0xffff
	}
	for i := uint32(0); i < uint32(width); i++ {
		switch s.Kind {
		case ir.Direct:
			out = append(out, (d+s.Offset+index+i)&0xffff)
		case ir.AbsoluteBank:
			out = append(out, (db<<16+s.Offset+index+i)&0xffffff)
		case ir.Long:
			out = append(out, (uint32(*s.Bank)<<16+s.Offset+index+i)&0xffffff)
		case ir.DPIndirect:
			out = append(out, (db<<16+pointer&0xffff+index+i)&0xffffff)
		case ir.DPIndirectX:
			out = append(out, (db<<16+pointer&0xffff+i)&0xffffff)
		case ir.StackRelativeIndirectY:
			out = append(out, (db<<16+pointer&0xffff+y+i)&0xffffff)
		case ir.DPIndirectLong:
			out = append(out, (pointer+index+i)&0xffffff)
		}
	}
	return out
}

func calls(address uint32, u use) bool {
	if address&0x400000 != 0 {
		return false
	}
	reg := address & 0xffff
	return u.reads && reg == 0x4210 || u.writes && (reg == 0x2100 || reg >= 0x2140 && reg <= 0x2143 || reg == 0x420b)
}

// An access called harmless must never reach a register with a callback, at
// any machine state that fits the facts.
func TestHarmlessAccessesMissTheHost(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	banks := []uint32{0x00, 0x01, 0x3f, 0x40, 0x6f, 0x7d, 0x7e, 0x7f, 0x80, 0xbf, 0xc0, 0xfe, 0xff}
	near := func() uint32 {
		return (uint32([]int{0x2100, 0x2140, 0x2143, 0x4210, 0x420b, 0x0000, 0x8000, 0xff00}[r.Intn(8)]) + uint32(r.Intn(9)) - 4) & 0xffff
	}
	xReg, yReg := ir.X, ir.Y
	var seen [3]int
	hits, limits := 0, 0
	for n := 0; n < 3000000; n++ {
		width := 1 + r.Intn(2)
		u := []use{{reads: true}, {writes: true}, {true, true}}[r.Intn(3)]
		iw := 1 + r.Intn(2)
		pick := func() uint32 {
			if r.Intn(2) == 0 {
				return uint32(r.Intn(0x10000)) & mask(iw)
			}
			return near() & mask(iw)
		}
		x, y := pick(), pick()
		db, d := banks[r.Intn(len(banks))], uint32(0)
		switch r.Intn(4) {
		case 0:
			d = uint32(r.Intn(0x10000))
		case 1:
			d = near() - uint32(r.Intn(0x100))&0xff
		case 2:
			d = uint32(r.Intn(directLimit/2+1)) * 2
		}
		d &= 0xffff
		f := &facts{seen: true, x: around(r, x, iw), y: around(r, y, iw)}
		switch {
		case r.Intn(3) == 0:
			f.db = base{kind: baseConst, c: db}
		case lowBank(db) && r.Intn(2) == 0:
			f.db = base{kind: baseLow}
		}
		switch {
		case r.Intn(3) == 0:
			f.d = base{kind: baseConst, c: d}
		case lowPage(d) && r.Intn(2) == 0:
			f.d = base{kind: baseLow}
		}
		s := ir.SegRef{Kind: []ir.SegKind{ir.Direct, ir.AbsoluteBank, ir.AbsoluteBank, ir.Long, ir.DPIndirect, ir.DPIndirectX, ir.StackRelativeIndirectY, ir.DPIndirectLong}[r.Intn(8)]}
		if i := r.Intn(3); i == 1 {
			s.Index = &xReg
		} else if i == 2 {
			s.Index = &yReg
		}
		index := uint32(0)
		if s.Index != nil {
			index = map[ir.Reg]uint32{ir.X: x, ir.Y: y}[*s.Index]
		}
		switch s.Kind {
		case ir.Direct:
			s.Offset = uint32(r.Intn(0x100))
		case ir.AbsoluteBank, ir.Long:
			s.Offset = uint32(r.Intn(0x10000))
			if r.Intn(2) == 0 {
				s.Offset = (near() - index) & 0xffff
			}
			bank := byte(banks[r.Intn(len(banks))])
			s.Bank = &bank
		}
		reach := f.hosts(s, width, u)
		seen[reach]++
		hit := false
		for _, at := range touched(r, s, width, db, d, x, y) {
			hit = hit || calls(at, u)
		}
		if hit {
			hits++
			if reach == hostNever {
				t.Fatalf("%v of %d at %+v is called harmless with DB=%02x D=%04x X=%04x Y=%04x, facts %+v", u, width, s, db, d, x, y, *f)
			}
		}
		// The index guard promises the same outside its range, and needs all of it.
		if s.Index == nil || s.Kind != ir.AbsoluteBank && s.Kind != ir.Long {
			continue
		}
		moved := uint32(r.Intn(4))
		g, ok := f.hostGap(s, width, u, moved)
		if !ok {
			continue
		}
		limits++
		for _, v := range []uint32{0, g.lo - 1, g.hi + 1, 0xffff, uint32(r.Intn(0x10000))} {
			if v > 0xffff || v >= g.lo && v <= g.hi {
				continue
			}
			at := (v + moved) & 0xffff
			for _, a := range touched(r, s, width, db, d, at, at) {
				if calls(a, u) {
					t.Fatalf("%v of %d at %+v reaches $%06x with an index of %04x, which is outside of %+v", u, width, s, a, v, g)
				}
			}
		}
		for _, v := range []uint32{g.lo, g.hi} {
			if v+moved >= 0xffff || f.db.kind == baseConst || s.Kind != ir.AbsoluteBank {
				continue
			}
			found := false
			for _, bank := range []uint32{0x00, 0x3f, 0x7f} { // whichever has registers where it gets to
				for _, a := range touched(r, s, width, bank, d, v+moved, v+moved) {
					found = found || calls(a, u)
				}
			}
			if !found {
				t.Fatalf("%v of %d at %+v reaches nothing with an index of %04x, the end of %+v", u, width, s, v, g)
			}
		}
	}
	if hits < 100000 || limits < 100000 || seen[hostNever] < 100000 || seen[hostAlways] < 1000 {
		t.Errorf("the test says little: %d hits, %d ranges, %v", hits, limits, seen)
	}
	t.Logf("%d accesses of %v reach a callback, %d index ranges", hits, seen, limits)
}

// The runtime has its own list of the registers.
func TestHostRegistersMatchTheRuntime(t *testing.T) {
	text, err := os.ReadFile(filepath.Join("..", "..", "runtime", "include", "snesrecomp", "game", "promoted.h"))
	if err != nil {
		t.Fatal(err)
	}
	value := map[string]uint32{}
	for _, m := range regexp.MustCompile(`(SR_HOST_[A-Z_]+) = (0x[0-9a-f]+|\d+)`).FindAllStringSubmatch(string(text), -1) {
		v, err := strconv.ParseUint(m[2], 0, 32)
		if err != nil {
			t.Fatal(err)
		}
		value[m[1]] = uint32(v)
	}
	one := func(name string, sometimes bool) span { return span{value[name], value[name], sometimes} }
	ports := span{value["SR_HOST_PORTS"], value["SR_HOST_PORTS"] + value["SR_HOST_PORT_COUNT"] - 1, false}
	if len(value) != 5 || len(hostReads) != 1 || hostReads[0] != one("SR_HOST_RDNMI", false) || len(hostWrites) != 3 ||
		hostWrites[0] != one("SR_HOST_INIDISP", false) || hostWrites[1] != ports || hostWrites[2] != one("SR_HOST_MDMAEN", true) {
		t.Errorf("the planner has %+v and %+v, the runtime %v", hostReads, hostWrites, value)
	}
}
