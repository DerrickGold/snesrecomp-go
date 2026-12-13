package upd77c25

import (
	"fmt"
	"strings"
)

// MaxNativePhaseNodes bounds the native transfer proof and generated body size.
const MaxNativePhaseNodes = 512

// phaseState describes control that a resumed wait phase can know without
// inspecting any arithmetic registers or its caller's hardware stack.
type phaseState struct {
	pc    int
	stack [4]int
	depth int
	ready bool
}

type phaseNode struct {
	state     phaseState
	edges     []int // fallthrough first on conditional jumps
	condition string
	normalize bool
}

type nativePhase struct {
	start int
	nodes []phaseNode
}

const verifiedDSP1SHA256 = "91e87d11e1c30d172556bed2211cce2efa94ba595f58c5d264809ef4d363a97b"

func nativeCommandPhases(p *Program, a *analysis, imageSHA string, extraLimit int) []nativePhase {
	// DSP-1 firmware as validated by the port-byte lockstep checks. These
	// addresses identify commands $04 and $06 only in this firmware revision.
	if imageSHA != verifiedDSP1SHA256 {
		return nil
	}
	// Retain the larger validated math commands. Optionally discover port
	// transfers on the same closed graph, without a per-command list.
	selected := map[int]nativePhase{}
	for _, pair := range [][2]int{{0x1f3, 0x1f7}, {0x1f7, 0x1fc}, {0x1fc, 0x000}, {0x3ac, 0x414}} {
		if phase, ok := proveNativePhase(p, a, pair[0], pair[1]); ok {
			selected[phase.start] = phase
		}
	}
	var phases []nativePhase
	for _, start := range a.waits {
		if large, ok := selected[start]; ok {
			phases = append(phases, large)
			continue
		}
		if extraLimit <= 0 {
			continue
		}
		if part, ok := provePhase(p, a, start, -1, extraLimit); ok {
			phases = append(phases, part)
		}
	}
	return phases
}

// A &= A forms Z without changing A. The following branch skips the
// doubling loop for zero. Only this guarded entry proves a bound of 16
// iterations. Other edges to the loop body still undergo ordinary cycle checks.
func guardedNormalize(p *Program, pc int) bool {
	test := p.Code[pc]
	zero := p.Code[(pc+1)&pcMask]
	bit, set, ok := flagTest(branch(zero))
	return form(test) == 0 && operand(test) == 1 && aluOp(test) == opAnd && !accB(test) &&
		dpl(test) == 0 && dph(test) == 0 && !rpDec(test) && source(test) == 1 && dest(test) == 0xd && form(zero) == formJump &&
		ok && set && bit == flagZ && doublesUntilOverflow(p, (pc+2)&pcMask)
}

// proveNativePhase accepts a bounded, acyclic graph from a wait resumed
// with RQM clear to one known wait with RQM set. Every return must pop a
// call made within the phase, and every exit must restore the stack depth.
// At most 512 nodes times 16 transfers per node (guarded normalization)
// is well below SR_UPD77C25_TRANSFER_BUDGET, even on the longest path.
func proveNativePhase(p *Program, a *analysis, start, end int) (nativePhase, bool) {
	return provePhase(p, a, start, end, MaxNativePhaseNodes)
}

