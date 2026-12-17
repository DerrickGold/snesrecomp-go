package ir

// IndexedCursor identifies the straight-line records that carry a script
// cursor across an indexed call, or advance one before an indexed jump.
// The transfer and the live table read are never part of the payload.
// Do not assume the continuation restores the same index that was saved.
func (b FlowBlock) IndexedCursor() bool {
	n := len(b.Instructions)
	if n < 3 || n > 8 || b.M > 1 || b.X > 1 {
		return false
	}
	first := b.Instructions[0]
	stack, ok := CallStackOp(first)
	if b.Exit.Call != nil {
		if !b.Exit.Call.Indirect || b.Exit.Call.Long || b.Exit.Call.TableBase == nil || !ok || stack.Pull || stack.Reg != X || n != 4 {
			return false
		}
		load, move := b.Instructions[1], b.Instructions[2]
		if len(load) < 2 || len(load) > 3 || len(move) != 1 {
			return false
		}
		r, read := load[0].(Read)
		w, write := load[1].(WriteReg)
		if !read || r.Width != stack.Width || stack.Width != 2-int(b.X) || r.Seg.Kind != AbsoluteBank || r.Seg.Index == nil || *r.Seg.Index != X || r.Seg.AddressParameter != nil || r.SiteParameter != nil ||
			!write || w.Reg != Y || w.Src != r.Out || move[0] != (Transfer{Source: Y, Destination: X}) {
			return false
		}
		if len(load) > 2 {
			nz, ok := load[2].(SetNZ)
			return ok && nz.Src == r.Out && nz.Width == r.Width
		}
		return true
	}
	if b.Exit.Indexed == nil || len(first) != 1 {
		return false
	}
	if !(ok && stack.Pull && stack.Reg == X && stack.Width == 2-int(b.X)) && first[0] != (Transfer{Source: Y, Destination: X}) {
		return false
	}
	for _, ins := range b.Instructions[1 : n-1] {
		if len(ins) != 1 {
			return false
		}
		inc, ok := ins[0].(IncReg)
		if !ok || inc.Reg != X || inc.Delta == 0 {
			return false
		}
	}
	return true
}
