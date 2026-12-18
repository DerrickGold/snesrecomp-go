package gsu

// Look only inside an existing ordered RAM group. The ordinary address
// latches, increments, flags and register results stay at their original
// instructions. A pair moves just the physical accesses into one helper.
// The upper word must be exactly two bytes forward within the same bank.
func (o nativeOp) wordLoad() bool {
	return o.op >= 0x40 && o.op < 0x4c && o.alt&1 == 0 && o.ram.group != 0 &&
		o.dst < 14 && !o.slot && !o.hook
}

func (s nativeOp) storesWordFrom(l nativeOp) bool {
	return s.op >= 0x30 && s.op < 0x3c && s.alt&1 == 0 && s.ram.group == l.ram.group &&
		s.src == l.dst && s.op&15 != l.dst && !s.slot && !s.hook
}

// Between two simple reads, track changes to the pointer and rule out
// stores, observers and implicit clobbers. Independent arithmetic can
// still use or replace the destination of the first load.
func (r *region) nextWord(start int) int {
	first := r.ops[start]
	reg := first.op & 15
	if first.dst == reg {
		return -1
	}
	delta := 0
	for k := start + 1; k < len(r.ops) && k != r.joinAt; k++ {
		op := r.ops[k]
		if op.hook || op.control() || op.ramBarrier() || op.slot || op.op == 0x9f && !op.q15 {
			break
		}
		if op.touchesRAM() {
			if delta == 2 && op.wordLoad() && op.op == first.op && op.ram.group == first.ram.group {
				return k
			}
			break
		}
		if op.registerWrites()&(1<<reg) != 0 {
			if op.op != 0xd0|reg && op.op != 0xe0|reg {
				break
			}
			delta += op.delta
		}
	}
	return -1
}

// LDW, STW, advance each index by two, LDW, STW. A forward copy
// may read back the just-written word, even across a mirror or when
// the two indices have opposite parity. Never replace this with memcpy.
func (r *region) copyWords(start int) bool {
	if start+6 > len(r.ops) || (start < r.joinAt && start+6 > r.joinAt) {
		return false
	}
	a := r.ops[start : start+6]
	src, dst := a[0].op&15, a[1].op&15
	if src == dst || src == a[0].dst || !a[1].storesWordFrom(a[0]) ||
		!a[4].wordLoad() || a[4].op != a[0].op || a[4].ram.group != a[0].ram.group ||
		!a[5].storesWordFrom(a[4]) || a[5].op != a[1].op {
		return false
	}
	x, y := a[2], a[3]
	if x.delta != 2 || y.delta != 2 || x.slot || y.slot || x.hook || y.hook {
		return false
	}
	return x.op == 0xd0|src && y.op == 0xd0|dst || y.op == 0xd0|src && x.op == 0xd0|dst
}

func (r *region) planWords(report *Report) {
	for j := 0; j < len(r.ops); j++ {
		a := &r.ops[j]
		if !a.wordLoad() {
			continue
		}
		next := r.nextWord(j)
		if next < 0 && r.copyWords(j) {
			next = j + 4
			a.ram.copyIndex = r.ops[j+1].op & 15
			a.ram.copyPair = true
			r.ops[j+1].ram.copied = true
			r.ops[j+5].ram.copied = true
			report.WordCopies++
		}
		if next < 0 {
			continue
		}
		// Use a region-local identifier. Each generated region has its own
		// C scope, including the fallback for a short device grant.
		a.ram.pair = j + 1
		r.ops[next].ram.pair = -(j + 1)
		report.WordPairs++
		j = next
	}
}
