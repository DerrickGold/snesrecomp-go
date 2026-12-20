package codegen

import (
	"maps"
	"slices"
	"strings"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// PackedGraph combines already checked payloads. Edges are operation indices
// until final layout, independent of the handler numbering and operand widths.
func (c *CompactCatalog) PackedGraph(f ir.RoutineFlow, path ir.PackedPath, payload [][]CompactRunOp) (string, bool) {
	return c.PackedGraphEntries(f, path, payload, nil)
}

// PackedGraphEntries resolves relative targets only after the proof has
// selected the surviving entry markers, including backedges to the root.
func (c *CompactCatalog) PackedGraphEntries(f ir.RoutineFlow, path ir.PackedPath, payload [][]CompactRunOp, skip []bool) (string, bool) {
	if skip != nil && (!c.Semantic.Entries || len(skip) != len(f.Blocks)) {
		return "", false
	}
	root := path.Nodes[0]
	pc := f.Blocks[root].PC
	var ops []CompactRunOp
	starts := make(map[int]int)
	transfer := func(dst int, test string) {
		enters := 0
		args := []compactRunArg{{2, uint32(dst)}}
		body := "code += (int)_operand0 - 32768;"
		if dst == root && (skip == nil || !skip[root]) {
			args = append(args, compactRunArg{4, pc})
			enters = len(args)
			body = "sr_compact_run_enter_block(cpu, _operand1); " + body
		}
		if test != "" {
			body = "if (" + test + ") { " + body + " }"
		}
		ops = append(ops, CompactRunOp{key: compactSymbol("edge", body), args: args, body: body, relative: true, enters: enters})
	}
	for j, i := range path.Nodes {
		b := f.Blocks[i]
		starts[i] = len(ops)
		if i != root && (skip == nil || !skip[i]) {
			ops = append(ops, blockEntry(b.PC))
		}
		ops = append(ops, payload[i]...)
		next := path.Exit
		if j+1 < len(path.Nodes) {
			next = path.Nodes[j+1]
		}
		fall := b.Exit.Edges[0].Target
		if len(b.Exit.Edges) == 2 {
			br := b.Instructions[len(b.Instructions)-1][0].(ir.CondBranch)
			taken := b.Exit.Edges[1].Target
			test := regName(br.Flag)
			if br.TakeIf == 0 {
				test += " == 0"
			} else {
				test += " == 1"
			}
			if taken == next && fall != next {
				fall, taken = taken, fall
				test = "!(" + test + ")"
			}
			transfer(taken, test)
		}
		if fall != next {
			transfer(fall, "")
		}
	}
	starts[path.Exit] = len(ops)
	for _, op := range ops {
		if op.relative {
			dst, ok := starts[int(op.args[0].value)]
			if !ok {
				return "", false
			}
			op.args[0].value = uint32(dst)
		}
	}
	if !fitsPackedGraph(ops) {
		return "", false
	}
	return c.CompactRun(ops, &pc), true
}

func blockEntry(pc uint32) CompactRunOp {
	const enter = "sr_compact_run_enter_block(cpu, _operand0);"
	return CompactRunOp{key: compactSymbol("edge", enter), args: []compactRunArg{{4, pc}}, body: enter, enters: 1}
}

// linkedTokens returns the runs to write. With LinkedTags, the PC operand of
// every block entered inside a stream becomes a checkpoint token: the same PC
// with its tag in the high byte. The catalog's own runs keep plain PCs, so
// names and pattern choices do not depend on tags.
func (c *CompactCatalog) linkedTokens(names []string, h, source *strings.Builder) map[string]compactRun {
	if c.LinkedTags == nil {
		return c.runs
	}
	seen := make(map[uint32]bool)
	for _, name := range names {
		for _, op := range c.runs[name].ops {
			if op.enters != 0 {
				seen[op.args[op.enters-1].value&0xffffff] = true
			}
		}
	}
	tags := c.LinkedTags(h.String()+source.String(), slices.Sorted(maps.Keys(seen)))
	runs := maps.Clone(c.runs)
	for _, name := range names {
		run := runs[name]
		cloned := false
		// Keep the original displacement proof valid even on a path just
		// below the signed 16-bit branch limit. A missing guard leaves bit 7 set.
		room := 32767
		if len(c.LinkedGuards) != 0 {
			for _, op := range run.ops {
				room -= 6 + 4*len(op.args)
			}
		}
		for i, op := range run.ops {
			if op.enters == 0 {
				continue
			}
			pc := op.args[op.enters-1].value & 0xffffff
			if tags[pc] == 0 {
				continue
			}
			if !cloned {
				run.ops, cloned = slices.Clone(run.ops), true
			}
			op.args = slices.Clone(op.args)
			op.args[op.enters-1].value = pc | uint32(tags[pc])<<24
			if g := c.LinkedGuards[pc]; g.Inputs != 0 && room >= 4 && tags[pc]&0x80 != 0 {
				op = guardPackedEdge(op, g)
				room -= 4
			}
			run.ops[i] = op
		}
		runs[name] = run
	}
	return runs
}

func fitsPackedGraph(ops []CompactRunOp) bool {
	size := 0
	for _, op := range ops {
		// Include worst-case extended IDs and native span prefixes.
		size += 6 + 4*len(op.args)
	}
	return size <= 32767
}

func linkedRun(ops []CompactRunOp) bool {
	for _, op := range ops {
		if op.relative {
			return true
		}
	}
	return false
}

// A region can be pooled or copied as a whole. No relocation ever crosses
// its containing record. A target equal to len(ops) is the stop byte.
func relocateEdges(data []byte, ops []CompactRunOp, starts []int, ids map[string]uint32, widths map[string][]int, escapeBytes int) {
	for i, op := range ops {
		if !op.relative {
			continue
		}
		// A transfer cannot begin a native span or a paired instruction.
		at := starts[i] + 1
		if ids[op.key] >= 255 {
			at += escapeBytes
		}
		delta := starts[op.args[0].value] - starts[i+1]
		if widths[op.key][0] == 1 {
			if delta < -128 || delta > 127 {
				panic("invalid short packed branch")
			}
			data[at] = byte(delta + 128)
			continue
		}
		delta += 32768
		data[at], data[at+1] = byte(delta), byte(delta>>8)
	}
}
