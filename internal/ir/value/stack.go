package value

import "slices"

// Stack holds what is proved about the bytes on top of the guest stack. The
// last byte is on top. Below it nothing is known. An owner must drop the
// facts at any store or call that could have replaced one of the bytes. The
// methods never change a stack in place, since paths share their prefix.
type Stack []Bounds

// Push adds a byte, or a word with its high byte first. The high half of a
// value which is not constant stays unknown, because no owner reads it.
func (s Stack) Push(v Bounds, width int) Stack {
	if width != 1 && width != 2 {
		return nil // an unknown number of bytes hides everything below
	}
	s = slices.Clip(s)
	if width == 2 {
		hi := Below(1)
		if v.Known() {
			hi = v.High()
		}
		s = append(s, hi)
	}
	return append(s, v.Low())
}

// Pull removes a byte or a word. A word is only known if both bytes are.
func (s Stack) Pull(width int) (Stack, Bounds) {
	if width != 1 && width != 2 {
		return nil, Below(2)
	}
	if len(s) < width {
		return nil, Below(width)
	}
	n := len(s) - width
	top, rest := s[n:], s[:n:n]
	if width == 1 {
		return rest, top[0]
	}
	if w := Word(top[0], top[1]); w.Known() {
		return rest, w
	}
	return rest, Below(2)
}

// Constant reads the top bytes as one constant, without removing them.
func (s Stack) Constant(width int) (uint32, bool) {
	v := uint32(0)
	if width < 1 || len(s) < width {
		return 0, false
	}
	for _, b := range s[len(s)-width:] {
		if !b.Known() {
			return 0, false
		}
		v = v<<8 | b.Min&0xff
	}
	return v, true
}

// Join keeps the bytes only if both predecessors agree about all of them.
// A partial match could pair the halves of two different addresses.
func (s Stack) Join(o Stack) Stack {
	if !slices.Equal(s, o) {
		return nil
	}
	return s
}
