package ir

import (
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/ir/value"
)

func TestStackEffects(t *testing.T) {
	for m := range uint8(2) {
		for x := range uint8(2) {
			a, i := 2-int(m), 2-int(x)
			for _, c := range []struct {
				op    Op
				width int
				pull  bool
			}{
				{PushReg{Reg: A}, a, false}, {PullReg{Reg: A}, a, true}, {PushReg{Reg: X}, i, false}, {PullReg{Reg: Y}, i, true},
				{PushReg{Reg: P}, 1, false}, {PullReg{Reg: P}, 1, true}, {PushReg{Reg: PB}, 1, false},
				{PushReg{Reg: DB}, 1, false}, {PullReg{Reg: DB}, 1, true}, {PushReg{Reg: D}, 2, false}, {PullReg{Reg: D}, 2, true},
				{PushEffectiveAddress{}, 2, false}, {Push{Width: 1}, 1, false}, {Pull{Width: 2}, 2, true},
				{Call{}, 2, false}, {Call{Long: true}, 3, false}, {Return{}, 2, true}, {Return{Long: true}, 3, true},
				{Return{Interrupt: true}, 4, true}, {Break{}, 4, false},
			} {
				if s, ok := StackEffect(c.op, m, x); !ok || s.Width != c.width || s.Pull != c.pull {
					t.Fatalf("%T%+v at %d%d: %+v %v", c.op, c.op, m, x, s, ok)
				}
			}
		}
	}
	// Direction is a fact without the mode, the width is not.
	if s, ok := StackEffect(PullReg{Reg: A}, unknownMode, 0); !ok || !s.Pull || s.Width != 0 {
		t.Fatalf("%+v %v", s, ok)
	}
	if _, ok := StackFacts([]Op{PullReg{Reg: A}}); ok {
		t.Fatal("took a dynamic pull for a byte or a word")
	}
	one := uint8(1)
	if s, ok := StackFacts([]Op{PushReg{Reg: X, StaticX: &one}}); !ok || s.Width != 1 {
		t.Fatalf("%+v %v", s, ok)
	}
	// A pointer to an operation is not one, and neither is PLK.
	call := Call{}
	for _, op := range []Op{&call, PullReg{Reg: PB}, PushReg{Reg: S}, Transfer{Source: X, Destination: S}, Read{}, Nop{}} {
		if s, ok := StackEffect(op, 0, 0); ok {
			t.Fatalf("%T%+v moves %+v", op, op, s)
		}
	}
}

func TestReturnFramesStayInTheirBank(t *testing.T) {
	for _, c := range []struct {
		pc          uint32
		long        bool
		word        uint16
		bytes       int
		pushed, end uint32
	}{
		{0x018000, false, 0x8002, 2, 0, 0x018003},
		{0x018000, true, 0x8003, 3, 0, 0x018004},
		{0x02fffd, false, 0xffff, 2, 0, 0x020000},
		{0x02fffe, false, 0x0000, 2, 0, 0x020001},
		{0xc0fffc, true, 0xffff, 3, 0, 0xc00000},
	} {
		f := CallFrameAt(c.pc, c.long)
		if f.Word != c.word || f.Bytes != c.bytes || f.Bank != byte(c.pc>>16) || f.Target() != c.end {
			t.Fatalf("%06x: %+v returns to %06x", c.pc, f, f.Target())
		}
		push, _ := StackEffect(Call{Long: c.long}, 0, 0)
		pull, _ := StackEffect(Return{Long: c.long}, 1, 1)
		if push.Width != f.Bytes || pull.Width != f.Bytes {
			t.Fatal("a call and its return move different frames")
		}
	}
	if PushedByte(2, 0) != 1 || PushedByte(2, 1) != 0 || PushedByte(1, 0) != 0 {
		t.Fatal("a word goes on the stack high byte first")
	}
}

