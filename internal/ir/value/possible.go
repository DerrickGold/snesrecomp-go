package value

import "math/bits"

// Possible has a bit set if any path may set that bit of the guest value. A
// clear bit is a proof and a set one is not. It keeps the holes of a masked
// value, which Bounds cannot express.
type Possible uint16

func AnyBits(width int) Possible { return Possible(Mask(width)) }

func (p Possible) Join(o Possible) Possible { return p | o }

func (p Possible) Low() Possible  { return p & 0xff }
func (p Possible) High() Possible { return p >> 8 }

// Swap exchanges the two bytes.
func (p Possible) Swap() Possible { return Possible(bits.ReverseBytes16(uint16(p))) }

// Bounds is the interval that the bits allow.
func (p Possible) Bounds() Bounds { return Bounds{Max: uint32(p)} }
