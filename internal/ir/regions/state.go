package regions

import (
	"math/bits"
	"slices"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// Next and Taken refer to the specialized nodes, not the input graph. Zero
// is a completed iteration. A retry restarts just the current iteration.
const (
	Retry = -1
	Leave = -2
)

// StatePlan is a private copy of a subgraph. Shared entry points and public
// continuations retain their original bodies. Each invocation has a distinct
// return continuation and stack offset, including repeated calls to one child.
type StatePlan struct {
	MultiExit bool           `json:",omitempty"`
	Dispatch  *DispatchPlan  `json:",omitempty"`
	Fill      *FillPlan      `json:",omitempty"`
	Scatter   *ScatterPlan   `json:",omitempty"`
	Algorithm *AlgorithmPlan `json:",omitempty"`
	Memory    *MemoryPlan    `json:",omitempty"`
	Traversal *TraversalPlan `json:",omitempty"`
	PDepth    uint8          `json:",omitempty"`
	PStack    uint32         `json:",omitempty"`
	Recovery  *RecoveryPlan  `json:",omitempty"`
	Addresses *AddressPlan   `json:",omitempty"`
	// Additional typed continuations use Leave-index. A zero result always
	// invokes the original code at the entry, never at an invented label.
	Exits []StateExit `json:",omitempty"`
	Kind  string      `json:",omitempty"`

	Helper                                              string `json:",omitempty"`
	Owner, Header, Exit                                 int
	Root, End                                           ir.HandlerKey
	Blocks                                              []StateNode
	StackBytes, MaxDepth, UndoWords                     int
	CheckDB, Binary                                     bool
	Inputs, Outputs                                     ir.ContinuationState
	Calls, RemovedWrites, CrossBlockWrites, LocalWrites int
}

type StateNode struct {
	assumeX                                        bool
	XWidths                                        []uint8 `json:"-"`
	effects                                        []ir.RegionEffect
	Widths                                         []uint8 `json:"-"`
	Node                                           int
	PC, Last                                       uint32
	Next, Taken                                    int
	Branch                                         *ir.CondBranch `json:",omitempty"`
	CallBytes, StackIn, StackOut, StackPeak, Depth int
	Return                                         bool      `json:",omitempty"`
	Body                                           [][]ir.Op `json:"-"`
	Inputs, Outputs                                ir.ContinuationState
	RemovedWrites, CrossBlockWrites, LocalWrites   int
}

type expansion struct {
	nonzero                     bool
	traversal, cycle, algorithm bool
	graph                       *Graph
	root, exit, visits          int
	m, x                        uint8
	continuations               map[int]*step
	header                      *step
	check                       *LoopCheck
}
type frame struct {
	entryM      byte
	scope       *Region
	caller      *step
	depth, base int
	seen        map[int]*step
}

type step struct {
	StateNode
	continuation  int
	next, taken   *step
	ready, active bool
}

var leave = &step{ready: true}

// Expansion is partial. An unrepresentable arm gets an explicit rollback,
// never a synthetic continuation. Bound code growth separately from discovery.
const (
	maxStateDepth           = 6
	maxStateStack           = 32
	maxStateBlocks          = 128
	maxNestedFragmentBlocks = 32
	maxStateInstructions    = 320
	maxStateWrites          = 32
	maxStateVisits          = 2048
)

// Each level includes all the preceding proofs. Local graph-state
// segments remain an independent option at every level.
type planLevel uint8

const (
	planCalls planLevel = iota
	planExits
	planTraversal
	planMemory
)

func (g *Graph) StatePlans() map[ir.HandlerKey][]*StatePlan {
	return g.planState(false, planCalls)
}

// GraphPlans preserves every original cross-call specialization. The
// remaining graph can use shorter regions between observable operations.
func (g *Graph) GraphPlans() map[ir.HandlerKey][]*StatePlan {
	return g.planState(true, planCalls)
}

// TraversalPlans extends the ordinary call planner before local segments are claimed.
func (g *Graph) TraversalPlans(wide bool) map[ir.HandlerKey][]*StatePlan {
	return g.planState(wide, planTraversal)
}

// MemoryPlans gives complete, preflighted local loops priority over
// speculative local segments, after handling existing cross-call plans.
func (g *Graph) MemoryPlans(wide bool) map[ir.HandlerKey][]*StatePlan {
	return g.planState(wide, planMemory)
}

func (g *Graph) planState(wide bool, level planLevel) map[ir.HandlerKey][]*StatePlan {
	g.Profit = nil
	if profile := g.Policy.Profile; profile != nil {
		// Run the exact legality checks before spending budget. The second
		// pass replans cold regions normally, including newly exposed children.
		trial := *g
		trial.Loops = slices.Clone(g.Loops)
		trial.Policy.Profile = nil
		trial.planState(false, level)
		previous := g.Policy.Hot
		defer func() { g.Policy.Hot = previous }()
		g.Policy.Hot, g.Profit = profile.rank(trial.State)
	}
	recoverCuts := level >= planExits
	g.State, g.Segments = nil, nil
	plans := map[ir.HandlerKey][]*StatePlan{}
	for i := range g.Loops {
		l := &g.Loops[i]
		check := &LoopCheck{}
		l.Check = check
		p, why := g.callLoop(l, check, recoverCuts, false, nil)
		if level >= planTraversal && len(l.Calls) > 0 {
			// A failed extended proof must leave the old plan intact.
			extra := &LoopCheck{}
			next, reason := g.callLoop(l, extra, true, true, g.indexedLoop(i))
			if next != nil && (p == nil || next.Traversal != nil || len(next.Blocks) > len(p.Blocks)) {
				p, why, check = next, reason, extra
				l.Check = check
			}
		}
		check.Result = why
		if p != nil {
			g.State = append(g.State, p)
		}
	}
	if level >= planMemory {
		g.addMemoryLoops()
	}
	if wide {
		g.addSegments()
	}
	for _, p := range g.State {
		if recoverCuts && p.Recovery == nil {
			p.Recovery = &RecoveryPlan{}
		}
		key := g.Nodes[p.Owner].Start
		plans[key] = append(plans[key], p)
	}
	return plans
}

func (g *Graph) callLoop(l *Loop, check *LoopCheck, recoverCuts, traversal bool, index *IndexedLoop) (*StatePlan, string) {
	if len(l.Entries) != 1 {
		return nil, "entry-count"
	}
	if len(l.Guards) != 0 {
		return nil, "callback"
	}
	if len(l.Calls) == 0 {
		return nil, "no-call"
	}
	header := l.Entries[0]
	root := g.Nodes[header]
	exit := -1
	var extra []int
	for _, e := range l.Exits {
		if e.Reason != "branch" {
			continue
		}
		if e.To < 0 {
			return nil, "multiple-exits"
		}
		if exit >= 0 && exit != e.To {
			if !recoverCuts || !g.Policy.MultiExit || !g.Policy.allow(root.Start) {
				return nil, "multiple-exits"
			}
			if !slices.Contains(extra, e.To) {
				extra = append(extra, e.To)
			}
			continue
		}
		exit = e.To
	}
	if exit < 0 {
		return nil, "no-branch-exit"
	}
	if g.Nodes[exit].Owner != root.Owner || !sameStatus(&root, &g.Nodes[exit], traversal) {
		return nil, "exit-context"
	}
	end := g.Nodes[exit].Start
	if root.Start.M != end.M || root.Start.X != end.X {
		return nil, "exit-width"
	}
	b := expansion{traversal: traversal, graph: g, root: header, exit: exit, m: root.Start.M, x: root.Start.X, check: check}
	var exits []StateExit
	if len(extra) != 0 {
		b.continuations = map[int]*step{}
		exits = append(exits, StateExit{Node: exit, Key: end})
		for _, id := range extra {
			target := &g.Nodes[id]
			if target.Owner != root.Owner || !sameStatus(&root, target, traversal) || target.Start.M != root.Start.M || target.Start.X != root.Start.X || target.Start.Address>>16 != root.Start.Address>>16 {
				return nil, "exit-context"
			}
			b.continuations[id] = &step{ready: true, continuation: Leave - len(exits)}
			exits = append(exits, StateExit{Node: id, Key: target.Start})
		}
	}
	start := b.expand(&frame{scope: &l.Region, seen: map[int]*step{}}, header, 0)
	if b.visits > maxStateVisits {
		return nil, "visit-budget"
	}
	if start == nil {
		if check.Cut != "" {
			return nil, check.Cut
		}
		return nil, "no-closed-path"
	}
	p := &StatePlan{Exits: exits, MultiExit: len(extra) > 0, PDepth: root.PDepth, PStack: root.PStack, Owner: root.Owner, Header: header, Exit: exit, Root: root.Start, End: end}
	if why := p.flatten(start, b.cycle); why != "" {
		return nil, why
	}
	if recoverCuts {
		g.recover(p)
	}
	if !p.solveStateRounds(g.Policy.Rounds) {
		return nil, "no-state-saving"
	}
	if traversal && !g.planTraversal(p, b.cycle, index) && (b.cycle || p.hasTable()) {
		return nil, "unproven-window"
	}
	return p, "selected"
}

func (b *expansion) stop(id int, why string) *step {
	if b.check.Cut == "" {
		b.check.Cut = why
		b.check.CutPC = b.graph.Nodes[id].Start.Address
	}
	return nil
}

func (b *expansion) expand(f *frame, id, stack int) *step {
	if f.depth == 0 {
		if end := b.continuations[id]; end != nil {
			if stack != 0 {
				return b.stop(id, "exit-stack")
			}
			return end
		}
		if id == b.exit {
			if stack == 0 {
				return leave
			}
			return b.stop(id, "exit-stack")
		}
		if id == b.root && b.header != nil {
			if stack == 0 {
				return b.header
			}
			return b.stop(id, "header-stack")
		}
	}
	if old, ok := f.seen[id]; ok {
		if old != nil && old.active && f.depth != 0 && b.traversal && old.StackIn == stack {
			// A nested backedge is legal only if every access on every
			// path can run without rollback, checked after expansion.
			b.cycle = true
			return old
		}
		if old != nil && old.ready && old.StackIn == stack {
			return old
		}
		return b.stop(id, "inner-cycle-or-stack") // internal cycle or incompatible incoming stack
	}
	if len(f.seen) >= maxStateBlocks || !slices.Contains(f.scope.Members, id) {
		return b.stop(id, "scope-or-size")
	}
	b.visits++
	if b.visits > maxStateVisits {
		return b.stop(id, "visit-budget")
	}
	n := &b.graph.Nodes[id]
	var leaf int
	var external bool
	if b.algorithm && f.depth > 0 && len(n.External) != 0 {
		if leaf, external = b.graph.returnLeaf(n); external {
			local := *n
			local.External = nil
			local.Next = []int{n.Next[0], leaf}
			n = &local
		}
	}
	if (!b.algorithm && (n.Start.X != b.x || n.Last.X != b.x)) ||
		!sameStatus(&b.graph.Nodes[b.root], n, b.traversal && f.depth == 0) || n.Boundary != "" || n.Exit.Opaque || n.StateBarrier || len(n.External) > 0 || len(n.Body) == 0 {
		if n.Boundary != "" {
			return b.stop(id, n.Boundary)
		}
		if n.StateBarrier {
			return b.stop(id, "observer")
		}
		if n.Start.X != b.x || n.Last.X != b.x {
			return b.stop(id, "index-width")
		}
		return b.stop(id, "state-boundary")
	}
	q := &step{StateNode: StateNode{Node: id, PC: n.Start.Address, Last: n.Last.Address, StackIn: stack, Depth: f.depth}}
	f.seen[id] = q
	q.active = true
	defer func() { q.active = false }()
	if id == b.root && f.depth == 0 {
		b.header = q
	}
	body := n.Body
	last := body[len(body)-1]
	if len(last) == 1 {
		switch op := last[0].(type) {
		case ir.CondBranch:
			if _, ok := ir.RegionFlagUse(op); !ok || len(n.Next) != 2 || n.Exit.Edges[0].Kind != ir.FlowNext || n.Exit.Edges[1].Kind != ir.FlowTaken {
				return b.stop(id, "branch-form")
			}
			q.Branch = &op
		case ir.Call:
			if n.Site == nil {
				return b.stop(id, "call-form")
			}
		case ir.Return:
			if n.Return == "" {
				return b.stop(id, "return-form")
			}
		case ir.Goto:
			if len(n.Next) != 1 || n.Exit.Edges[0].Kind != ir.FlowJump {
				return b.stop(id, "jump-form")
			}
		default:
			goto payload
		}
		body = body[:len(body)-1]
	}
payload:
	q.Body = body
	m, x := n.Start.M, n.Start.X
	for pos, ins := range body {
		checker := ir.RegionInstruction
		if b.traversal {
			checker = ir.TraversalInstruction
			if fixed, changed := canonicalLowRAM(ins); changed {
				if &q.Body[0] == &body[0] {
					q.Body = slices.Clone(body)
				}
				ins = fixed
				q.Body[pos] = ins
			}
		}
		var e ir.RegionEffect
		var ok bool
		if b.algorithm {
			q.XWidths = append(q.XWidths, x)
			e, x, ok = algorithmInstruction(ins, m, x)
		} else {
			e, ok = checker(ins, m, x)
		}
		q.Widths = append(q.Widths, m)
		q.effects = append(q.effects, e)
		m = e.NextM
		if !ok {
			return b.stop(id, "instruction")
		}
		if e.Stack.Pull {
			stack -= e.Stack.Width
		} else {
			stack += e.Stack.Width
		}
		q.StackPeak = max(q.StackPeak, stack)
		if stack < f.base || stack > maxStateStack {
			return b.stop(id, "stack")
		}
	}
	q.StackOut = stack
	// Width changes can span blocks, but calls, returns and both public
	// endpoints have the entry contract. Never infer a width from one arm.
	if !b.traversal && (n.Site != nil || n.Return != "") && m != b.m {
		return b.stop(id, "width-contract")
	}
	for _, to := range n.Next {
		if b.graph.Nodes[to].Start.M != m || b.algorithm && b.graph.Nodes[to].Start.X != x {
			return b.stop(id, "width-edge")
		}
	}
	switch {
	case n.Site != nil:
		if b.algorithm && (x != b.x || n.Site.Kind != "jsr") {
			return b.stop(id, "call-contract")
		}
		if len(body) == len(n.Body) || f.depth >= maxStateDepth || n.Site.Entry < 0 {
			return b.stop(id, "call-depth-or-target")
		}
		var call *Invoke
		for i := range f.scope.Calls {
			c := &f.scope.Calls[i]
			to := b.graph.Nodes[c.Resume].Start
			if c.At != id || !b.algorithm && to.M != m || to.X != b.x {
				continue
			}
			if call != nil {
				return b.stop(id, "ambiguous-resume")
			}
			call = c
		}
		if call == nil || b.graph.Nodes[n.Site.Entry].Start.M != m || b.algorithm && b.graph.Nodes[n.Site.Entry].Start.X != x {
			return b.stop(id, "call-width-or-resume")
		}
		resume := b.expand(f, call.Resume, stack)
		if resume == nil {
			return b.stop(id, "continuation")
		}
		q.CallBytes = ir.CallFrameAt(n.Last.Address, n.Site.Kind == "jsl").Bytes
		if stack+q.CallBytes > maxStateStack {
			return b.stop(id, "stack")
		}
		frag := &b.graph.Fragments[call.Fragment]
		// Keep a large secondary dispatch tree as a guarded side exit. A
		// sibling returning path can still close the enclosing cycle.
		if f.depth > 0 && !b.algorithm && len(frag.Members) > maxNestedFragmentBlocks {
			return b.stop(id, "nested-budget")
		}
		child := frame{entryM: b.graph.Nodes[call.Resume].Start.M, scope: &frag.Region, caller: resume, base: stack + q.CallBytes, depth: f.depth + 1, seen: map[int]*step{}}
		q.next = b.expand(&child, frag.Entry, child.base)
	case n.Return != "":
		if len(body) == len(n.Body) || f.caller == nil || stack != f.base || m != f.entryM || (b.algorithm && (x != b.x || n.Return != "rts")) {
			return b.stop(id, "return-stack")
		}
		q.Return = true
		q.next = f.caller
	case q.Branch != nil:
		if b.nonzero && x == 1 && q.Branch.Flag == ir.ZF && len(q.Body) > 0 {
			test := q.Body[len(q.Body)-1]
			if testOp, ok := immediateOp(test, ir.Compare); ok && testOp.Literal.Value == 0 && testOp.Reg.Reg == ir.X && testOp.ALU.Width == 1 && testOp.ALU.Omit == 0 && !external {
				// Tentative until the forward token proof below has verified
				// that every predecessor still holds the guarded entry X.
				q.assumeX = true
				q.next = b.expand(f, n.Next[1-q.Branch.TakeIf], stack)
				q.Branch = nil
				break
			}
		}
		q.next = b.expand(f, n.Next[0], stack)
		if external {
			// The edge preserves the current frame. Never manufacture
			// another JSR image for a branch to an out-of-line RTS.
			tail := *f
			tail.seen = map[int]*step{}
			tail.scope = &Region{Members: []int{leaf}}
			q.taken = b.expand(&tail, leaf, stack)
		} else {
			q.taken = b.expand(f, n.Next[1], stack)
		}
	case len(n.Next) == 1:
		if len(body) == len(n.Body) && n.Exit.Edges[0].Kind != ir.FlowNext {
			return b.stop(id, "edge")
		}
		q.next = b.expand(f, n.Next[0], stack)
	}
	if q.next == nil && q.taken == nil {
		return b.stop(id, "dead-end")
	}
	q.ready = true
	return q
}

// Bound rollback storage for acyclic paths between header visits. A nested
// cycle is valid only after the planner proves that no rollback is needed.
// Require a returning call on a backedge in either case.
func (p *StatePlan) flatten(start *step, cycle bool) string {
	ids := map[*step]int{nil: Retry, leave: Leave}
	var visit func(*step) int
	var stores []int
	var insns int
	exit := false
	visit = func(q *step) int {
		if q != nil && q.continuation < Leave {
			exit = true
			return q.continuation
		}
		if id, ok := ids[q]; ok {
			if id == Leave {
				exit = true
			}
			return id
		}
		id := len(p.Blocks)
		ids[q] = id
		p.Blocks = append(p.Blocks, q.StateNode)
		p.MaxDepth = max(p.MaxDepth, q.Depth)
		p.StackBytes = max(p.StackBytes, q.StackPeak, q.StackIn, q.StackOut+q.CallBytes)
		if q.CallBytes != 0 {
			p.Calls++
		}
		n := 0
		insns += len(q.Body)
		for _, e := range q.effects {
			n += e.Stores
			p.CheckDB = p.CheckDB || e.CheckDB
			p.Binary = p.Binary || e.Decimal
		}
		stores = append(stores, n)
		next, taken := visit(q.next), visit(q.taken)
		p.Blocks[id].Next, p.Blocks[id].Taken = next, taken
		return id
	}
	visit(start)
	if !exit {
		return "no-live-exit"
	}
	if p.Calls == 0 {
		return "no-inlined-call"
	}
	if p.Algorithm != nil {
		if len(p.Blocks) > 320 || insns > 1200 {
			return "algorithm-size"
		}
		for _, n := range p.Blocks {
			if n.Next == Retry || n.Branch != nil && n.Taken == Retry {
				return "incomplete"
			}
		}
		p.Algorithm.Instructions = insns
		return ""
	}
	if len(p.Blocks) > maxStateBlocks {
		return "block-budget"
	}
	if insns > maxStateInstructions {
		return "instruction-budget"
	}
	type path struct {
		back, call bool
		writes     int
	}
	done := make(map[int]path)
	var check func(int) path
	check = func(i int) path {
		if i < 0 {
			return path{}
		}
		if r, ok := done[i]; ok {
			return r
		}
		// For a nested cycle this computes reachability only. No finite
		// undo buffer is valid, so a subsequent complete proof is mandatory.
		if cycle {
			done[i] = path{}
		}
		b := p.Blocks[i]
		var r path
		for _, dst := range []int{b.Next, b.Taken} {
			t := path{back: dst == 0}
			if dst > 0 {
				t = check(dst)
			}
			r.back = r.back || t.back
			r.call = r.call || t.call || (t.back && b.CallBytes != 0)
			r.writes = max(r.writes, t.writes)
		}
		r.writes += stores[i]
		done[i] = r
		return r
	}
	r := check(0)
	p.UndoWords = r.writes
	if !r.call {
		return "no-call-on-backedge"
	}
	if r.writes > maxStateWrites {
		return "write-budget"
	}
	return ""
}

func writeDelta(a, b []ir.Op, m, x uint8, memory bool) int {
	if len(a) == 0 {
		return 0
	}
	checker := ir.TraversalInstruction
	if memory {
		checker = ir.MemoryInstruction
	}
	x1, _ := checker(a, m, x)
	x2, _ := checker(b, m, x)
	return x1.Writes - x2.Writes
}

// Solve over the expanded graph, including call and return edges. The prior
// header snapshot is observable on a failed iteration. Retry edges discard
// all speculative definitions. Normal exits expose the full CPU state.
func (p *StatePlan) solveState() bool { return p.solveStateRounds(false) }

func (p *StatePlan) solveStateRounds(rounds bool) bool {
	t := make([]ir.StateVertex, len(p.Blocks))
	branch := make([]ir.ContinuationState, len(p.Blocks))
	x := p.Root.X
	var outputs ir.ContinuationState
	for i, b := range p.Blocks {
		for _, e := range b.effects {
			t[i].Use |= e.Uses &^ t[i].Def
			t[i].Def |= e.Defs
			outputs |= e.Defs
		}
		if b.Branch != nil {
			branch[i], _ = ir.RegionFlagUse(*b.Branch)
			t[i].Observe = branch[i]
		}
	}
	// Cross-call continuations expose the entire changed state. Preserve
	// incoming definitions at a restart point even when a later instruction
	// normally overwrites them before returning.
	if p.Recovery != nil && p.Kind == "" {
		for i := range p.Exits {
			p.Exits[i].Dirty = outputs
		}
	}
	for i, b := range p.Blocks {
		for _, dst := range []int{b.Next, b.Taken} {
			switch {
			case dst == Retry: // speculative effects are undone
			case dst <= Leave && len(p.Exits) > 0:
				t[i].Observe |= p.Exits[Leave-dst].Dirty
			case dst == Leave:
				t[i].Observe |= outputs
			default:
				// A preflighted memory loop cannot retry at a later
				// header. Only its ordinary successor can observe this edge.
				if dst == 0 && p.Memory == nil || p.Recovery != nil && p.Recovery.Restarts[dst] != 0 {
					t[i].Observe |= outputs
				}
				t[i].Next = append(t[i].Next, dst)
			}
		}
	}
	solver := ir.NewStateSolver(t)
	var dead [][]bool
	if rounds {
		dead = p.deadProducers(t, solver)
	}
	for i := range p.Blocks {
		p.Blocks[i].Inputs, p.Blocks[i].Outputs = t[i].In, t[i].Out
	}
	p.Inputs = ir.CPUFields(p.Blocks[0].Inputs)
	p.Outputs = ir.CPUFields(outputs)
	// P is updated by masks. Preserve the other packed bits, independently
	// of the live flag mirrors, even if every tracked packed bit is dead.
	p.Inputs |= p.Outputs & ir.ChangedP
	for i := range p.Blocks {
		b := &p.Blocks[i]
		live, local := b.Outputs, outputs|branch[i]
		result := slices.Clone(b.Body)
		for j := len(b.Body) - 1; j >= 0; j-- {
			ins := b.Body[j]
			e := b.effects[j]
			m := e.M
			step := ir.RegionStep(ins, live)
			alone := ir.RegionStep(ins, local)
			if dead != nil && dead[i][j] {
				step.Ops = nil
			} else {
				live = e.Uses | (live &^ e.Defs)
			}
			result[j] = step.Ops
			b.RemovedWrites += writeDelta(ins, step.Ops, m, x, p.Memory != nil)
			b.CrossBlockWrites += writeDelta(alone.Ops, step.Ops, m, x, p.Memory != nil)
			b.LocalWrites += e.Writes
			local = e.Uses | (local &^ e.Defs)
		}
		b.Body = result
		b.effects = nil
		p.RemovedWrites += b.RemovedWrites
		p.CrossBlockWrites += b.CrossBlockWrites
		p.LocalWrites += b.LocalWrites
	}
	return p.LocalWrites > bits.OnesCount16(uint16(p.Outputs))
}

// deadProducers iterates whole-instruction erasure on private region copies.
// Keep guest slots, address proofs, branch uses and all exit masks intact.
// Partial rewrites are applied only after convergence, using the original
// effects as a conservative bound. Each wave removes at least one slot.
func (p *StatePlan) deadProducers(t []ir.StateVertex, solver *ir.StateSolver) [][]bool {
	dead := make([][]bool, len(t))
	for i, b := range p.Blocks {
		dead[i] = make([]bool, len(b.Body))
	}
	var dirty []int
	for {
		dirty = dirty[:0]
		for i, b := range p.Blocks {
			live := t[i].Out
			changed := false
			for j := len(b.Body) - 1; j >= 0; j-- {
				if dead[i][j] {
					continue
				}
				e := b.effects[j]
				if e.Defs != 0 && live&e.Defs == 0 && e.Stores == 0 && e.Stack.Width == 0 {
					step := ir.RegionStep(b.Body[j], live)
					if step.Changed && len(step.Ops) == 0 {
						dead[i][j], changed = true, true
						continue
					}
				}
				live = e.Uses | (live &^ e.Defs)
			}
			if !changed {
				continue
			}
			dirty = append(dirty, i)
			t[i].Use, t[i].Def = 0, 0
			for j, e := range b.effects {
				if !dead[i][j] {
					t[i].Use |= e.Uses &^ t[i].Def
					t[i].Def |= e.Defs
				}
			}
		}
		if len(dirty) == 0 {
			return dead
		}
		solver.Invalidate(dirty, 0)
	}
}
