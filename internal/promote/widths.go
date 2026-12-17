package promote

import (
	"slices"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// The decoder gives a call one continuation even where the callee can come
// back at other widths, if the code behind it looks like it sets them anyway.
// The ordinary body then runs that decode whatever the widths are. A promoted
// body has to know them, so the trace adds the missing continuations itself: a
// copy of the block at the other widths, as long as no instruction in it
// depends on them. Where the widths are set again, the copy joins the original.
// Where something does depend on them, the block goes back to the ordinary body.

const (
	widthM uint8 = 2 // as in M << 1 | X
	widthX uint8 = 1
)

// otherWidths is the reason to stop at code whose decode depends on widths
// the decoder did not expect there. Like unreached, it is not normal.
const otherWidths = "other_widths"

type widthCopy struct {
	block int
	mx    uint8
}

// at returns a block of the unit as it runs at widths mx, made if needed.
func (r *routine) at(block int, mx uint8) int {
	from := r.Blocks[block].Origin
	if r.Blocks[from].M<<1|r.Blocks[from].X == mx {
		return from
	}
	if k, ok := r.copies[widthCopy{from, mx}]; ok {
		return k
	}
	if r.copies == nil {
		r.copies = map[widthCopy]int{}
	}
	k := len(r.Blocks)
	r.copies[widthCopy{from, mx}] = k
	b := r.Blocks[from] // its label stays the one the ordinary body has
	b.M, b.X = mx>>1, mx&1
	b.Code, b.Next, b.Dispatch = slices.Clone(b.Code), slices.Clone(b.Next), slices.Clone(b.Dispatch)
	r.Blocks = append(r.Blocks, b)
	r.reach.doomed = append(r.reach.doomed, r.reach.doomed[from])
	other := mx ^ (b.Code[0].M<<1 | b.Code[0].X)
	for j := range b.Code {
		ins := &b.Code[j]
		if ins.Needs&other != 0 || other != 0 && b.Table != nil {
			r.Blocks[k].Barrier = otherWidths
			return k
		}
		now := (ins.M<<1 | ins.X) ^ other
		ins.M, ins.X = now>>1, now&1
		for n, raw := range ins.Ops {
			if c, ok := raw.(ir.Call); ok && other != 0 {
				c.EntryM, c.EntryX = ins.M, ins.X
				ins.Ops = slices.Clone(ins.Ops)
				ins.Ops[n] = c
			}
		}
		other &^= ins.Sets
	}
	if other == 0 {
		return k
	}
	for n := range b.Dispatch {
		b.Dispatch[n].M, b.Dispatch[n].X = b.Dispatch[n].M^other>>1, b.Dispatch[n].X^other&1
	}
	if _, ok := b.call(); ok {
		return k // the callee decides, and the trace follows it
	}
	for e := range b.Next {
		to := &b.Next[e]
		to.M, to.X = to.M^other>>1, to.X^other&1
		if to.Target >= 0 {
			to.Target = r.at(to.Target, to.M<<1|to.X)
		}
	}
	return k
}

// follow adds the continuations of a call that the decoder left out.
func (r *routine) follow(i int, back uint8) {
	b := &r.Blocks[i]
	if len(b.Next) == 0 || b.Next[0].Target < 0 {
		return
	}
	for mx := uint8(0); mx < 4; mx++ {
		if back&(1<<mx) == 0 || slices.ContainsFunc(b.Next, func(to Edge) bool { return to.M<<1|to.X == mx }) {
			continue
		}
		if len(b.Next) == 1 {
			b.Fixed = true
		}
		to := b.Next[0]
		to.M, to.X = mx>>1, mx&1
		to.Target = r.at(to.Target, mx)
		// Making the copy can move the blocks.
		b = &r.Blocks[i]
		b.Next = append(slices.Clone(b.Next), to)
	}
}
