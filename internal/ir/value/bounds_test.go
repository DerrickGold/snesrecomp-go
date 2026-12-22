package value

import "testing"

// Split a word into its bytes and put it back together, at byte borders and
// with every kind of partial knowledge about either half.
func TestWordAndItsBytes(t *testing.T) {
	bytes := []Bounds{Below(1), Exactly(0), Exactly(0x7f), Exactly(0xff), {Min: 3, Max: 9}, {Min: 0xf0, Max: 0xff},
		{Max: 0xfe, Bits: 1}, {Min: 1, Max: 0xf9, Bits: 3, Rem: 1}, {Max: 0xff, Gap: Gap{0x40, 0xc0}}}
	for _, hi := range bytes {
		for _, lo := range bytes {
			w := Word(hi, lo)
			if hi.Known() && lo.Known() != w.Known() {
				t.Fatalf("%+v and %+v gave %+v", hi, lo, w)
			}
			for h := range uint32(256) {
				if !hi.Contains(h) {
					continue
				}
				for l := range uint32(256) {
					if lo.Contains(l) && !w.Contains(h<<8|l) {
						t.Fatalf("%+v and %+v gave %+v without %02x%02x", hi, lo, w, h, l)
					}
				}
			}
			if h, l := w.High(), w.Low(); h.Min != hi.Min || h.Max != hi.Max || l.Bits < lo.Bits || l.Rem&(1<<lo.Bits-1) != lo.Rem {
				t.Fatalf("%+v split into %+v and %+v, from %+v and %+v", w, h, l, hi, lo)
			}
		}
	}
	if Word(Below(2), Exactly(1)) != Below(2) || Word(Exactly(1), Below(2)) != Below(2) {
		t.Fatal("took a word for a byte")
	}
	for _, b := range []Bounds{Below(2), {Min: 0x1ff, Max: 0x200}, {Min: 0x1200, Max: 0x12ff}, {Min: 0x100, Max: 0x4000, Bits: 4, Rem: 2}} {
		for v := range uint32(65536) {
			if b.Contains(v) && (!b.High().Contains(v>>8) || !b.Low().Contains(v&0xff)) {
				t.Fatalf("%x in %+v is outside %+v or %+v", v, b, b.High(), b.Low())
			}
		}
	}
}
