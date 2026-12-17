package regions

import (
	"slices"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// DeviceLoop is a conditional summary, independent of device mapping.
// Anchor the iteration at a retry edge, not necessarily the SCC header.
// The poll and its original barrier stay live. Events describe the success
// path up to the next poll. No path can assume that the device is ready.
type DeviceLoop struct {
	Loop, Poll, Exit int
	DevicePoll
	Events       []StreamEvent
	Reader       *StreamReader `json:",omitempty"`
	WordTransfer *WordTransfer `json:",omitempty"`
}

// DevicePoll is the condition for a successful transfer. The register
// width is independent of both the accumulator and the payload width.
type DevicePoll struct {
	Address uint16
	Token   ir.Reg
	Width   int
}

// StreamEvent retains the order and provenance of every effect. Width tracks
// the live operand at the operation, including intermediate REP/SEP changes.
type StreamEvent struct {
	Node, Slot int
	Kind       string
	Reg        ir.Reg
	Width      int
	Delta      int `json:",omitempty"`
	// Offset is an absolute DB offset for write, or a DP operand for
	// load-indexed, step-memory and step-if-zero. Keep zero unambiguous
	// by interpreting the operand only for these operations.
	Offset uint32 `json:",omitempty"`
	LoadNZ bool   `json:",omitempty"`
}

// Protocols consume ordered, typed effects. They do not depend on block
// boundaries, instruction addresses, caller widths or emitted C names.
type transferEffect struct {
	kind         string
	reg          ir.Reg
	width, delta int
}

func (d *DeviceLoop) matches(expected ...transferEffect) bool {
	if len(d.Events) != len(expected) {
		return false
	}
	for i, want := range expected {
		e := d.Events[i]
		if (transferEffect{e.Kind, e.Reg, e.Width, e.Delta}) != want {
			return false
		}
	}
	return true
}

// WordTransfer describes a word producer with a distinct byte token,
// explicit countdown and conditional pointer carry. The offsets refer
// to the direct page at the poll, independent of its run-time base.
// Proving this shape does not discharge source mapping,
// live count aliasing, observers, interrupts or the APU timing contract.
type WordTransfer struct {
	PointerDP, CounterDP uint8
}

// WordProtocol checks the accepted iteration and the rollover write.
// There is no dependency on the first caller's M/X or the poll PC.
func (d *DeviceLoop) WordProtocol() *WordTransfer {
	if d.Token != ir.X || d.Width != 1 || d.Address != 0x2140 || d.Reader != nil ||
		!d.matches(
			transferEffect{"step", ir.X, 1, 1},
			transferEffect{"write", ir.A, 2, 0},
			transferEffect{"write", ir.X, 1, 0},
			transferEffect{"step-memory", "", 2, -1},
			transferEffect{"exit-zero", ir.ZF, 1, 0},
			transferEffect{"load-indexed", ir.Y, 2, 0},
			transferEffect{"step", ir.Y, 1, 1},
			transferEffect{"step", ir.Y, 1, 1},
			transferEffect{"step-if-zero", ir.ZF, 2, 1}) {
		return nil
	}
	e := d.Events
	p, c := e[5].Offset, e[3].Offset
	if e[1].Offset != uint32(d.Address)+1 || e[2].Offset != uint32(d.Address) ||
		!e[5].LoadNZ || p > 253 || c > 254 || e[8].Offset != p+1 || (c <= p+2 && p <= c+1) {
		return nil
	}
	return &WordTransfer{PointerDP: uint8(p), CounterDP: uint8(c)}
}

// WordStream records the block trace for one accepted, nonterminal word.
// Each of its nine instructions can start a separate block. The runtime
// accounts for polls separately and must stop before count expiry or index
// wrap, leaving the conditional pointer write entirely in scalar execution.
type WordStream struct {
	PollPC  uint32
	Address uint16
	WordTransfer
	TraceCount uint8
	TracePC    [9]uint32
}

// Word binds a proven transaction to the original graph. The rollover event
// describes the INC on the untaken side, so event PCs alone would record the
// wrong path. Follow the two nonzero edges and retain every block split.
func (d *DeviceLoop) Word(g *Graph) (WordStream, bool) {
	t := d.WordProtocol()
	if t == nil || d.WordTransfer != nil && *d.WordTransfer != *t || g == nil || d.Poll < 0 || d.Poll >= len(g.Nodes) {
		return WordStream{}, false
	}
	poll := &g.Nodes[d.Poll]
	if poll.Start.M != 0 || poll.Start.X != 1 || !poll.StateBarrier || poll.Boundary != "" ||
		poll.Owner < 0 || poll.Owner >= len(g.Nodes) || g.Nodes[poll.Owner].Boundary != "" ||
		len(poll.Next) != 2 || poll.Next[1] != d.Poll {
		return WordStream{}, false
	}
	p := WordStream{PollPC: poll.Start.Address, Address: d.Address, WordTransfer: *t}
	// This guard also applies to the skipped side arm. No observable work
	// can be excused by the runtime promise to stop short of rollover.
	local := func(id int) bool {
		if id < 0 || id >= len(g.Nodes) {
			return false
		}
		n := &g.Nodes[id]
		return n.Owner == poll.Owner && sameStatus(poll, n, true) && n.Start.Address>>16 == p.PollPC>>16 &&
			n.Start.M == 0 && n.Start.X == 1 && n.Last.M == 0 && n.Last.X == 1 &&
			n.Boundary == "" && !n.StateBarrier && !n.Tail && !n.Exit.Opaque && n.Exit.Indexed == nil &&
			n.Site == nil && n.Return == "" && len(n.External) == 0 && len(n.PCs) > 0
	}
	side := d.Events[8].Node
	if !local(side) || len(g.Nodes[side].PCs) != 1 || len(g.Nodes[side].Next) != 1 || g.Nodes[side].Next[0] != d.Poll {
		return WordStream{}, false
	}
	// Consume the nine slots in order. A cycle, skipped operation or early
	// return to the poll cannot consume this exact sequence.
	slot := 0
	for id := poll.Next[0]; id != d.Poll; {
		if !local(id) || id == side || int(p.TraceCount) >= len(p.TracePC) {
			return WordStream{}, false
		}
		n := &g.Nodes[id]
		p.TracePC[p.TraceCount] = n.Start.Address
		p.TraceCount++
		for i := range n.PCs {
			if slot >= len(d.Events) {
				return WordStream{}, false
			}
			e := d.Events[slot]
			if (e.Kind == "exit-zero" || e.Kind == "step-if-zero") && i != len(n.PCs)-1 ||
				e.Kind != "step-if-zero" && (e.Node != id || e.Slot != i) {
				return WordStream{}, false
			}
			slot++
		}
		switch d.Events[slot-1].Kind {
		case "exit-zero", "step-if-zero":
			fall := d.Exit
			if slot == len(d.Events) {
				fall = side
			}
			if len(n.Next) != 2 || n.Next[0] != fall || n.Next[1] == fall {
				return WordStream{}, false
			}
			id = n.Next[1]
		default:
			if len(n.Next) != 1 {
				return WordStream{}, false
			}
			id = n.Next[0]
		}
	}
	if slot != len(d.Events) {
		return WordStream{}, false
	}
	return p, true
}

// IPLStream is derived only for the protocol implemented by the runtime.
// The site belongs to one owner, decode stack and register-width context.
// Acceptance still requires live device, stack, mapping and observer guards.
type IPLStream struct {
	PollPC     uint32
	Address    uint16
	PointerDP  uint8
	ReturnWord uint16
	// Limit zero means natural INY rollover. CPY #0 must stay scalar.
	Limit uint16
}

func (d *DeviceLoop) IPL(pollPC uint32) (IPLStream, bool) {
	r := d.Reader
	if d.Token != ir.A || d.Width != 1 || r == nil || !r.LoadNZ || r.IndexWidth != 2 ||
		r.Width != 1 || r.Step != 1 || r.PointerDP > 0xff || d.Address != 0x2140 {
		return IPLStream{}, false
	}
	// An explicit CPY changes both the bound and the live carry. Require
	// the proven rollover arm and enough room to ever batch two bytes.
	if r.Compare != (r.Limit != 0) || r.Compare && (!r.Wrap || r.Limit < 3) {
		return IPLStream{}, false
	}
	// Comparisons preserve A. The incremented token and the prefetched
	// byte form one word. At least one iteration must remain after batching.
	// The reader advances Y and leaves a new hidden high byte for the next poll.
	if !d.matches(
		transferEffect{"step", ir.A, 1, 1},
		transferEffect{"widen", ir.A, 2, 0},
		transferEffect{"write", ir.A, 2, 0},
		transferEffect{"narrow", ir.A, 1, 0},
		transferEffect{"step", ir.X, 2, -1},
		transferEffect{"exit-zero", ir.ZF, 1, 0},
		transferEffect{"swap", ir.A, 2, 0},
		transferEffect{"read-next", ir.Y, 1, 1},
		transferEffect{"swap", ir.A, 2, 0}) || d.Events[2].Offset != uint32(d.Address) {
		return IPLStream{}, false
	}
	return IPLStream{PollPC: pollPC, Address: d.Address, PointerDP: uint8(r.PointerDP), ReturnWord: r.ReturnWord, Limit: r.Limit}, true
}

func absolutePort(s ir.SegRef) bool {
	return s.Kind == ir.AbsoluteBank && s.Offset <= 0xffff && s.AddressParameter == nil && s.Index == nil && s.Bank == nil
}

// A retry is a self-edge whose condition depends only on the fresh bus read
// compared to a live register. A data-dependent read, a substituted register
// or a write hidden in the compare invalidates the retry.
func (n *Node) retryRead(id int) (DevicePoll, bool) {
	branch, ok := n.localBranch()
	if !ok || !n.StateBarrier || n.Next[1] != id || n.Next[0] == id || branch.Flag != ir.ZF || branch.TakeIf != 0 ||
		len(n.Body) != 2 || len(n.Body[0]) != 3 || n.Start.M > 1 || n.Start.X > 1 {
		return DevicePoll{}, false
	}
	ins := n.Body[0]
	read, r := ins[0].(ir.Read)
	reg, a := ins[1].(ir.ReadReg)
	cmp, c := ins[2].(ir.Alu)
	width := 2 - int(n.Start.X)
	if reg.Reg == ir.A {
		width = 2 - int(n.Start.M)
	} else if reg.Reg != ir.X && reg.Reg != ir.Y {
		return DevicePoll{}, false
	}
	if !r || !a || !c || !absolutePort(read.Seg) || read.Width != width || read.SiteParameter != nil ||
		read.SitePC != 0 && read.SitePC != n.Start.Address || cmp.Kind != ir.Compare || cmp.Width != width || cmp.Omit != 0 || cmp.Out != nil ||
		cmp.LHS != reg.Out || cmp.RHS != read.Out || read.Out == reg.Out {
		return DevicePoll{}, false
	}
	return DevicePoll{Address: uint16(read.Seg.Offset), Token: reg.Reg, Width: width}, true
}

// Follow one transaction from a successful poll. A basic block split is
// immaterial. A call is a single event only after proving the callee's
// effects and matching its return to this precise continuation.
func (g *Graph) deviceLoop(i int) *DeviceLoop {
	l := &g.Loops[i]
	if len(l.Guards) != 0 || len(l.Calls) > 1 || len(l.Exits) != 1 || l.Exits[0].Reason != "branch" {
		return nil
	}
	d := &DeviceLoop{Loop: i, Poll: -1, Exit: l.Exits[0].To}
	for _, id := range l.Members {
		if poll, ok := g.Nodes[id].retryRead(id); ok {
			if d.Poll >= 0 {
				return nil
			}
			d.Poll, d.DevicePoll = id, poll
		}
	}
	if d.Poll < 0 {
		return nil
	}
	root := &g.Nodes[d.Poll]
	if g.Nodes[root.Owner].Boundary != "" || root.Boundary != "" || root.Exit.Opaque || root.Tail ||
		root.Site != nil || len(root.External) != 0 || root.Last.M != root.Start.M || root.Last.X != root.Start.X {
		return nil
	}
	// No other barrier is discharged by recognizing this one retry.
	seen := map[int]bool{d.Poll: true}
	m := root.Start.M
	for id := root.Next[0]; id != d.Poll; {
		if seen[id] || !slices.Contains(l.Members, id) {
			return nil
		}
		seen[id] = true
		n := &g.Nodes[id]
		if n.Owner != root.Owner || n.Start.M != m || n.Start.X != root.Start.X || n.Start.Address>>16 != root.Start.Address>>16 ||
			!sameStatus(root, n, true) || n.Boundary != "" || n.StateBarrier || n.Exit.Opaque || n.Tail || len(n.External) != 0 ||
			len(n.Body) == 0 || n.Return != "" {
			return nil
		}
		next := -1
		for slot, ins := range n.Body {
			e := StreamEvent{Node: id, Slot: slot}
			last := slot == len(n.Body)-1
			if last && (n.Last.M != m || n.Last.X != root.Start.X) {
				return nil
			}
			if len(ins) > 0 && isIndexedStreamLoad(ins, n, slot, m) {
				read := ins[0].(ir.Read)
				e.Kind, e.Reg, e.Width, e.Offset = "load-indexed", ir.Y, read.Width, read.Seg.Offset
				e.LoadNZ = len(ins) == 3
			} else if len(ins) == 2 {
				src, a := ins[0].(ir.ReadReg)
				dst, b := ins[1].(ir.Write)
				width := 2 - int(n.Start.X)
				if src.Reg == ir.A {
					width = 2 - int(m)
				} else if src.Reg != ir.X && src.Reg != ir.Y {
					return nil
				}
				if !a || !b || !absolutePort(dst.Seg) || dst.Src != src.Out || dst.Width != width {
					return nil
				}
				e.Kind, e.Reg, e.Width, e.Offset = "write", src.Reg, dst.Width, dst.Seg.Offset
			} else if len(ins) == 1 {
				switch op := ins[0].(type) {
				case ir.IncMem:
					if !directStep(op, m) {
						return nil
					}
					e.Kind, e.Width, e.Delta, e.Offset = "step-memory", op.Width, op.Delta, op.Seg.Offset
				case ir.IncReg:
					e.Kind, e.Reg, e.Width, e.Delta = "step", op.Reg, 2-int(n.Start.X), op.Delta
					if op.Reg == ir.A {
						e.Width = 2 - int(m)
					} else if op.Reg != ir.X && op.Reg != ir.Y {
						return nil
					}
				case ir.RepFlags:
					if op.Mask != 0x20 || m != 1 {
						return nil
					}
					e.Kind, e.Reg, e.Width, m = "widen", ir.A, 2, 0
				case ir.SepFlags:
					if op.Mask != 0x20 || m != 0 {
						return nil
					}
					e.Kind, e.Reg, e.Width, m = "narrow", ir.A, 1, 1
				case ir.ExchangeAccumulatorBytes:
					e.Kind, e.Reg, e.Width = "swap", ir.A, 2
				case ir.CondBranch:
					_, ok := n.localBranch()
					if !last || !ok || op.Flag != ir.ZF || op.TakeIf != 0 {
						return nil
					}
					if id == l.Exits[0].At {
						if n.Next[0] != d.Exit {
							return nil
						}
						e.Kind, e.Reg, e.Width = "exit-zero", ir.ZF, 1
					} else {
						// Retain the conditional write itself. Only a consumer
						// that proves a nonzero result may skip the side arm.
						side := n.Next[0]
						if seen[side] || !slices.Contains(l.Members, side) || !g.readerNode(side) {
							return nil
						}
						w := &g.Nodes[side]
						if w.Owner != root.Owner || !sameStatus(root, w, true) || w.Start.Address>>16 != root.Start.Address>>16 ||
							w.Start.M != m || w.Start.X != root.Start.X || w.Last != w.Start ||
							w.Site != nil || w.Return != "" || len(w.Next) != 1 || w.Next[0] != n.Next[1] ||
							len(w.Exit.Edges) != 1 || w.Exit.Edges[0].Kind != ir.FlowNext || len(w.Body) != 1 {
							return nil
						}
						inc, valid := single[ir.IncMem](w.Body[0])
						if !valid || !directStep(inc, m) {
							return nil
						}
						seen[side] = true
						e = StreamEvent{Kind: "step-if-zero", Reg: ir.ZF, Node: side, Slot: 0, Width: inc.Width, Delta: inc.Delta, Offset: inc.Seg.Offset}
					}
					next = n.Next[1]
				case ir.Call:
					if !last || len(l.Calls) != 1 || d.Reader != nil || id != l.Calls[0].At || m != 1 || op.Indirect || op.Long {
						return nil
					}
					r := g.StreamReader(id)
					if r == nil || r.Resume != l.Calls[0].Resume || r.Fragment != l.Calls[0].Fragment {
						return nil
					}
					e.Kind, e.Reg, e.Width, e.Delta = "read-next", ir.Y, r.Width, r.Step
					d.Reader = r
					next = r.Resume
				default:
					return nil
				}
			} else {
				return nil
			}
			d.Events = append(d.Events, e)
		}
		if next < 0 {
			if n.Site != nil || len(n.Next) != 1 || len(n.Exit.Edges) != 1 || n.Exit.Edges[0].Kind != ir.FlowNext {
				return nil
			}
			next = n.Next[0]
		}
		id = next
	}
	if m != root.Start.M || len(seen) != len(l.Members) || (d.Reader != nil) != (len(l.Calls) == 1) {
		return nil
	}
	return d
}

func directStep(op ir.IncMem, m uint8) bool {
	return op.Seg.Offset <= 255 && op.Seg == (ir.SegRef{Kind: ir.Direct, Offset: op.Seg.Offset}) && op.Width == 2-int(m)
}

func isIndexedStreamLoad(body []ir.Op, n *Node, slot int, m uint8) bool {
	ld, ok := body[0].(ir.Read)
	return ok && ld.Seg.Kind == ir.DPIndirectLong && ld.Seg.Offset <= 255 && ld.Seg.Bank == nil &&
		ld.Seg.Index != nil && *ld.Seg.Index == ir.Y && ld.Seg.AddressParameter == nil && ld.SiteParameter == nil &&
		(ld.SitePC == 0 || slot < len(n.PCs) && n.PCs[slot] == ld.SitePC) &&
		ld.Width == 2-int(m) && readerLoad(body, ir.A, ld.Out, ld.Width)
}
