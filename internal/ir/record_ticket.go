package ir

import "math/bits"

// RecordTicket splits a fixed guest PC and immutable record offset between
// the entry helper (Prefix) and its single argument (Value). The helper's
// PCBits low bits are supplied by the argument. Nothing depends on the
// absolute host address of the pool.
type RecordTicket struct {
	Prefix, Value uint32
	PCBits        int
}

func MakeRecordTicket(pc uint32, offset, size int) (RecordTicket, bool) {
	if pc > 0xffffff || offset < 0 || offset >= size || size > 1<<24 {
		return RecordTicket{}, false
	}
	n := min(24, 32-bits.Len(uint(size-1)))
	mask := (uint32(1) << n) - 1
	return RecordTicket{pc &^ mask, uint32(offset)<<n | pc&mask, n}, true
}
