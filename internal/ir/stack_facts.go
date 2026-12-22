package ir

// StackEffect returns the bytes one operation moves through S, whether they
// are register values, addresses or a return frame. The width is zero if it
// depends on a mode that is not established. A push still writes guest
// memory, and a pull still observes a store that aliases the stack.
func StackEffect(raw Op, m, x uint8) (RegisterStack, bool) {
	var p RegisterStack
	switch op := raw.(type) {
	case PushReg:
		p.Reg, m, x = op.Reg, stackMode(op.StaticM, m), stackMode(op.StaticX, x)
	case PullReg:
		p.Reg, p.Pull, m, x = op.Reg, true, stackMode(op.StaticM, m), stackMode(op.StaticX, x)
	case Push:
		return RegisterStack{Width: op.Width}, true
	case Pull:
		return RegisterStack{Width: op.Width, Pull: true}, true
	case PushEffectiveAddress:
		return RegisterStack{Width: 2}, true
	case Call:
		return RegisterStack{Width: frameBytes(op.Long)}, true
	case Return:
		if op.Interrupt {
			return RegisterStack{Width: interruptBytes, Pull: true}, true
		}
		return RegisterStack{Width: frameBytes(op.Long), Pull: true}, true
	case Break:
		return RegisterStack{Width: interruptBytes}, true
	default:
		return RegisterStack{}, false
	}
	switch p.Reg {
	case PB:
		p.Width = 1
		return p, !p.Pull
	case P, DB:
		p.Width = 1
	case D:
		p.Width = 2
	case A, X, Y:
		if w, ok := WriteFacts(p.Reg, 0, m, x); ok {
			p.Width = w.Width
		}
	default:
		return RegisterStack{}, false
	}
	return p, true
}

// An interrupt in native mode saves PB, the resume address and P.
const interruptBytes = 4

func frameBytes(long bool) int {
	if long {
		return 3
	}
	return 2
}

// PushedByte numbers the bytes of one push by significance. The guest stores
// the high byte first, so the byte S points above afterwards is the low one.
func PushedByte(width, pushed int) int { return width - 1 - pushed }

// CallFrame is the return image a call leaves on the stack. It holds the
// last byte of the call instruction and not the address behind it.
type CallFrame struct {
	Bank  byte
	Word  uint16
	Bytes int // PB is part of the image only for a long call
}

func CallFrameAt(pc uint32, long bool) CallFrame {
	bytes := frameBytes(long)
	return CallFrame{Bank: byte(pc >> 16), Word: uint16(pc) + uint16(bytes), Bytes: bytes}
}

// ReturnTarget is where RTS or RTL continues for an image. The increment
// stays inside the bank. The caller supplies PB for a short return.
func ReturnTarget(bank byte, word uint16) uint32 { return uint32(bank)<<16 | uint32(word+1) }

func (f CallFrame) Target() uint32 { return ReturnTarget(f.Bank, f.Word) }

// ReturnWord is the image RTS or RTL must pull to continue at an address.
// It is one less, inside the bank, so the first byte of a bank is reached
// from $FFFF.
func ReturnWord(address uint32) uint16 { return uint16(address) - 1 }
