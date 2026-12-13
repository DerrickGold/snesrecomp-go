package emitter

import (
	"fmt"
	"strings"

	"github.com/DerrickGold/snesrecomp-go/internal/decoder"
	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// The typed decision survives lowering as metadata. Snapshot the four
// fallback fragments so that any rewrite of a participating block (an
// extra hook, a new edge, another sharing pass) invalidates the proof.
type selectionPlan struct {
	left, right ir.SelectHead
	keyX, keyY  uint32
	nodes       [4]decoder.DecodeKey
	fallback    [4]string
	exits       [5]decoder.DecodeKey
}

func planSelections(flow ir.RoutineFlow, order []decoder.DecodeKey, lines map[decoder.DecodeKey][]string) map[decoder.DecodeKey]selectionPlan {
	var plans map[decoder.DecodeKey]selectionPlan
	if len(flow.Blocks) != len(order) {
		return nil
	}
	for i, root := range order {
		p, ok := flow.PrioritySelector(i)
		if !ok {
			continue
		}
		plan := selectionPlan{left: p.Left, right: p.Right, keyX: p.KeyX, keyY: p.KeyY,
			nodes: [4]decoder.DecodeKey{root, order[p.EmptyLeft], order[p.NonemptyLeft], order[p.CompareKeys]},
			exits: [5]decoder.DecodeKey{order[p.BothEmpty], order[p.RightOnly], order[p.LeftOnly], order[p.LeftWins], order[p.RightWins]},
		}
		// Only shortcuts through ordinary packed blocks are eligible.
		// Nothing here changes the original statements or ownership.
		for j, key := range plan.nodes {
			body := lines[key]
			if len(body) != 3 || !strings.HasPrefix(body[0], "sr_compact_run_block(cpu, ") ||
				!strings.HasPrefix(body[1], "if (cpu->_flag_") || !strings.HasPrefix(body[2], "goto ") {
				ok = false
				break
			}
			plan.fallback[j] = strings.Join(emitBlockStatements(key, body), "\n") + "\n"
		}
		if !ok {
			continue
		}
		if plans == nil {
			plans = make(map[decoder.DecodeKey]selectionPlan)
		}
		plans[root] = plan
	}
	return plans
}

// Lower only at an existing shared entry. All paths through the decision
// must remain in this component. Its exits use the same label/return
// rewriting as the packed fallback. Other landings are untouched.
func selectionPrefix(node *intersectionNode, inside map[*intersectionNode]bool) string {
	first := node.sites[0]
	plan, ok := first.owner.selections[first.key]
	if !ok {
		return ""
	}
	for _, root := range node.sites {
		other, ok := root.owner.selections[root.key]
		if !ok || other != plan {
			return ""
		}
		for j, key := range plan.nodes {
			b := root.owner.blocks[label(key)]
			if b == nil || b.key != key || !inside[b.group] || b.body != plan.fallback[j] {
				return ""
			}
		}
		for _, key := range plan.exits {
			b := root.owner.blocks[label(key)]
			if b == nil || b.key != key {
				return ""
			}
		}
	}

	var out strings.Builder
	fmt.Fprintf(&out, "    static const SrPrioritySelect spec = {%d,%d,%d,%d,%d,%d,%d,%d,0x%06xu,0x%06xu,0x%06xu};\n",
		plan.left.Cursor, plan.left.Link, plan.left.Sentinel, plan.right.Cursor, plan.right.Link, plan.right.Sentinel, plan.keyX, plan.keyY,
		plan.nodes[1].PC, plan.nodes[2].PC, plan.nodes[3].PC)
	out.WriteString("    int choice = sr_select_priority(cpu, &spec);\n")
	for i, key := range plan.exits {
		fmt.Fprintf(&out, "    if (choice == %d) { goto %s; }\n", i+1, label(key))
	}
	return out.String()
}

const selectionSupport = `
typedef struct SrPrioritySelect {
    uint16 cur_a, link_a, end_a, cur_b, link_b, end_b, key_a, key_b;
    uint32 empty_pc, nonempty_pc, compare_pc;
} SrPrioritySelect;
/* Guard every load before committing any guest state. This requires
 * precisely the low-WRAM, no-callback path in sr_bus_read16. The original
 * compare updates C,N,Z separately. P's N and Z are those of the last load. */
#if defined(__GNUC__)
__attribute__((always_inline))
#endif
static inline int sr_select_priority(CpuState *cpu, const SrPrioritySelect *p) {
#if SNESRECOMP_COMPACT_SHIPPING && SNESRECOMP_FAST_BUS > 1 && !SNESRECOMP_TRACE && \
    !SNESRECOMP_TRACE_RECORDER && !SNESRECOMP_WATCHDOG && !SNESRECOMP_COUNT_WATCHDOG_HEADERS && \
    !defined(SNESRECOMP_FAST_BUS_IMPLEMENTATION) && SNESRECOMP_BLOCK_TRACE_MODE == SNESRECOMP_BLOCK_TRACE_LATEST
    if (cpu->m_flag || cpu->x_flag || cpu->emulation || cpu->D || (cpu->DB & 0x40) || !cpu->ram)
        return 0;
    const unsigned x0 = sr_bus_read16(cpu, cpu->DB, p->cur_a);
    if (x0 + p->link_a >= 0x1fff) return 0;
    const uint16 a = sr_bus_read16(cpu, 0, x0 + p->link_a);
    const unsigned x1 = sr_bus_read16(cpu, cpu->DB, p->cur_b);
    if (x1 + p->link_b >= 0x1fff) return 0;
    const uint16 b = sr_bus_read16(cpu, 0, x1 + p->link_b);
    uint16 lhs = b, rhs = p->end_b;
    uint16 out_x = x1, out_a = cpu->A;
    int exit;
    if (a == p->end_a) {
        exit = b == rhs ? 1 : 2;
    } else if (b == rhs) {
        out_a = a;
        exit = 3;
    } else {
        if ((unsigned)a + p->key_a >= 0x1fff || (unsigned)b + p->key_b >= 0x1fff) return 0;
        out_x = a;
        lhs = out_a = sr_bus_read16(cpu, 0, a + p->key_a);
        rhs = sr_bus_read16(cpu, cpu->DB, b + p->key_b);
        exit = lhs < rhs ? 5 : 4;
    }
    cpu_trace_block(cpu, a == p->end_a ? p->empty_pc : p->nonempty_pc);
    if (exit >= 4) cpu_trace_block(cpu, p->compare_pc);
    cpu->A = out_a;
    cpu->X = out_x;
    cpu->Y = b;
    cpu->P = (uint8)((cpu->P & ~0x82u) | (lhs == 0 ? 2 : 0) | ((lhs >> 8) & 0x80));
    cpu->_flag_C = lhs >= rhs;
    cpu->_flag_N = (uint16)(lhs - rhs) >> 15;
    cpu->_flag_Z = lhs == rhs;
    return exit;
#else
    (void)cpu; (void)p;
    return 0;
#endif
}
`