// A negative end infers the sole exit from the first terminal edge.
func provePhase(p *Program, a *analysis, start, end, limit int) (nativePhase, bool) {
	phase := nativePhase{start: start}
	if limit < 1 || limit > MaxNativePhaseNodes {
		return phase, false
	}
	if !waitsForHost(p.Code[start], start) {
		return phase, false
	}
	seen := make(map[phaseState]int)
	active := make(map[phaseState]bool)
	var visit func(phaseState) (int, bool)
	visit = func(state phaseState) (int, bool) {
		if id, ok := seen[state]; ok {
			return id, !active[state]
		}
		if !a.reachable[state.pc] || len(phase.nodes) == limit {
			return 0, false
		}
		id := len(phase.nodes)
		seen[state], active[state] = id, true
		phase.nodes = append(phase.nodes, phaseNode{state: state})
		word := p.Code[state.pc]
		if state.ready && waitsForHost(word, state.pc) {
			delete(active, state)
			if end < 0 {
				end = state.pc
			}
			return id, state.pc == end && state.depth == 0
		}
		next := state
		next.pc = (state.pc + 1) & pcMask
		var condition string
		var successors []phaseState
		if guardedNormalize(p, state.pc) {
			phase.nodes[id].normalize = true
			next.pc = (state.pc + 4) & pcMask
			zero := state
			zero.pc = target(p.Code[(state.pc+1)&pcMask])
			successors = append(successors, zero)
		} else {
			switch form(word) {
			case formJump:
				code := branch(word)
				switch {
				case !definedJump(code):
					return 0, false
				case code == brCall:
					if state.depth == len(state.stack) {
						return 0, false
					}
					next.stack[state.depth] = next.pc
					next.depth++
					next.pc = target(word)
				case code == brJmp, code == 0x0b4, code == 0x0b8,
					code == brJrqm && state.ready, code == brJnrqm && !state.ready:
					next.pc = target(word)
				case code != brJrqm && code != brJnrqm:
					if condition = jumpCondition(code); condition != "" {
						taken := next
						taken.pc = target(word)
						successors = append(successors, taken)
					}
				}
			default:
				next.ready = state.ready || dest(word) == 0x6 ||
					(form(word) != formLoad && source(word) == srcDr)
				if form(word) != formLoad && returns(word) {
					if state.depth == 0 {
						return 0, false
					}
					next.depth--
					next.pc = next.stack[next.depth]
					next.stack[next.depth] = 0
				}
			}
		}
		for _, successor := range append([]phaseState{next}, successors...) {
			to, ok := visit(successor)
			if !ok {
				return 0, false
			}
			phase.nodes[id].edges = append(phase.nodes[id].edges, to)
		}
		phase.nodes[id].condition = condition
		delete(active, state)
		return id, true
	}
	_, ok := visit(phaseState{pc: start})
	return phase, ok
}

// In a proven native phase a return has a known continuation. Propagate
// flags on that graph, keeping separate results for each inlined call. At
// the host boundary the entire chip state must still be materialized.
func (phase nativePhase) liveFlags(p *Program, precise bool) []uint16 {
	const all = flagAll | flagAll<<6
	out := make([]uint16, len(phase.nodes))
	in := make([]uint16, len(phase.nodes))
	for changed := true; changed; {
		changed = false
		for i := len(phase.nodes) - 1; i >= 0; i-- {
			node := phase.nodes[i]
			var need uint16
			for _, next := range node.edges {
				need |= in[next]
			}
			// guardedNormalize starts with A &= A. Both exits define
			// A's flags from scratch and pass B's flags through. The
			// fused code tests A directly, independent of incoming flags.
			barrier := len(node.edges) == 0 || (node.normalize && !precise)
			if barrier {
				need = all
			}
			before := liveFlagsBefore(p, node.state.pc, need)
			if barrier {
				before = all
			}
			if in[i] != before {
				in[i] = before
				changed = true
			}
			out[i] = need
		}
	}
	return out
}

// liveStack computes which hardware slots are still observable after each
// node, relative to the incoming SP. The graph proof has already resolved
// each return to an internal caller. POP never reads a dynamic target here.
// Only a later call at the same depth overwrites a slot. At a join keep the
// write if any path can expose it to the host, including a snapshot.
func (phase nativePhase) liveStack(p *Program) []uint8 {
	out := make([]uint8, len(phase.nodes))
	in := make([]uint8, len(phase.nodes))
	for changed := true; changed; {
		changed = false
		for i := len(phase.nodes) - 1; i >= 0; i-- {
			node := phase.nodes[i]
			var need uint8
			if len(node.edges) == 0 {
				need = 0xf
			}
			for _, next := range node.edges {
				need |= in[next]
			}
			out[i] = need
			word := p.Code[node.state.pc]
			if form(word) == formJump && branch(word) == brCall {
				need &^= 1 << node.state.depth
			}
			if in[i] != need {
				in[i] = need
				changed = true
			}
		}
	}
	return out
}

