package gsu

import (
	"fmt"
	"io"
)

// Groups track the address latch and the order of physical accesses.
// They end at observers even when the RAM bank itself does not change.
type ramAccess struct {
	localLatch       bool // no observable RAM address until the loop exits
	pair             int
	copyPair, copied bool
	copyIndex        byte
	group            int
	publish          bool
	fixed            bool
	offset           uint16
	even             bool // register address proven even on every entry
}

func (o nativeOp) touchesRAM() bool {
	return o.op >= 0x30 && o.op <= 0x3b || o.op >= 0x40 && o.op <= 0x4b ||
		o.op == 0x90 || (o.op>>4 == 0xa || o.op>>4 == 0xf) && o.alt != 0
}

// Do not hide a RAM address from a ROM callback, cross a bank change,
// or carry assumptions through a pixel operation. The region guards have
// already checked grants, budget and entry state. Hooks split regions.
func (o nativeOp) ramBarrier() bool {
	switch o.op {
	case 0x4c, 0x4e, 0xdf, 0xde, 0xee, 0x1e, 0xae, 0xfe:
		return true
	}
	return o.dst == 14
}

func (r *region) planRAM(report *Report) {
	var indices []int
	group := 0
	finish := func() {
		if len(indices) < 2 {
			indices = indices[:0]
			return
		}
		group++
		report.RAMGroups++
		report.RAMGroupedAccesses += len(indices)
		// SBK reads the last unmasked transfer address. An intervening
		// register update can change the value used by the earlier load.
		last := -1
		for _, j := range indices {
			o := &r.ops[j]
			a := &o.ram
			a.group = group
			if o.op == 0x90 {
				if last >= 0 {
					prev := &r.ops[last].ram
					a.fixed, a.offset = prev.fixed, prev.offset
					if !prev.fixed {
						prev.publish = true
					}
				}
			} else {
				last = j
				a.setLiteral(*o)
			}
		}
		if last >= 0 {
			r.ops[last].ram.publish = true
		}
		indices = indices[:0]
	}
	for j, o := range r.ops {
		if o.ramBarrier() {
			finish()
			continue
		}
		if o.touchesRAM() {
			indices = append(indices, j)
		}
	}
	finish()
}

// A native body can cross a dispatch page boundary. Check the actual
// planned operations, including short slices and specialized branch slots,
// rather than scanning the opcodes in the page's entry switch.
func (r *region) usesRAMWindow() bool {
	if r == nil {
		return false
	}
	uses := func(ops []nativeOp) bool {
		for _, o := range ops {
			if o.touchesRAM() || (o.op == 0xdf && o.alt == 2) {
				return true
			}
		}
		return false
	}
	if uses(r.ops) {
		return true
	}
	for _, link := range r.joins {
		if uses(link.head) {
			return true
		}
	}
	return false
}

func (a *ramAccess) setLiteral(o nativeOp) {
	if o.op >= 0xa0 {
		a.fixed = true
		a.offset = o.literal
		if o.op < 0xb0 {
			a.offset *= 2
		}
	}
}

// Even a single LD/ST can reuse the page's RAM window. Only transfer
// groups may suppress intermediate latch writes. An isolated SBK reads
// the existing unmasked latch and never replaces it.
func (o nativeOp) access() ramAccess {
	a := o.ram
	if a.group == 0 {
		a.setLiteral(o)
		a.publish = o.op != 0x90
	}
	return a
}

func (a ramAccess) lowLiteral() bool {
	// Legal board sizes are 32, 64 and 128 KiB. Both guest byte lanes
	// are in range for any address in the low half of the bank.
	return a.fixed && a.offset < 0x8000
}

// The bank base and size mask preserve parity. Only even words have
// consecutive lanes in guest order. Odd words swap the two lanes.
func (a ramAccess) evenLiteral() bool {
	return a.fixed && a.offset&1 == 0
}

func (a ramAccess) latch() string {
	if a.localLatch {
		return "last_addr"
	}
	return "g->ramaddr"
}

func (a ramAccess) index(w io.Writer, addr string) string {
	if a.fixed {
		addr = fmt.Sprintf("0x%04x", a.offset)
	}
	if a.publish {
		fmt.Fprintf(w, "            %s = %s;\n", a.latch(), addr)
	}
	if a.lowLiteral() {
		return addr
	}
	return fmt.Sprintf("(%s & ram_mask)", addr)
}

func (o nativeOp) load(w io.Writer, addr string, narrow bool, reg func(byte) string) string {
	a := o.access()
	i := a.index(w, addr)
	if a.pair < 0 {
		return fmt.Sprintf("words%d >> 16", -a.pair)
	}
	if a.pair > 0 {
		if a.copyPair {
			fmt.Fprintf(w, "            SR_GSU_ACCOUNT(g, 0x%06xu, SR_GSU_WORK_COPY_PAIR, 0);\n", o.pc)
			fmt.Fprintf(w, "            const uint32_t words%d = fx_ram_copy_pair(ram_bank, %s, %s, ram_mask);\n", a.pair, addr, reg(a.copyIndex))
		} else {
			fmt.Fprintf(w, "            SR_GSU_ACCOUNT(g, 0x%06xu, SR_GSU_WORK_READ_PAIR, 0);\n", o.pc)
			fmt.Fprintf(w, "            const uint32_t words%d = fx_ram_read_pair(ram_bank, %s, ram_mask);\n", a.pair, addr)
		}
		return fmt.Sprintf("words%d", a.pair)
	}
	if narrow {
		return fmt.Sprintf("ram_bank[%s]", i)
	}
	if a.even || a.evenLiteral() {
		return fmt.Sprintf("fx_ram_even_word(ram_bank + %s)", i)
	}
	if a.lowLiteral() {
		return fmt.Sprintf("ram_bank[%s] | ((uint16_t)ram_bank[0x%04x] << 8)", i, a.offset^1)
	}
	return fmt.Sprintf("fx_ram_word(ram_bank, %s)", i)
}

func (o nativeOp) store(w io.Writer, addr, src string, narrow bool) {
	a := o.access()
	i := a.index(w, addr)
	if a.copied {
		return
	}
	if narrow {
		fmt.Fprintf(w, "            ram_bank[%s] = (uint8_t)%s;\n", i, src)
	} else if a.even || a.evenLiteral() {
		fmt.Fprintf(w, "            fx_ram_store_even_word(ram_bank + %s, %s);\n", i, src)
	} else if a.lowLiteral() {
		// Snapshot the source before either byte is stored, even for SBK.
		fmt.Fprintf(w, "            { uint16_t v = %s; ram_bank[%s] = (uint8_t)v; ram_bank[0x%04x] = (uint8_t)(v >> 8); }\n", src, i, a.offset^1)
	} else {
		fmt.Fprintf(w, "            fx_ram_store_word(ram_bank, %s, %s);\n", i, src)
	}
}
