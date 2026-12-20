// Package promote keeps guest CPU state in C locals across whole routines.
//
// The ordinary emitter treats CpuState as memory. Every register and flag
// update is a store, and the C compiler cannot remove or combine them. This
// package emits a second body per routine in which A, X, Y, the arithmetic
// flags and the stack pointer are locals, work RAM is addressed directly, and
// direct calls between such bodies are plain C calls. State returns to
// CpuState only where something else can look at it.
//
// Nothing here recognizes an algorithm. Whatever a block cannot prove, it
// hands back: the promoted body commits its state and the ordinary generated
// body resumes at the start of that same block. No effect runs twice.
package promote

import "github.com/DerrickGold/snesrecomp-go/internal/ir"

// Instr is one guest instruction in its original lowering, before any
// composition or packing. M and X are the decoder's widths at the instruction.
// Needs says which of them it depends on, for its length or its work, and Sets
// which it replaces, both as M << 1 | X. Context is the one its block would
// have if it began here.
type Instr struct {
	PC          uint32
	M, X        uint8
	Needs, Sets uint8
	Context     uint64
	Ops         []ir.Op
}

// Edge leaves a block. Target is a block index in the same unit, or -1 for a
// jump into another unit. Long marks a JML, which also changes PB. Piece is
// the function that has the block once the planner has cut the unit. Twin is
// the Twin of that block.
type Edge struct {
	Target int
	PC     uint32
	M, X   uint8
	Label  uint8 // the widths of the ordinary block there, as M << 1 | X
	Twin   uint8
	Long   bool
	Piece  *routine
}

// Block is a basic block. A barrier is a reason the block must run in the
// ordinary body. Last is the PC of its final instruction.
type Block struct {
	PC   uint32
	M, X uint8
	// Label has the widths of the ordinary block, and Origin its index in the
	// unit. They differ from M and X, and from the block's own index, only in
	// copies the trace makes for other widths.
	Label  uint8
	Origin int
	// Context names the status bytes on the stack, as far as the decoder knows
	// them. A unit can have blocks that differ in nothing else. Twin numbers
	// the contexts a PC occurs in. The planner assigns it.
	Context uint64
	Twin    uint8
	Code    []Instr
	Next    []Edge // branches list the fall-through first
	Barrier string
	// Dispatch lists the recovered targets of an indirect transfer, at the
	// widths the site runs with. The set can be incomplete.
	Dispatch []ir.HandlerKey
	// Indirect is the opcode of a computed JMP that resolves its live target
	// through the registry. Next then lists the targets inside this unit.
	Indirect byte
	Operand  uint16
	// Table is a JSR or JMP through a table the decoder resolved completely.
	// It is alone in its block, so a bad index hands back before any effect.
	Table *Table
	// Fixed marks a call behind which the ordinary body has one continuation,
	// Next[0], and runs it at any widths.
	Fixed bool
	// Banked marks PHK and JSR to a routine that ends in RTL, the short way to
	// call a far routine in the same bank. The RTL also pulls the bank, so the
	// stack is one byte higher behind it. The planner finds these.
	Banked bool
	// Poll is a C statement for the taken edge of a block that only rereads
	// memory until it changes. It may run the rest of the machine.
	Poll string
	// PollsDevice says the polled address is work RAM only if DB is $7E or
	// $7F. The host takes no interest in a wait for anything else.
	PollsDevice bool
	// Yields marks a software interrupt that the host handles. Its handler can
	// look at all of CpuState, switch away and run an interrupt handler, so
	// everything has to be there before it, and is taken back and checked
	// behind the block. The planner finds the registers that do the same, see
	// host.go.
	Yields bool
	// Lead is the PC of the natural block this one is part of, which the host
	// knows as the guest's position.
	Lead uint32
}

// Table selects one of its entries by an index register. A zero entry is
// empty.
type Table struct {
	Entries []uint32
	UseY    bool
	Divisor uint32
	Long    bool // entries select a bank, even if stored as parallel byte tables
	Tail    bool
}

func (b *Block) last() *Instr { return &b.Code[len(b.Code)-1] }

// Unit is one generated function: an entry PC decoded at one pair of widths.
// Name is its public C symbol. A hooked unit can have its own promoted body
// behind the declined predicate, but no caller may skip that predicate.
type Unit struct {
	Key    ir.HandlerKey
	Name   string
	Entry  int
	Blocks []Block
	Hooked bool
	Opaque string // reason the whole unit must stay ordinary
	// Vector marks a target of the cartridge's interrupt vectors, which the
	// hardware enters at any widths. Reset is the one it starts at. Host marks
	// a variant that the port's own C calls.
	Vector, Reset, Host bool
}

// state is a set of the guest fields that can live in locals.
type state uint16

const (
	sA state = 1 << iota // low byte of the accumulator
	sB                   // high byte
	sX
	sY
	sN
	sZ
	sC
	sV
	sRegs  = sA | sB | sX | sY
	sNZ    = sN | sZ
	sFlags = sNZ | sC | sV
	sAll   = sRegs | sFlags
)

