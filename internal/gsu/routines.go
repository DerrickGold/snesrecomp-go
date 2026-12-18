package gsu

import (
	"bytes"
	"math"
	"slices"
	"strings"
)

// Routine summarizes one Super FX routine for ranking candidates for a
// hand-written replacement. Every number is static: it comes from the
// decoded graph and the generated code, never from a run. A routine starts
// at a launch entry, at the literal target of a LINK call, or at a target
// of a recognized byte jump table. Its body
// follows branches, delay slots and call continuations, and ends at STOP
// and at computed transfers (returns included). Callees are separate
// routines, but their instructions count towards the path lengths.
type Routine struct {
	Entry uint32 `json:"entry"`
	Kind  string `json:"kind"` // "launch", "call" or "table"
	// Distinct guest instructions in the body, those inside a native
	// region, and those on a cycle of the body graph.
	Instructions     int `json:"instructions"`
	Native           int `json:"native"`
	LoopInstructions int `json:"loop_instructions"`
	Loops            int `json:"loops"`
	// Guest instructions from the entry to an exit on the shortest and the
	// longest path that runs each loop body once, callees included.
	PathMin int      `json:"path_min"`
	PathMax int      `json:"path_max"`
	Calls   []uint32 `json:"calls,omitempty"`
	// Regions without a direct native predecessor: each visit goes
	// through the dispatch switch.
	DispatchEntries int `json:"dispatch_entries"`
	// Helper calls in the generated native code of the body, by helper.
	Helpers map[string]int `json:"helpers,omitempty"`
	// Estimated ARM9 cycles per guest instruction, see routineModel, for
	// the body alone and for the body with every routine it calls.
	CyclesPerInstruction float64 `json:"static_cycles_per_instruction"`
	InclusiveCycles      float64 `json:"inclusive_cycles_per_instruction"`
}

// routineModel holds the weights of the static estimate, in ARM9 cycles
// with helpers in ITCM (about five cycles of call overhead each). The
// native base matches warm compiled loops on the timed DS probe; the rest
// are approximations. Instruction refills, grant sizes and polls are not
// modeled, so use the numbers to rank routines, not as predictions. An
// instruction on a cycle of the body graph counts loopWeight times.
var routineModel = struct {
	native, scalar, dispatch, hook, loopWeight float64
	helpers                                    []routineHelper
}{
	native:     5,   // an inline native instruction
	scalar:     45,  // dispatch plus an out-of-line handler
	dispatch:   30,  // switch entry and the region's entry tests
	hook:       100, // region offer to a native replacement
	loopWeight: 8,
	helpers: []routineHelper{
		{"fx_ram_word(", 12}, {"fx_ram_store_word(", 12},
		{"fx_ram_read_pair(", 14}, {"fx_ram_copy_pair(", 14},
		{"fx_ram_even_word(", 1}, {"fx_ram_store_even_word(", 1},
		{"fx_sz(", 5}, {"fx_sz8(", 5}, {"fx_flag(", 5},
		{"fx_sum16(", 9}, {"fx_sum_cv(", 9}, {"fx_sum_c(", 7},
		{"sr_gsu_linear_rom(", 14}, {"sr_gsu_linear_rom_pair(", 18},
		{"sr_product16(", 10}, {"sr_product_q15(", 10}, {"fx_product(", 10},
		{"fx_multiply(", 10}, {"fx_q15(", 12},
		{"sr_gsu_plot(", 40}, {"sr_gsu_rpix(", 40}, {"sr_gsu_color(", 10},
	},
}

type routineHelper struct {
	call   string
	cycles float64
}

