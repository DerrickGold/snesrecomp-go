package gsu

import (
	"fmt"
	"io"
	"math/bits"
)

// The entry prefix may consume its incoming values before replacing
// them. Each accepted register must be defined again on that same path
// before any observer. Consequently the rest of the block sees exactly
// its usual state. The exit suffix has the dual requirement: no observer
// between the last definition and the direct edge.
//
// Only R0..R11 use the explicit get/put interface throughout. LOOP,
// the ROM latch and the instruction pipeline still use their real state.
const edgeRegisters uint16 = (1 << 12) - 1

type edgeWindow struct {
	prefix, suffix uint16
}

func (r *region) edgeWindow() edgeWindow {
	var v edgeWindow
	if r == nil || r.joinAt != 0 || len(r.joins) != 0 || r.tail != nil || r.stream != nil || r.division != nil {
		return v
	}
	open := true
	for j := 0; j < len(r.ops); j++ {
		o := r.ops[j]
		// A paired ROM operation can produce several results in one
		// helper. Keep the whole bundle outside both windows.
		n := r.romPairCount(j)
		if n != 0 || o.ramBarrier() || o.hook || o.op == 0x9f && !o.q15 {
			open = false
			v.suffix = 0
			if n > 0 {
				j += n - 1
			}
			continue
		}
		defs := o.registerWrites() & edgeRegisters
		if open {
			v.prefix |= defs
		}
		v.suffix |= defs
	}
	return v
}

// EnableEdgeLocals gives existing native edges a register interface.
// A credit check still guards the complete successor. There is no
// dirty mask in the generated program and no additional region copy.
// Edges that cannot enter the receiver publish pending values normally.
// Plan after optional specializations so they retain first refusal.
func (p *Program) EnableEdgeLocals() {
	if p.Report.EdgeLocalWrites != 0 {
		return
	}
	windows := make(map[uint32]edgeWindow, len(p.regions))
	for pc, r := range p.regions {
		windows[pc] = r.edgeWindow()
	}
	for pc, r := range p.regions {
		for i := range r.edges {
			e := &r.edges[i]
			if e.bulk || e.plotBridge {
				continue
			}
			pass := windows[pc].suffix & windows[e.target].prefix
			if pass == 0 {
				continue
			}
			e.forward = pass
			r.outRegs |= pass
			p.regions[e.target].inRegs |= pass
			p.Report.EdgeLocalLinks++
		}
	}
	for _, r := range p.regions {
		if r.inRegs|r.outRegs == 0 {
			continue
		}
		r.localRegs |= r.inRegs | r.outRegs
		p.Report.EdgeLocalWrites += bits.OnesCount16(r.outRegs)
		// Read the edge parameter up to and including its first
		// definition. In-place updates consume their previous value.
		incoming := r.inRegs
		for j := 0; incoming != 0; j++ {
			o := &r.ops[j]
			o.localRead |= incoming
			incoming &^= o.registerWrites()
		}
		// Only retarget the final definition and subsequent reads.
		// The original local plan already handles interior lifetimes.
		outgoing := r.outRegs
		for j := len(r.ops) - 1; outgoing != 0; j-- {
			o := &r.ops[j]
			o.edgeWrite = outgoing & o.registerWrites()
			o.localWrite |= o.edgeWrite
			outgoing &^= o.edgeWrite
			o.localRead |= outgoing
		}
		for j := range r.edges {
			r.edges[j].inputs = p.regions[r.edges[j].target].inRegs
		}
	}
}

func emitRegs(w io.Writer, regs uint16, pattern string) {
	for m := regs; m != 0; m &= m - 1 {
		fmt.Fprintf(w, pattern, bits.TrailingZeros16(m))
	}
}

// Ordinary entries and unmodified edges start with the published state.
// A forwarding jump initializes all the same parameters before entering.
func (r *region) receive(w io.Writer) {
	if r.inRegs == 0 {
		return
	}
	emitRegs(w, r.inRegs, "            edge_r%[1]d = g->r[%[1]d];\n")
	fmt.Fprintf(w, "        carried_%02x: ;\n", r.ops[0].pc)
	// An incoming value can die on the first write. Leave that elimination
	// to the C compiler, including operands removed by flag liveness.
	emitRegs(w, r.inRegs, "            tmp%[1]d = edge_r%[1]d; (void)tmp%[1]d;\n")
}

func (r *region) publish(w io.Writer, except uint16) {
	emitRegs(w, r.outRegs&^except, "            g->r[%[1]d] = tmp%[1]d;\n")
}

func (r *region) transfer(w io.Writer, e regionEdge) {
	r.publish(w, e.forward)
	if e.forward == 0 {
		fmt.Fprintf(w, "                goto block_%02x;\n", e.target)
		return
	}
	// Another predecessor may supply a different subset.
	emitRegs(w, e.inputs&^e.forward, "                edge_r%[1]d = g->r[%[1]d];\n")
	emitRegs(w, e.forward, "                edge_r%[1]d = tmp%[1]d;\n")
	for m := e.forward; m != 0; m &= m - 1 {
		fmt.Fprintf(w, "                SR_GSU_ACCOUNT(g, 0x%06xu, SR_GSU_WORK_LOCAL, 0);\n", r.ops[0].pc)
	}
	fmt.Fprintf(w, "                goto carried_%02x;\n", e.target)
}