func (phase nativePhase) emit(b *strings.Builder, p *Program, precise bool) {
	fmt.Fprintf(b, `#if defined(__GNUC__) || defined(__clang__)
__attribute__((noinline))
#endif
static void NativePhase%03x(SrUpd77c25State *s) {
    uint32_t product = s->product;
    uint16_t rp = s->rp, k = s->k, l = s->l, a = s->acc_a, b = s->acc_b;
    uint16_t tr = s->tr, trb = s->trb, sr = s->sr, dr = s->dr;
    uint8_t dp = s->dp, sp = s->sp, fa = s->flag_a, fb = s->flag_b;
    uint16_t *const ram = s->ram;
    uint32_t cycles = 0;
    (void)ram;
    goto N0;
`, phase.start)
	flags := phase.liveFlags(p, precise)
	var stack []uint8
	if precise {
		stack = phase.liveStack(p)
	}
	for id, node := range phase.nodes {
		pc := node.state.pc
		word := p.Code[pc]
		fmt.Fprintf(b, "N%d:\n", id)
		if len(node.edges) == 0 {
			fmt.Fprintf(b, "    SAVE(0x%03x); return;\n", pc)
			continue
		}
		if node.normalize {
			emitAlu(b, flags[id], word, pc, true)
			fmt.Fprintf(b, "    cycles += 2; if (!a) goto N%d;\n", node.edges[1])
			b.WriteString(`#if defined(__GNUC__) || defined(__clang__)
    {
        const uint32_t magnitude = (a & 0x8000u) ? (a ^ 0xffffu) : a;
        const unsigned steps = (unsigned)__builtin_clz((magnitude << 1) | 1u) - 15u;
        l = (uint16_t)((uint32_t)a << (steps - 1u));
        a = sr_upd77c25_add(l, l, 0u, &fa);
        product = sr_upd77c25_product(k, l);
        dp = (uint8_t)((dp & 0xf0u) | ((dp + steps) & 15u));
        cycles += 2u * steps;
    }
#else
    do {
        l = a;
        a = sr_upd77c25_add(a, a, 0u, &fa);
        product = sr_upd77c25_product(k, l);
        dp = (uint8_t)((dp & 0xf0u) | ((dp + 1u) & 15u));
        cycles += 2u;
    } while (!(fa & SR_UPD77C25_FLAG_OV0));
#endif
`)
			fmt.Fprintf(b, "    goto N%d;\n", node.edges[0])
			continue
		}
		b.WriteString("    ++cycles;\n")
		switch form(word) {
		case formJump:
			if branch(word) == brCall {
				if !precise {
					fmt.Fprintf(b, "    PUSH(0x%03x);\n", (pc+1)&pcMask)
				} else {
					// A balanced call restores the incoming SP modulo four.
					// Retain masking even for a noncanonical saved SP.
					b.WriteString("    sp &= 3u;\n")
					if stack[id]&(1<<node.state.depth) != 0 {
						fmt.Fprintf(b, "    s->stack[(sp + %du) & 3u] = 0x%03x;\n", node.state.depth, (pc+1)&pcMask)
					}
				}
			}
		case formLoad:
			fmt.Fprintf(b, "    { const uint16_t bus = 0x%04x;%s }\n", immediate(word), destination(dest(word)))
		default:
			emitAlu(b, flags[id], word, pc, true)
			if !precise && returns(word) {
				b.WriteString("    (void)POP();\n")
			}
		}
		if node.condition != "" {
			fmt.Fprintf(b, "    if (%s) goto N%d;\n", node.condition, node.edges[1])
		}
		fmt.Fprintf(b, "    goto N%d;\n", node.edges[0])
	}
	b.WriteString("}\n\n")
}