// Routines computes the per-routine cost hints. It only reads the plan.
func (p *Program) Routines() []Routine {
	index := make(map[uint32]instruction, len(p.code))
	for _, i := range p.code {
		index[i.pc] = i
	}
	cost, native := p.instructionCosts()
	direct := make(map[uint32]bool)
	for _, r := range p.regions {
		for _, e := range r.edges {
			direct[e.target] = true
		}
		if r.tail != nil {
			direct[r.tail.head] = true
		}
	}
	graphs := make(map[uint32]*routineGraph)
	kinds := make(map[uint32]string)
	queue := slices.Clone(p.entries)
	for _, pc := range queue {
		kinds[pc] = "launch"
	}
	for _, t := range p.jumpTables {
		for _, target := range t.targets {
			pc := t.start&0xff0000 | uint32(target)
			if kinds[pc] == "" && index[pc].size != 0 {
				kinds[pc] = "table"
				queue = append(queue, pc)
			}
		}
	}
	for len(queue) > 0 {
		pc := queue[0]
		queue = queue[1:]
		if graphs[pc] != nil {
			continue
		}
		g := buildRoutine(pc, index)
		graphs[pc] = g
		for _, c := range g.callees() {
			if kinds[c] == "" {
				kinds[c] = "call"
			}
			queue = append(queue, c)
		}
	}
	paths := make(map[uint32][2]int)
	var pathOf func(uint32, map[uint32]bool) [2]int
	pathOf = func(entry uint32, active map[uint32]bool) [2]int {
		if v, ok := paths[entry]; ok {
			return v
		}
		if active[entry] {
			return [2]int{} // recursion: count the callee once
		}
		active[entry] = true
		g := graphs[entry]
		v := g.paths(func(callee uint32) [2]int { return pathOf(callee, active) })
		delete(active, entry)
		paths[entry] = v
		return v
	}
	// Per-instruction weight and cost, shared by the body and inclusive
	// estimates.
	type sample struct{ weight, cycles float64 }
	samples := func(g *routineGraph) map[uint32]sample {
		cyclic := g.cyclic()
		out := make(map[uint32]sample, len(g.nodes))
		for _, n := range g.nodes {
			w := 1.0
			if cyclic[n] {
				w = routineModel.loopWeight
			}
			c := routineModel.scalar
			if _, ok := native[n]; ok {
				c = cost[n]
			}
			if index[n].hook {
				c += routineModel.hook
			}
			out[n] = sample{w, c}
		}
		return out
	}
	average := func(m map[uint32]sample) float64 {
		var weighted, total float64
		for _, v := range m {
			weighted += v.weight * v.cycles
			total += v.weight
		}
		if total == 0 {
			return 0
		}
		return math.Round(100*weighted/total) / 100
	}
	var out []Routine
	entries := make([]uint32, 0, len(graphs))
	for pc := range graphs {
		entries = append(entries, pc)
	}
	slices.Sort(entries)
	for _, pc := range entries {
		g := graphs[pc]
		cyclic := g.cyclic()
		r := Routine{Entry: pc, Kind: kinds[pc], Instructions: len(g.nodes), Loops: g.backEdges()}
		v := pathOf(pc, map[uint32]bool{})
		r.PathMin, r.PathMax = v[0], v[1]
		r.Calls = g.callees()
		helpers := make(map[string]int)
		for _, n := range g.nodes {
			if cyclic[n] {
				r.LoopInstructions++
			}
			if index[n].hook {
				helpers["sr_gsu_offer_region"]++
			}
			if h, ok := native[n]; ok {
				r.Native++
				for name, k := range h {
					helpers[name] += k
				}
				if p.regions[n] != nil && !direct[n] {
					r.DispatchEntries++
				}
			}
		}
		if len(helpers) != 0 {
			r.Helpers = helpers
		}
		own := samples(g)
		r.CyclesPerInstruction = average(own)
		// Each instruction of the call closure once, at its own weight.
		closure := make(map[uint32]sample)
		seen := map[uint32]bool{pc: true}
		for work := []uint32{pc}; len(work) > 0; {
			e := work[len(work)-1]
			work = work[:len(work)-1]
			for n, v := range samples(graphs[e]) {
				if old, ok := closure[n]; !ok || v.weight > old.weight {
					closure[n] = v
				}
			}
			for _, c := range graphs[e].callees() {
				if !seen[c] {
					seen[c] = true
					work = append(work, c)
				}
			}
		}
		r.InclusiveCycles = average(closure)
		out = append(out, r)
	}
	return out
}

// instructionCosts tiles the code with regions the way straight-line
// execution enters them: a region runs to its end, where the next one
// starts. Each covered instruction gets the base cost, the helpers its
// own generated code calls, and a share of a dispatch entry.
func (p *Program) instructionCosts() (map[uint32]float64, map[uint32]map[string]int) {
	cost := make(map[uint32]float64)
	helpers := make(map[uint32]map[string]int)
	direct := make(map[uint32]bool)
	for _, r := range p.regions {
		for _, e := range r.edges {
			direct[e.target] = true
		}
	}
	for j := 0; j < len(p.code); {
		r := p.regions[p.code[j].pc]
		if r == nil {
			j++
			continue
		}
		entry := 0.0
		if !direct[r.ops[0].pc] {
			entry = routineModel.dispatch / float64(r.count)
		}
		for k := 0; k < r.count && j+k < len(p.code); k++ {
			pc := p.code[j+k].pc
			cost[pc] = routineModel.native + entry
			helpers[pc] = map[string]int{}
		}
		slot := r.prefetch().value
		for k := 0; k < len(r.ops); {
			var buf bytes.Buffer
			n := r.emitROMPair(&buf, k)
			if n == 0 {
				r.emitOperation(&buf, k, slot)
				n = 1
			}
			pc := r.ops[k].pc
			text := buf.String()
			for _, h := range routineModel.helpers {
				if c := strings.Count(text, h.call); c != 0 {
					cost[pc] += float64(c) * h.cycles
					helpers[pc][strings.TrimSuffix(h.call, "(")] += c
				}
			}
			k += n
		}
		j += r.count
	}
	return cost, helpers
}

type routineGraph struct {
	entry uint32
	nodes []uint32
	in    map[uint32]bool
	next  map[uint32][]uint32
	calls map[uint32]uint32 // call slot -> callee
}