func accumulator(m uint8) state {
	if m != 0 {
		return sA
	}
	return sA | sB
}

func register(r ir.Reg, m uint8) state {
	switch r {
	case ir.A:
		return accumulator(m)
	case ir.B:
		return sB
	case ir.X:
		return sX
	case ir.Y:
		return sY
	case ir.N:
		return sN
	case ir.ZF:
		return sZ
	case ir.C:
		return sC
	case ir.V:
		return sV
	}
	return 0
}

func indexState(s ir.SegRef) state {
	switch s.Kind {
	case ir.DPIndirectX, ir.AbsoluteIndirectX:
		return sX
	case ir.StackRelativeIndirectY:
		return sY
	}
	if s.Index != nil {
		return register(*s.Index, 0)
	}
	return 0
}

// effects returns the cached state an operation reads and replaces at static
// widths m and x. ok is false for anything a promoted body cannot contain.
func effects(raw ir.Op, m, x uint8) (use, def state, ok bool) {
	switch op := raw.(type) {
	case ir.Nop, ir.ConstI, ir.Goto, ir.Break:
	case ir.Read:
		use = indexState(op.Seg)
	case ir.Write:
		use = indexState(op.Seg)
	case ir.ReadReg:
		use = register(op.Reg, 0)
		if op.Reg == ir.A {
			use = accumulator(m)
		}
	case ir.WriteReg:
		def = register(op.Reg, m)
	case ir.Alu:
		switch op.Kind {
		case ir.Add, ir.Sub:
			use, def = sC, sFlags
		case ir.Compare:
			def = sNZ | sC
		default:
			def = sNZ
		}
	case ir.Shift:
		def = sNZ | sC
		if op.Kind == ir.ROL || op.Kind == ir.ROR {
			use = sC
		}
	case ir.IncReg:
		use = register(op.Reg, m)
		def = use | sNZ
	case ir.IncMem:
		use, def = indexState(op.Seg), sNZ
	case ir.BitTest:
		use, def = accumulator(m), sZ
		if !op.ZOnly {
			def = sNZ | sV
		}
	case ir.BitSetMem:
		use, def = indexState(op.Seg)|accumulator(m), sZ
	case ir.BitClearMem:
		use, def = indexState(op.Seg)|accumulator(m), sZ
	case ir.SetFlag:
		if op.Flag == ir.M || op.Flag == ir.XF {
			return 0, 0, false
		}
		def = register(op.Flag, 0)
	case ir.SetNZ:
		def = sNZ
	case ir.RepFlags:
		def = packedFlags(op.Mask)
	case ir.SepFlags:
		def = packedFlags(op.Mask)
		if op.Mask&0x10 != 0 && x == 0 {
			use, def = use|sX|sY, def|sX|sY
		}
	case ir.ExchangeAccumulatorBytes:
		use, def = sA|sB, sA|sB|sNZ
	case ir.PushReg:
		switch op.Reg {
		case ir.P:
			use = sFlags
		case ir.A, ir.X, ir.Y:
			use = register(op.Reg, m)
		case ir.DB, ir.PB, ir.D:
		default:
			return 0, 0, false
		}
	case ir.PullReg:
		switch op.Reg {
		case ir.P:
			def = sFlags
		case ir.A, ir.X, ir.Y:
			def = register(op.Reg, m) | sNZ
		case ir.DB, ir.D:
			def = sNZ
		default:
			return 0, 0, false
		}
	case ir.PushEffectiveAddress:
	case ir.Transfer:
		switch op.Source {
		case ir.A:
			use = sA
			if op.Destination == ir.D || x == 0 {
				use = sA | sB
			}
		case ir.X, ir.Y:
			use = register(op.Source, 0)
		case ir.S, ir.D:
		default:
			return 0, 0, false
		}
		switch op.Destination {
		case ir.A:
			def = accumulator(m) | sNZ
			if op.Source == ir.D || op.Source == ir.S {
				def = sA | sB | sNZ
			}
		case ir.X, ir.Y:
			def = register(op.Destination, 0) | sNZ
		case ir.D:
			def = sNZ
		case ir.S:
			if op.Source == ir.A {
				use = sA | sB
			}
		default:
			return 0, 0, false
		}
	case ir.BlockMove:
		if x != 0 {
			return 0, 0, false
		}
		use, def = sA|sB|sX|sY, sA|sB|sX|sY
	case ir.CondBranch:
		use = register(op.Flag, 0)
	case ir.IndirectGoto:
		if op.Seg.Kind == ir.AbsoluteIndirectX {
			use = sX
		}
	case ir.Call:
	case ir.Return:
	default:
		return 0, 0, false
	}
	return use, def, true
}

func packedFlags(mask byte) (s state) {
	for _, f := range []struct {
		bit byte
		s   state
	}{{0x80, sN}, {0x40, sV}, {0x02, sZ}, {0x01, sC}} {
		if mask&f.bit != 0 {
			s |= f.s
		}
	}
	return s
}
