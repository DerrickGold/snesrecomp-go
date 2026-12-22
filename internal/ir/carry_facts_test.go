package ir

import (
	"math/rand"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/ir/value"
)

// adc is the binary adder of the processor. SBC adds the complement.
func adc(kind AluKind, a, b, carry, mask uint32) uint32 {
	if kind == Sub {
		b = ^b & mask
	}
	return (a + b + carry) & mask
}

func TestModularCarryAndDisplacement(t *testing.T) {
	for _, kind := range []AluKind{Add, Sub} {
		for _, k := range []uint32{0, 1, 7, 0x7f, 0x80, 0xff, 0x100, 0x7fff, 0x8000, 0xffff} {
			for width := 1; width <= 2; width++ {
				mask := value.Mask(width)
				f := ImmediateFact{Literal: ConstI{Value: k & mask, Width: width}, ALU: Alu{Kind: kind, Width: width}}
				for carry := range 2 {
					step, ok := f.Displacement(carry)
					plain, _ := ModularCarry(kind)
					if ok != (carry == plain) {
						t.Fatalf("%s with carry %d: %v", kind, carry, ok)
					}
					for a := uint32(0); ok && a <= mask; a += 1 + mask>>8 {
						got := adc(kind, a, k&mask, uint32(carry), mask)
						want := a + k
						if kind == Sub {
							want = a - k
						}
						if got != want&mask || got != uint32(int(a)+step)&mask {
							t.Fatalf("%s #%x at width %d: %x became %x, step %d", kind, k&mask, width, a, got, step)
						}
					}
				}
			}
		}
	}
	for _, kind := range []AluKind{And, Or, Xor, Compare, "rol"} {
		if _, ok := ModularCarry(kind); ok {
			t.Errorf("%s has no carry input", kind)
		}
	}
}

// A clear bit is a proof. Unknown operands and carries must keep their bits.
func TestPossibleBitsCoverTheResult(t *testing.T) {
	r := rand.New(rand.NewSource(2))
	for range 400000 {
		width := 1 + r.Intn(2)
		mask := value.Mask(width)
		pick := func() (uint32, value.Possible) {
			v := uint32(r.Intn(0x10000)) >> r.Intn(16) & mask
			return v, value.Possible(v | uint32(r.Intn(0x10000)>>r.Intn(16)))
		}
		a, pa := pick()
		b, pb := pick()
		carry := uint32(r.Intn(2))
		for kind, got := range map[AluKind]uint32{And: a & b, Or: a | b, Xor: a ^ b, Add: adc(Add, a, b, carry, mask), Sub: adc(Sub, a, b, carry, mask)} {
			if p := PossibleBits(kind, width, pa, pb, false); got&^uint32(p) != 0 {
				t.Fatalf("%x %s %x at width %d is %x, outside %x", a, kind, b, width, got, p)
			}
		}
		n := 1 + r.Intn(8*width)
		for kind, got := range map[ShiftKind]uint32{LSR: a >> n, ASL: a << n & mask, ROL: (a<<n | carry<<(n-1)) & mask} {
			if p := PossibleShift(kind, width, n, pa); got&^uint32(p) != 0 {
				t.Fatalf("%x %s %d at width %d is %x, outside %x", a, kind, n, width, got, p)
			}
		}
	}
	// $05 + $05 is $10 in decimal mode, which has a bit no binary sum has.
	if p := PossibleBits(Add, 1, 5, 5, true); p&0x10 == 0 {
		t.Errorf("decimal sum outside %x", p)
	}
}