// buildRoutine follows one routine's instructions. Prefixes are tracked
// along each path. A transfer executes its delay slot and then continues
// at its static targets. LINK followed by a literal jump is a call: the
// body continues at the return address.
func buildRoutine(entry uint32, index map[uint32]instruction) *routineGraph {
	g := &routineGraph{entry: entry, in: make(map[uint32]bool), next: make(map[uint32][]uint32), calls: make(map[uint32]uint32)}
	type state struct {
		pc  uint32
		pre operands
	}
	seen := g.in
	stack := []state{{entry, operands{}}}
	visit := func(pc uint32) bool {
		if seen[pc] {
			return false
		}
		if _, ok := index[pc]; !ok {
			return false
		}
		seen[pc] = true
		g.nodes = append(g.nodes, pc)
		return true
	}
	var head uint32 // latest loop head: WITH R15; TO R13 or IWT R13
	for len(stack) > 0 {
		s := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if !visit(s.pc) {
			continue
		}
		i := index[s.pc]
		o := nativeOp{instruction: i, operands: s.pre}
		after, linear := o.next()
		next := advance(i.pc, i.size)
		if i.op == 0x1d && s.pre.with && s.pre.src == 15 {
			head = next
		} else if i.op == 0xfd && s.pre.alt == 0 {
			head = (i.pc & 0xff0000) | uint32(i.literal)
		}
		if i.op == 0 {
			continue // STOP
		}
		if linear && !o.control() {
			g.next[s.pc] = []uint32{next}
			stack = append(stack, state{next, after})
			continue
		}
		// A transfer: the slot runs, then the static targets if any.
		g.next[s.pc] = []uint32{next}
		var targets []uint32
		switch op := i.op; {
		case op >= 5 && op <= 15:
			slotOperands := 0
			if slot, ok := index[next]; ok {
				slotOperands = slot.size - 1
			}
			targets = append(targets, advance(next, int(int8(i.literal))+slotOperands))
			if op != 5 {
				targets = append(targets, advance(next, 1))
			}
		case op == 0x3c:
			targets = append(targets, advance(next, 1))
			if head != 0 && head>>16 == i.pc>>16 {
				targets = append(targets, head)
			}
		case (op == 0xff || op == 0xaf) && s.pre.alt == 0:
			t := i.literal
			if op == 0xaf {
				t = uint16(int8(t))
			}
			target := (i.pc & 0xff0000) | uint32(t)
			if link, ok := index[advance(i.pc, -1)]; ok && link.op >= 0x91 && link.op <= 0x94 {
				g.calls[next] = target
				targets = append(targets, advance(i.pc, int(link.op&15)))
			} else {
				targets = append(targets, target)
			}
		}
		// Computed transfers (JMP, LJMP, loads into R15) end the path.
		if _, ok := index[next]; ok && !seen[next] {
			seen[next] = true
			g.nodes = append(g.nodes, next)
		}
		g.next[next] = targets
		for _, t := range targets {
			stack = append(stack, state{t, operands{}})
		}
	}
	slices.Sort(g.nodes)
	return g
}

func (g *routineGraph) callees() []uint32 {
	var out []uint32
	for _, c := range g.calls {
		if !slices.Contains(out, c) {
			out = append(out, c)
		}
	}
	slices.Sort(out)
	return out
}

// paths returns the shortest and longest instruction counts from the
// entry to an exit. An edge back to an instruction on the current path
// closes a loop and is not followed again.
func (g *routineGraph) paths(callee func(uint32) [2]int) [2]int {
	memo := make(map[uint32][2]int)
	onPath := make(map[uint32]bool)
	var walk func(uint32) [2]int
	walk = func(pc uint32) [2]int {
		if v, ok := memo[pc]; ok {
			return v
		}
		onPath[pc] = true
		self := 1
		var extra [2]int
		if c, ok := g.calls[pc]; ok {
			extra = callee(c)
		}
		best := [2]int{-1, 0}
		for _, n := range g.next[pc] {
			if onPath[n] || !g.in[n] {
				continue
			}
			v := walk(n)
			if best[0] < 0 || v[0] < best[0] {
				best[0] = v[0]
			}
			best[1] = max(best[1], v[1])
		}
		if best[0] < 0 {
			best[0] = 0
		}
		delete(onPath, pc)
		v := [2]int{self + extra[0] + best[0], self + extra[1] + best[1]}
		memo[pc] = v
		return v
	}
	return walk(g.entry)
}

func (g *routineGraph) backEdges() int {
	n := 0
	for _, from := range g.nodes {
		for _, to := range g.next[from] {
			if to <= from && g.in[to] {
				n++
			}
		}
	}
	return n
}

// cyclic marks the instructions on a cycle of the routine's graph.
func (g *routineGraph) cyclic() map[uint32]bool {
	var pcs []uint32
	var edges []graphEdge
	for _, from := range g.nodes {
		pcs = append(pcs, from)
		for _, to := range g.next[from] {
			edges = append(edges, graphEdge{from, to})
		}
	}
	return onCycle(pcs, edges)
}