// Compare the window with the bus at every bank, on both sides of its end.
func TestWorkRAMBanks(t *testing.T) {
	physical := func(address uint32) (uint32, bool) {
		bank, offset := address>>16&0xff, address&0xffff
		switch {
		case bank == 0x7e, bank == 0x7f:
			return (bank-0x7e)<<16 | offset, true
		case (bank < 0x40 || bank >= 0x80 && bank < 0xc0) && offset < 0x2000:
			return offset, true
		}
		return 0, false
	}
	for bank := range uint32(256) {
		w, ok := WorkRAMBank(byte(bank))
		if _, full := FullWorkRAMBank(byte(bank)); full != (bank == 0x7e || bank == 0x7f) || full && !ok {
			t.Fatalf("bank %02x: full %v", bank, full)
		}
		if ok != (w.Full() || SystemBank(byte(bank))) {
			t.Fatalf("bank %02x: %+v %v", bank, w, ok)
		}
		for _, offset := range []uint32{0, 1, 0x1fff, 0x2000, 0x2100, 0x7fff, 0x8000, 0xffff} {
			want, ram := physical(bank<<16 | offset)
			got, in := w.Address(offset)
			if in != ram || ram && got != want {
				t.Fatalf("%02x:%04x is %x %v, window says %x %v", bank, offset, want, ram, got, in)
			}
			// Whatever starts inside and ends before the limit stays the same
			// contiguous memory, also when it carries out of the bank.
			for last := offset; in && w.Base+last < w.Limit && last < offset+3; last++ {
				if at, ram := physical(bank<<16 + last); !ram || at != w.Base+last {
					t.Fatalf("%02x:%04x+%d leaves the window", bank, offset, last-offset)
				}
			}
		}
		if low, ram := physical(bank << 16); w.Low() != (ram && low == 0) {
			t.Fatalf("bank %02x: low mirror %v", bank, w.Low())
		}
	}
}

func TestBaseChanges(t *testing.T) {
	one := byte(0x10)
	for _, c := range []struct {
		op   Op
		want BaseChanges
	}{
		{PullReg{Reg: DB}, BaseChanges{Pull: true, DataBank: true}},
		{PullReg{Reg: D}, BaseChanges{Pull: true, DirectPage: true}},
		{PullReg{Reg: P}, BaseChanges{Pull: true}},
		{PushReg{Reg: DB}, BaseChanges{}},
		{PushReg{Reg: D}, BaseChanges{}},
		{Transfer{Source: A, Destination: D}, BaseChanges{Transfer: true, DirectPage: true}},
		{Transfer{Source: X, Destination: S}, BaseChanges{Transfer: true, StackPointer: true}},
		{Transfer{Source: A, Destination: S}, BaseChanges{Transfer: true, StackPointer: true}},
		{Transfer{Source: D, Destination: A}, BaseChanges{Transfer: true}},
		{WriteReg{Reg: DB}, BaseChanges{DataBank: true}},
		{WriteReg{Reg: D}, BaseChanges{DirectPage: true}},
		{WriteReg{Reg: S}, BaseChanges{StackPointer: true}},
		{BlockMove{}, BaseChanges{Barrier: true, DataBank: true}},
		{Break{}, BaseChanges{Barrier: true}},
		{SepFlags{Mask: one}, BaseChanges{NarrowIndex: true}},
		{RepFlags{Mask: one}, BaseChanges{}},
		{Write{}, BaseChanges{}},
	} {
		if got := AddressChanges(c.op); got != c.want {
			t.Errorf("%T%+v: %+v, want %+v", c.op, c.op, got, c.want)
		}
	}
}

