package cpu65816

import (
	"reflect"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/rom"
)

// Compare the fetch, including relative targets, with an independent byte
// stream in execution order. The two parts occupy unrelated ROM offsets.
func TestProgramBankWrapEveryOpcode(t *testing.T) {
	image := make(rom.Image, 0x8000)
	high := rom.Relocation{Source: 0x8100, Destination: 0x7efffc, Length: 4}
	low := rom.Relocation{Source: 0x8200, Destination: 0x7e0000, Length: 3}
	mapped, err := rom.NewCodeMap(image, false, []rom.Relocation{high, low})
	if err != nil {
		t.Fatal(err)
	}
	missing, err := rom.NewCodeMap(image, false, []rom.Relocation{high})
	if err != nil {
		t.Fatal(err)
	}
	for remaining := 1; remaining <= 4; remaining++ {
		pc := uint16(65536 - remaining)
		offset := 0x104 - remaining
		for op := range 256 {
			stream := []byte{byte(op), 0xc7, 0x83, 0x4f}
			copy(image[offset:0x104], stream[:remaining])
			copy(image[0x200:], stream[remaining:])
			for mx := uint8(0); mx < 4; mx++ {
				want, err := Decode(stream, 0, pc, 0x7e, mx>>1, mx&1)
				if err != nil || want == nil {
					t.Fatalf("opcode %02x: %v", op, err)
				}
				want.WrappedFetch = int(want.Length) > remaining
				got, err := DecodeMapped(image, mapped, offset, pc, 0x7e, mx>>1, mx&1)
				if err != nil || !reflect.DeepEqual(got, want) {
					t.Fatalf("%04x opcode %02x mx=%d mapped: got %+v err=%v want %+v", pc, op, mx, got, err, want)
				}
				got, err = DecodeMapped(image, missing, offset, pc, 0x7e, mx>>1, mx&1)
				if want.WrappedFetch {
					if got != nil || err != ErrUnmappedOperand {
						t.Fatalf("%04x opcode %02x mx=%d missing: got %+v err=%v", pc, op, mx, got, err)
					}
				} else if err != nil || !reflect.DeepEqual(got, want) {
					t.Fatalf("%04x opcode %02x mx=%d in bank: got %+v err=%v want %+v", pc, op, mx, got, err, want)
				}
			}
		}
	}
}
