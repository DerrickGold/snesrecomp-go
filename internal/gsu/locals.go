package gsu

import (
	"fmt"
	"io"
	"math/bits"
)

// registerWrites describes unconditional, explicit destinations of put.
// A missed definition loses an opportunity. An invented definition could
// suppress the only externally visible write, so isolate every instruction
// with implicit register effects unless its lowering accounts for them.
func (o nativeOp) registerWrites() uint16 {
	op, n := o.op, o.op&15
	switch {
	case o.q15:
		return 1 | 1<<o.dest // high half in R0 unless the Q15 result replaces it
	case op == 3 || op == 4 || op >= 0x40 && op <= 0x4b || op == 0x4d || op == 0x4f ||
		op >= 0x50 && op < 0x60 || op >= 0x60 && op < 0x70 && o.alt != 3 ||
		op >= 0x70 && op < 0x90 || op >= 0x95 && op <= 0x97 || op == 0x9e || op == 0x9f ||
		op >= 0xb0 && op < 0xc0 && o.with || op >= 0xc0 && op < 0xd0 || op == 0xef:
		return 1 << o.dst
	case op >= 0x10 && op < 0x20 && o.with || (op >= 0xa0 && op < 0xb0 || op >= 0xf0) && o.alt != 2 ||
		op >= 0xd0 && op < 0xdf || op >= 0xe0 && op < 0xef:
		return 1 << n
	case op >= 0x91 && op <= 0x94:
		return 1 << 11
	}
	return 0
}

// Only leave a value in a local if the same straight path unconditionally
// replaces it. Read the most recent value even when an address register is
// the destination. Keep the original memory operations in guest order.
// The last definition always writes the guest register, so no dirty state
// reaches a join, callback, hook, grant boundary or transfer.
func (r *region) planLocals(report *Report) {
	start := 0
	finish := func(end int) {
		var later uint16
		for j := end - 1; j >= start; j-- {
			o := &r.ops[j]
			defs := o.registerWrites()
			o.localWrite = defs & later
			later |= defs
			r.localRegs |= o.localWrite
			report.LocalRegisterWrites += bits.OnesCount16(o.localWrite)
		}
		var shadow uint16
		for j := start; j < end; j++ {
			o := &r.ops[j]
			o.localRead = shadow
			shadow = shadow&^o.registerWrites() | o.localWrite
		}
	}
	for j := 0; j < len(r.ops); j++ {
		o := &r.ops[j]
		if j > 0 && j == r.joinAt {
			finish(j)
			start = j
		}
		if n := r.romPairCount(j); n != 0 {
			finish(j)
			j += n - 1
			start = j + 1
			report.ROMPairs++
			continue
		}
		// A multiply reads R6 implicitly. LMULT also writes R4. A fused
		// multiply can express both of its own results and its inputs directly.
		if o.ramBarrier() || o.control() || o.hook || o.op == 0x9f && !o.q15 {
			finish(j)
			start = j + 1
		}
	}
	finish(len(r.ops))
}

func (r *region) declareLocals(w io.Writer) {
	for m := r.localRegs; m != 0; m &= m - 1 {
		fmt.Fprintf(w, "            uint16_t tmp%d;\n", bits.TrailingZeros16(m))
	}
}