func TestImplicitReadsAndPointers(t *testing.T) {
	x, y := X, Y
	if s, w, ok := ImplicitRead(PushEffectiveAddress{Seg: SegRef{Kind: DPIndirect, Offset: 0x12}}); !ok || w != 2 || s.Kind != Direct || s.Offset != 0x12 || s.Index != nil {
		t.Fatalf("PEI reads %+v %d %v", s, w, ok)
	}
	// PEA and PER push a constant. An explicit operand is not implicit.
	for _, op := range []Op{PushEffectiveAddress{Seg: SegRef{Kind: AbsoluteBank, Offset: 0x1234}}, Read{Seg: SegRef{Kind: DPIndirect}, Width: 2}, PushReg{Reg: D}} {
		if s, _, ok := ImplicitRead(op); ok {
			t.Fatalf("%T%+v reads %+v", op, op, s)
		}
	}
	for _, c := range []struct {
		from  SegRef
		kind  SegKind
		index *Reg
	}{
		{SegRef{Kind: DPIndirect, Offset: 4, Index: &y}, Direct, nil},
		{SegRef{Kind: DPIndirectLong, Offset: 4, Index: &y}, Direct, nil},
		{SegRef{Kind: DPIndirectX, Offset: 4}, Direct, &x},
		{SegRef{Kind: StackRelativeIndirectY, Offset: 4}, Stack, nil},
	} {
		p, ok := IndirectPointer(c.from)
		if !ok || p.Kind != c.kind || p.Offset != 4 || (p.Index == nil) != (c.index == nil) || p.Index != nil && *p.Index != *c.index {
			t.Fatalf("%+v keeps its pointer in %+v", c.from, p)
		}
	}
	for _, k := range []SegKind{WorkRAM, Direct, AbsoluteBank, Long, Stack, AbsoluteIndirect, AbsoluteIndirectLong, AbsoluteIndirectX} {
		if _, ok := IndirectPointer(SegRef{Kind: k}); ok {
			t.Fatalf("%s has no data pointer", k)
		}
	}
}

// The packed N and Z are a separate definition from the live mirrors.
func TestPackedStatusWriters(t *testing.T) {
	for _, op := range registerOps(0) {
		_, def := liveEffects(op)
		// CLC, SEC and CLV write one packed bit each, never N together with Z.
		packed := def&(statePN|statePZ) == statePN|statePZ
		if _, stack := op.(PullReg); stack {
			continue // a bus operation here, with its own effect in a region
		}
		if e, ok := scalarEffects(op); !ok || e.bus || e.modifyMemory {
			continue
		}
		if _, store := op.(Write); store {
			continue
		}
		if packed != ReplacesPackedNZ(op) {
			t.Fatalf("%T%+v: packed %v", op, op, packed)
		}
		if packed && def&(ChangedN|ChangedZ) != ChangedN|ChangedZ {
			t.Fatalf("%T%+v writes P without the mirrors", op, op)
		}
	}
	if !ReplacesPackedNZ(SetNZ{}) || !ReplacesPackedNZ(Transfer{Source: A, Destination: X}) || ReplacesPackedNZ(Alu{Kind: And}) || ReplacesPackedNZ(IncReg{Reg: X}) {
		t.Fatal("wrong writers of packed N and Z")
	}
}

// A return pulls the word before its target, and the two rules undo each
// other at every address of a bank.
func TestReturnWordInvertsTheTarget(t *testing.T) {
	for _, bank := range []byte{0x00, 0x7f, 0x80, 0xff} {
		for word := range uint32(0x10000) {
			target := ReturnTarget(bank, uint16(word))
			if target>>16 != uint32(bank) || ReturnWord(target) != uint16(word) {
				t.Fatalf("%02x:%04x returns to %06x and needs %04x", bank, word, target, ReturnWord(target))
			}
		}
	}
	if ReturnWord(0x018000) != 0x7fff || ReturnWord(0x010000) != 0xffff {
		t.Fatal("the first byte of a bank is reached from its last word")
	}
}

// The bit a shift moves into C, checked with the bounds of the same shift.
func TestShiftCarryIsTheLostBit(t *testing.T) {
	for width := 1; width <= 2; width++ {
		full := value.Mask(width)
		for v := range full + 1 {
			if c := ShiftCarry(ASL, width, v); c != v>>(8*width-1) || ShiftCarry(ROL, width, v) != c ||
				!ShiftBounds(ASL, width, 1, value.Exactly(v)).Contains((v<<1)&full) || c<<(8*width)|(v<<1)&full != v<<1 {
				t.Fatalf("ASL of %x at width %d: carry %d", v, width, c)
			}
			if c := ShiftCarry(LSR, width, v); c != v&1 || ShiftCarry(ROR, width, v) != c || (v>>1)<<1|c != v {
				t.Fatalf("LSR of %x at width %d: carry %d", v, width, c)
			}
		}
	}
}
