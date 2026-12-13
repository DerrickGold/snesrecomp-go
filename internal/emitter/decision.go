package emitter

import (
	"fmt"
	"reflect"
	"sort"
	"strings"

	"github.com/DerrickGold/snesrecomp-go/internal/codegen"
	"github.com/DerrickGold/snesrecomp-go/internal/decoder"
	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

type decisionStep struct {
	key          decoder.DecodeKey
	instructions [][]ir.Op
	targets      [2]decoder.DecodeKey
	fallback     string
}

type decisionPlan struct {
	price   bool
	trim    bool
	forward bool
	steps   []decisionStep
	score   int
	memory  []ir.WRAMBlock
	commit  []ir.ContinuationCommit
	iterate bool
}

// Keep typed effects until sharing has settled. Require exactly the original
// local branches, excluding polls, wait hooks, custom transfers and observers.
func planDecisions(flow ir.RoutineFlow, order []decoder.DecodeKey, lines map[decoder.DecodeKey][]string) map[decoder.DecodeKey]decisionPlan {
	if len(flow.Blocks) != len(order) {
		return nil
	}
	var plans map[decoder.DecodeKey]decisionPlan
next:
	for _, graph := range flow.DecisionGraphs() {
		// Every instruction is potential packed work. Weight a conditional
		// transfer like three instructions and double the weight for loop bodies.
		p := decisionPlan{score: graph.Instructions + len(graph.Nodes)*3 + graph.Reads}
		if graph.InLoop {
			p.score *= 2
		}
		for _, id := range graph.Nodes {
			b := flow.Blocks[id]
			key := order[id]
			body := lines[key]
			n := len(body)
			branch := b.Instructions[len(b.Instructions)-1][0].(ir.CondBranch)
			targets := [2]decoder.DecodeKey{order[b.Exit.Edges[0].Target], order[b.Exit.Edges[1].Target]}
			if n < 3 || body[n-2] != fmt.Sprintf("if (%s == %d) { goto %s; }", flagExpression(branch.Flag), branch.TakeIf, label(targets[1])) ||
				body[n-1] != "goto "+label(targets[0])+"; /* fall-through */" {
				continue next
			}
			if !ordinaryDecisionOps(body[:n-2]) {
				continue next
			}
			p.steps = append(p.steps, decisionStep{key, b.Instructions, targets, strings.Join(emitBlockStatements(key, body), "\n") + "\n"})
		}
		if plans == nil {
			plans = make(map[decoder.DecodeKey]decisionPlan)
		}
		plans[p.steps[0].key] = p
	}
	return plans
}

func ordinaryDecisionOps(lines []string) bool {
	for _, s := range lines {
		packed := strings.HasPrefix(s, "sr_compact_run_block(cpu, ")
		single := strings.HasPrefix(s, "sr_compact_op_") && strings.Contains(s, "(cpu")
		if (!packed && !single) || !strings.HasSuffix(s, ");") ||
			strings.Count(s, ";") != 1 || strings.ContainsAny(s, "{}\n") {
			return false
		}
	}
	return true
}

func sameDecision(a, b decisionPlan) bool {
	return a.price == b.price && a.trim == b.trim && a.iterate == b.iterate && reflect.DeepEqual(a.commit, b.commit) && reflect.DeepEqual(a.memory, b.memory) && reflect.DeepEqual(a.steps, b.steps)
}

// Recheck every owner, including interior entries. A graph cannot cross
// between private blocks and a shared helper or borrow another activation.
func verifiedDecision(node *intersectionNode) ([]*intersectionNode, decisionPlan) {
	first := node.sites[0]
	p, ok := first.owner.decisions[first.key]
	if !ok {
		return nil, decisionPlan{}
	}
	members := make([]*intersectionNode, len(p.steps))
	for i, site := range node.sites {
		if i > 0 && !sameDecision(site.owner.decisions[site.key], p) {
			return nil, decisionPlan{}
		}
		for j, s := range p.steps {
			b := site.owner.blocks[label(s.key)]
			if b == nil || b.key != s.key || b.body != s.fallback || b.group == nil || b.group.owners != node.owners ||
				i > 0 && members[j] != b.group {
				return nil, decisionPlan{}
			}
			if _, reserved := site.owner.selections[s.key]; reserved {
				return nil, decisionPlan{}
			}
			members[j] = b.group
			for _, target := range s.targets {
				out := site.owner.blocks[label(target)]
				if out == nil || out.key != target {
					return nil, decisionPlan{}
				}
			}
		}
	}
	return members, p
}

// Deterministic ROM-wide budget. A loop and several callers are static
// opportunities for reuse, never measurements of a particular execution.
func chooseDecisions(nodes []*intersectionNode, budget int, edits map[string][]compactEdit, stats *IntersectionStats) {
	if budget <= 0 {
		return
	}
	type candidate struct {
		members []*intersectionNode
		plan    decisionPlan
		score   int
	}
	var candidates []candidate
	for _, node := range nodes {
		members, p := verifiedDecision(node)
		if len(members) == 0 {
			continue
		}
		score := p.score + min(len(node.sites), 8)
		candidates = append(candidates, candidate{members, p, score})
	}
	stats.DecisionCandidates = len(candidates)
	sort.SliceStable(candidates, func(i, j int) bool { return candidates[i].score > candidates[j].score })
	used := make(map[*intersectionNode]bool)
next:
	for _, c := range candidates {
		if budget == 0 {
			break
		}
		for _, member := range c.members {
			if used[member] {
				continue next
			}
		}
		fragment := decisionPrefix(c.plan)
		if fragment == "" {
			continue
		}
		root := c.members[0]
		if len(root.sites) == 1 {
			block := root.sites[0]
			pos := block.span.statements
			edits[block.owner.file] = append(edits[block.owner.file], compactEdit{pos, pos, fragment})
			stats.NativeDecisions++
		} else {
			root.decision = fragment
			root.members = c.members
		}
		budget--
		for _, member := range c.members {
			used[member] = true
		}
	}
}

func (n *intersectionNode) decisionInside(inside map[*intersectionNode]bool) string {
	for _, m := range n.members {
		if !inside[m] {
			return ""
		}
	}
	return n.decision
}

// A read-only plan can restart from the root. Stores require a preflight
// before each block and an exact restart at the failed block. Both paths
// leave original guest landings intact, including entries into the middle.
func decisionPrefix(p decisionPlan) string {
	return decisionPrefixAt(p, false)
}

// Shared helpers take their entry, expected widths and trace PC from
// the caller. A failed preflight must resume at that exact block.
func decisionPrefixAt(p decisionPlan, shared bool) string {
	k := p.steps[0].key
	checked := len(p.memory) > 0
	binaryOnly := false
	for _, b := range p.memory {
		binaryOnly = binaryOnly || b.Binary
	}
	prefix := fmt.Sprintf("ND_%06X_%d%d", k.PC, k.M, k.X)
	if checked {
		prefix = "WR_" + prefix
	}
	if shared {
		prefix = "WR_ND_path"
	}
	reject := prefix + "_reject"
	var out strings.Builder
	out.WriteString("    #if SNESRECOMP_COMPACT_SHIPPING && SNESRECOMP_FAST_BUS > 1 && !SNESRECOMP_TRACE && !SNESRECOMP_TRACE_RECORDER && !SNESRECOMP_WATCHDOG && !SNESRECOMP_COUNT_WATCHDOG_HEADERS && !defined(SNESRECOMP_FAST_BUS_IMPLEMENTATION) && SNESRECOMP_BLOCK_TRACE_MODE == SNESRECOMP_BLOCK_TRACE_LATEST\n")
	mode, decimal, zero := "", "", ""
	if binaryOnly {
		mode = " && !cpu->_flag_D"
		decimal = ", _flag_D"
		zero = ", 0"
	}
	m, x := fmt.Sprint(k.M), fmt.Sprint(k.X)
	if shared {
		m, x = "(path_mx & 1u)", "(path_mx >> 1)"
	}
	fmt.Fprintf(&out, "    if (!cpu->emulation && cpu->m_flag == %s && cpu->x_flag == %s && cpu->ram%s) {\n", m, x, mode)
	out.WriteString("      CpuState *real = cpu;\n")
	// The inner scalar struct cannot be passed to a guest helper. Only
	// prechecked RAM accesses receive a pointer to the real CPU.
	if p.trim {
		state := p.statePlan(shared)
		if state == nil {
			return ""
		}
		if p.price {
			body := 0
			for i, b := range p.steps {
				if checked {
					body += p.memory[i].Body
				} else {
					body += len(b.instructions) - 1
				}
			}
			if !state.Cost(body, p.memory, p.iterate).Worthwhile() {
				return ""
			}
		}
		p.commit = state.Commit
		out.WriteString(codegen.BeginState(state.Inputs, m, x))
	} else {
		fmt.Fprintf(&out, "      { struct { uint16 A, X, Y; uint8 P, _flag_N, _flag_Z, _flag_C, _flag_V, m_flag, x_flag%s; } state = {\n", decimal)
		fmt.Fprintf(&out, "          real->A, real->X, real->Y, real->P, real->_flag_N, real->_flag_Z, real->_flag_C, real->_flag_V, %s, %s%s }, *cpu = &state;\n", m, x, zero)
	}
	if p.iterate {
		out.WriteString("        unsigned remaining = 32;\n")
	}
	if shared {
		for i := 1; i < len(p.steps); i++ {
			fmt.Fprintf(&out, "        if (entry == %du) goto %s_%d;\n", i, prefix, i)
		}
	}
	usedReject := !checked
	commit := func(i int, before bool) {
		if p.commit != nil {
			changes := p.commit[i].After
			if before {
				changes = p.commit[i].Before
			}
			for _, r := range []ir.Reg{ir.A, ir.X, ir.Y, ir.P, ir.N, ir.ZF, ir.C, ir.V} {
				if !changes.Has(r) {
					continue
				}
				field := string(r)
				if expr := flagExpression(r); expr != "" {
					field = strings.TrimPrefix(expr, "cpu->")
				}
				fmt.Fprintf(&out, "          real->%s = cpu->%s;\n", field, field)
			}
			return
		}
		out.WriteString("          real->A = cpu->A; real->X = cpu->X; real->Y = cpu->Y; real->P = cpu->P;\n")
		out.WriteString("          real->_flag_N = cpu->_flag_N; real->_flag_Z = cpu->_flag_Z;\n")
		out.WriteString("          real->_flag_C = cpu->_flag_C; real->_flag_V = cpu->_flag_V;\n")
	}
	for i, step := range p.steps {
		if i > 0 || p.iterate {
			fmt.Fprintf(&out, "      %s_%d: ;\n", prefix, i)
		}
		end := len(step.instructions) - 1
		conditional := true
		if checked {
			b := p.memory[i]
			end = b.Body
			conditional = b.Terminal == ir.FlowTaken
			if guard := codegen.WRAMGuards(b, k.X); guard != "" {
				fmt.Fprintf(&out, "        if (%s) {\n", guard)
				commit(i, true)
				dest := label(step.key)
				if i == 0 && !shared {
					dest = reject
					usedReject = true
				}
				fmt.Fprintf(&out, "          goto %s;\n        }\n", dest)
			}
			if shared {
				fmt.Fprintf(&out, "        cpu_trace_block(real, %s);\n", pathTracePC(k.PC, step.key.PC))
			} else {
				fmt.Fprintf(&out, "        cpu_trace_block(real, 0x%06Xu);\n", step.key.PC)
			}
		}
		instructions := step.instructions[:end]
		if checked && p.forward {
			instructions = ir.ForwardChecked(instructions)
		}
		for _, ins := range instructions {
			var lines []string
			var err error
			if checked {
				lines, err = codegen.WRAMInstruction(ins, k.M, k.X)
			} else {
				lines, err = codegen.DecisionInstruction(ins, k.M, k.X, reject)
			}
			if err != nil {
				return ""
			}
			fmt.Fprintf(&out, "        {\n          %s\n        }\n", strings.Join(lines, "\n          "))
		}
		transfer := func(dest decoder.DecodeKey) {
			for j := i + 1; j < len(p.steps); j++ {
				if dest == p.steps[j].key {
					fmt.Fprintf(&out, "          goto %s_%d;\n", prefix, j)
					return
				}
			}
			target := label(dest)
			if p.iterate && dest == k {
				// Only returns to the root consume the iteration budget.
				// On exhaustion execute the intact root once before retrying.
				fmt.Fprintf(&out, "          if (--remaining) goto %s_0;\n", prefix)
				if !shared {
					target = reject
					usedReject = true
				}
			}
			commit(i, false)
			if !checked {
				fmt.Fprintf(&out, "          cpu_trace_block(real, 0x%06Xu);\n", step.key.PC)
			}
			fmt.Fprintf(&out, "          goto %s;\n", target)
		}
		if conditional {
			branch := step.instructions[end][0].(ir.CondBranch)
			fmt.Fprintf(&out, "        if (%s == %d) {\n", flagExpression(branch.Flag), branch.TakeIf)
			transfer(step.targets[1])
			out.WriteString("        } else {\n")
			transfer(step.targets[0])
			out.WriteString("        }\n")
		} else {
			transfer(step.targets[0])
		}
	}
	out.WriteString("      }\n    }\n")
	if usedReject {
		fmt.Fprintf(&out, "    %s: ;\n", reject)
	}
	out.WriteString("    #endif\n")
	if shared {
		for i := 1; i < len(p.steps); i++ {
			fmt.Fprintf(&out, "    if (entry == %du) goto %s;\n", i, label(p.steps[i].key))
		}
	}
	return out.String()
}

// Follow precisely the local labels that decisionPrefixAt can use. Earlier
// targets outside the bounded loop resume the ordinary guest path.
func (p decisionPlan) statePlan(shared bool) *ir.RegionState {
	nodes := make([]ir.StateBlock, len(p.steps))
	for i, s := range p.steps {
		end, branch := len(s.instructions)-1, true
		if len(p.memory) != 0 {
			m := p.memory[i]
			end, branch = m.Body, m.Terminal == ir.FlowTaken
			nodes[i].Guards = m.Guards
		}
		nodes[i].Body = s.instructions[:end]
		count := 1
		if branch {
			nodes[i].Flag = s.instructions[end][0].(ir.CondBranch).Flag
			count++
		}
		for _, target := range s.targets[:count] {
			for j, dst := range p.steps {
				if (j > i || p.iterate && j == 0) && target == dst.key {
					nodes[i].Next = append(nodes[i].Next, j)
					break
				}
			}
		}
	}
	return ir.PlanRegionState(nodes, shared)
}
