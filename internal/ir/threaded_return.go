package ir

// ThreadedReturn recognizes a handler's early returns. Next contains original
// flow block indices. Next[Take[i]] leads to the standalone RTS at RTS[i].
// The opposite arm tries the next test or declines the entire fast path.
type ThreadedReturn struct {
	Key   HandlerKey
	Nodes []CallbackNode
	RTS   []uint32
	Take  []int
}

// ThreadedReturn is a speculative plan. The backend must defer stores until
// accepting a return, guard reads against pending stores, and validate the
// live return word. On any failed check the original entry is still intact.
func (f RoutineFlow) ThreadedReturn() *ThreadedReturn {
	if f.callProofs || f.Entry < 0 || f.Entry >= len(f.Blocks) {
		return nil
	}
	const maxTests, maxWrites = 5, 4
	entry := f.Blocks[f.Entry]
	p := &ThreadedReturn{Key: HandlerKey{entry.PC, entry.M, entry.X}}
	seen := map[int]bool{}
	writes := 0
	for id := f.Entry; len(p.Nodes) < maxTests && !seen[id]; {
		seen[id] = true
		b := f.Blocks[id]
		if b.PC>>16 != entry.PC>>16 {
			break
		}
		n, ok := f.threadedPrefixNode(id)
		if !ok || n.Branch == nil || writes+n.Memory.Writes > maxWrites {
			break
		}
		// Only ordinary writes can be buffered. In particular IncMem
		// cannot be deferred as a store without its intervening read.
		if n.Memory.Writes != 0 {
			plain := 0
			for _, ins := range n.Body {
				for _, op := range ins {
					if _, _, read, write := MemoryOperand(op); write && !read {
						plain++
					}
				}
			}
			if plain != n.Memory.Writes {
				break
			}
		}
		n.Next = []int{b.Exit.Edges[0].Target, b.Exit.Edges[1].Target}
		take := 1
		if !threadedRTS(f.Blocks[n.Next[take]], entry.PC) {
			take = 0
			if !threadedRTS(f.Blocks[n.Next[take]], entry.PC) {
				break
			}
		}
		p.Nodes = append(p.Nodes, n)
		p.RTS = append(p.RTS, f.Blocks[n.Next[take]].PC)
		p.Take = append(p.Take, take)
		writes += n.Memory.Writes
		id = n.Next[1-take]
	}
	if len(p.Nodes) == 0 {
		return nil
	}
	return p
}

func threadedRTS(b FlowBlock, entryPC uint32) bool {
	e := b.Exit
	if b.PC > 0xffffff || b.PC>>16 != entryPC>>16 || e.Frame != CallerFrame ||
		e.Opaque || e.Indexed != nil || e.Call != nil || e.Return == nil || len(e.Edges) != 0 ||
		len(b.Instructions) != 1 || len(b.Instructions[0]) != 1 {
		return false
	}
	plain := func(r Return) bool {
		return !r.Long && !r.Interrupt && !r.OwnFrameWord && r.SourcePC != nil && *r.SourcePC == b.PC
	}
	op, ok := b.Instructions[0][0].(Return)
	return ok && plain(op) && plain(*e.Return)
}
