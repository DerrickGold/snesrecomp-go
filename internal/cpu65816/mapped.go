package cpu65816

import (
	"errors"
	"fmt"

	"github.com/DerrickGold/snesrecomp-go/internal/rom"
)

// ErrUnmappedOperand means that the operand wraps into bytes outside the
// immutable execution map. The caller must keep an unresolved transfer.
var ErrUnmappedOperand = errors.New("unmapped operand after program bank wrap")

// DecodeMapped fetches an instruction at an already mapped opcode offset.
// The 65816 increments PC without carrying into PB. Only an instruction
// spanning $ffff needs a gather, even if the opcode ends the ROM image.
func DecodeMapped(image rom.Image, code *rom.CodeMap, offset int, pc uint16, bank byte, m, x uint8) (*Instruction, error) {
	if offset < 0 || offset >= len(image) {
		return nil, fmt.Errorf("decode offset %d outside %d-byte input", offset, len(image))
	}
	n := int(opcodeTable[image[offset]].instructionLength(m, x))
	remain := 0x10000 - int(pc)
	if n <= remain {
		if code != nil && !code.Contiguous(image, bank, pc, offset, n) {
			return nil, fmt.Errorf("instruction at $%02X:%04X crosses mapped code boundary", bank, pc)
		}
		return Decode(image, offset, pc, bank, m, x)
	}
	if !code.Contiguous(image, bank, pc, offset, remain) {
		return nil, fmt.Errorf("instruction at $%02X:%04X crosses mapped code boundary", bank, pc)
	}
	var data [4]byte
	copy(data[:remain], image[offset:offset+remain])
	for i := remain; i < n; i++ {
		at, err := code.Offset(image, bank, pc+uint16(i))
		if err != nil || at < 0 || at >= len(image) {
			return nil, ErrUnmappedOperand
		}
		data[i] = image[at]
	}
	ins, err := Decode(data[:n], 0, pc, bank, m, x)
	if ins != nil {
		ins.WrappedFetch = true
	}
	return ins, err
}
