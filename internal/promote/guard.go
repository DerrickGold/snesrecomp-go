package promote

import (
	"fmt"
	"strings"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// guard is a test of one index register in front of a block. Programs walk
// tables and objects in work RAM through a sixteen-bit index, and nothing in
// the code bounds it. One test at the top makes every access through it a
// plain load or store, here and in the blocks behind, until it changes. A
// value that fails hands the block back like any other failed check.
type guard struct {
	on    bool
	limit uint32
	even  bool
	gap   gap // values that could reach a register with a callback
}

// An index with nothing but small offsets can hold a whole address, of a ROM
// record or a device as well as of work RAM. A field or a table base says that
// it walks work RAM, and so does a store through it. See findObjects.
const (
	directField   = 0x10
	absoluteField = fieldOffset
)

// leastGuard is the smallest bound that still looks like an array or object.
const leastGuard = 0x200

// indexes lists the registers a guard can test, in the order guards has them.
var indexes = [2]ir.Reg{ir.X, ir.Y}

type guards [2]guard

// or keeps the stricter form of each test, so that repeated rounds settle.
func (g guards) or(old guards) guards {
	for n := range g {
		switch {
		case !old[n].on:
		case !g[n].on:
			g[n] = old[n]
		default:
			g[n].limit = min(g[n].limit, old[n].limit)
			g[n].even = g[n].even || old[n].even
			g[n].gap = g[n].gap.Hull(old[n].gap)
		}
	}
	return g
}

// reach collects what one pass over a block asks of both index registers.
type indexReach struct {
	last      uint32 // the furthest byte beyond the register
	fields    bool
	words     int
	oddFields int
	// hosts has the index values with which an access could reach a register
	// that has a callback, where the code alone does not tell.
	hosts gap
}

// indexed visits the operands that reach work RAM through an index register
// with no proved bound, for as long as it has its entry value, give or take a
// few increments.
func (r *routine) indexed(i int, f facts) (out [2]indexReach) {
	b := &r.Blocks[i]
	if b.X != 0 {
		return out
	}
	entry := [2]bool{true, true}
	moved := [2]uint32{}
	r.run(i, &f, func(_ *Instr, raw ir.Op, at *facts, m, x uint8) {
		if seg, width, ok := operand(raw); ok && seg.Index != nil && x == 0 {
			n := 0
			if *seg.Index == ir.Y {
				n = 1
			}
			if _, _, u, ok := uses(raw); ok && entry[n] && at.hosts(seg, width, u) == hostMaybe {
				if g, ok := at.hostGap(seg, width, u, moved[n]); ok && g.Lo > leastGuard {
					out[n].hosts = out[n].hosts.Hull(g)
				}
			}
			if p, ok := at.classify(seg, width); ok && p.kind == placeChecked && entry[n] {
				start, field := seg.Offset&0xffff, at.objects&register(*seg.Index, 0) != 0
				if seg.Kind != ir.Direct {
					field = field && at.trusts(*seg.Index) || start >= absoluteField
				} else {
					field = field || seg.Offset >= directField
					if at.d.kind == baseConst {
						start += at.d.c
					} else {
						start += directLimit
					}
				}
				if last := start + uint32(width-1) + moved[n]; last+at.index(indexes[n]).Min < 0x2000 {
					o := &out[n]
					o.last, o.fields = max(o.last, last), o.fields || field
					if width == 2 {
						o.words++
						o.oddFields += int(start & 1)
					}
				}
			}
		}
		if op, ok := raw.(ir.IncReg); ok {
			for n, reg := range indexes {
				if op.Reg == reg && op.Delta > 0 {
					moved[n] += uint32(op.Delta)
				}
			}
			return
		}
		_, def, _ := effects(raw, m, x)
		entry[0], entry[1] = entry[0] && def&sX == 0, entry[1] && def&sY == 0
	})
	return out
}

// guard finds the tests a block should start with, given what holds there.
func (r *routine) guard(i int, f facts) (g guards) {
	for n, o := range r.indexed(i, f) {
		if o.hosts.On() {
			g[n] = guard{on: true, limit: 0xffff, gap: o.hosts}
		}
		if !o.fields {
			continue
		}
		// Leave room for the widest field anywhere in this code, so that one
		// test serves the blocks behind it.
		limit := 0x1fff - max(o.last, r.furthest[n])
		if o.last > r.furthest[n]+0x100 {
			limit = 0x1fff - o.last // a table, not an object
		}
		if limit < leastGuard {
			continue // D is unknown, or the operand sits at the end of work RAM
		}
		if o.hosts.On() {
			limit = min(limit, o.hosts.Lo-1)
		}
		// Fields at even offsets belong to objects at even addresses.
		g[n] = guard{on: true, limit: limit, even: o.words > 0 && o.oddFields == 0}
	}
	return g
}

// findObjects marks the index registers that hold an object's address when a
// block starts. Nobody stores to ROM, so a store through one on some way from
// there tells. It can be in a routine that this one calls or jumps to.
func (r *routine) findObjects() {
	n := len(r.Blocks)
	r.objects, r.namesLow, r.fields = make([]state, n), false, 0
	stores, replaces := make([]state, n), make([]state, n)
	for i := range r.Blocks {
		for _, ins := range r.Blocks[i].Code {
			for _, raw := range ins.Ops {
				if seg, _, ok := operand(raw); ok && seg.Kind == ir.AbsoluteBank && seg.Offset&0xffff < 0x2000 {
					switch {
					case seg.Index == nil || seg.Offset&0xffff >= absoluteField:
						r.namesLow = true
					case seg.Offset&0xffff != 0:
						r.fields |= register(*seg.Index, 0)
					}
				}
				switch raw.(type) {
				case ir.Write, ir.IncMem, ir.BitSetMem, ir.BitClearMem:
					if seg, _, _ := operand(raw); seg.Index != nil && ins.X == 0 && (seg.Kind == ir.AbsoluteBank || seg.Kind == ir.Direct) {
						stores[i] |= register(*seg.Index, 0) &^ replaces[i]
					}
				}
				if _, step := raw.(ir.IncReg); !step {
					_, def, _ := effects(raw, ins.M, ins.X)
					replaces[i] |= def & (sX | sY)
				}
			}
		}
	}
	entry := func(t *routine) state {
		if t == nil || !t.done || t.reason != "" {
			return 0
		}
		return t.objects[t.Entry]
	}
	for changed := true; changed; {
		changed = false
		for i := n - 1; i >= 0; i-- {
			if r.stop[i] != "" {
				continue
			}
			v := state(0)
			for e, to := range r.Blocks[i].Next {
				if to.Target >= 0 {
					v |= r.objects[to.Target]
				} else if e < len(r.tails[i]) {
					v |= entry(r.tails[i][e].target)
				}
			}
			switch c := &r.calls[i]; c.kind {
			case callNone:
			case callDirect, callOpen:
				v = v&^c.target.writes | entry(c.target)
			default:
				v = 0
			}
			if v = v&^replaces[i] | stores[i]; v != r.objects[i] {
				r.objects[i], changed = v, true
			}
		}
	}
}

// measure finds the furthest small field of each index register.
func (r *routine) measure() {
	r.furthest = [2]uint32{}
	for i := range r.Blocks {
		for j := range r.Blocks[i].Code {
			for _, raw := range r.Blocks[i].Code[j].Ops {
				seg, width, ok := operand(raw)
				if !ok || seg.Index == nil {
					continue
				}
				n := 0
				if *seg.Index == ir.Y {
					n = 1
				}
				last := seg.Offset&0xffff + uint32(width-1)
				switch {
				case seg.Kind == ir.Direct:
					r.furthest[n] = max(r.furthest[n], last+r.start.d.c)
				case seg.Kind == ir.AbsoluteBank && last < fieldOffset && r.objects[i]&register(*seg.Index, 0) != 0:
					r.furthest[n] = max(r.furthest[n], last)
				}
			}
		}
	}
}

// apply records what a passed test proves.
func (g guard) apply(n num) num {
	if !g.on {
		return n
	}
	n = n.Clamp(0, g.limit)
	if g.even && n.Bits == 0 {
		n.Bits, n.Rem = 1, 0
	}
	if g.gap.On() && !n.Avoids(g.gap) {
		if n.Gap.Lo <= g.gap.Hi && n.Gap.Hi >= g.gap.Lo {
			n.Gap = n.Gap.Hull(g.gap)
		} else {
			n.Gap = g.gap
		}
	}
	return n.Settled()
}

// fails is the C condition that hands the block back, or "".
func (g guard) fails(reg string, n num) string {
	if !g.on {
		return ""
	}
	var tests []string
	if n.Max > g.limit {
		tests = append(tests, fmt.Sprintf("%s > 0x%xu", reg, g.limit))
	}
	if g.even && n.Bits == 0 {
		tests = append(tests, "("+reg+" & 1u)")
	}
	if g.gap.On() && !n.Clamp(0, g.limit).Avoids(g.gap) {
		tests = append(tests, fmt.Sprintf("%s - 0x%xu <= 0x%xu", reg, g.gap.Lo, g.gap.Hi-g.gap.Lo))
	}
	return strings.Join(tests, " || ")
}
