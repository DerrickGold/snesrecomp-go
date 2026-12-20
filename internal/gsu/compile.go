// Package gsu translates immutable Super FX ROM to ordinary C functions.
// Code and operands are read once by the compiler, independently of the
// 65C816 decoder. A missing computed target is a fault, never a decoder.
package gsu

import (
	"crypto/sha256"
	"fmt"
	"slices"
	"sort"
)

type Report struct {
	Math                  *MathReport `json:"math,omitempty"`
	RegionGroups          [][]uint32  `json:"region_groups,omitempty"`
	GuardedReturns        int         `json:"guarded_returns,omitempty"`
	LayoutCutsBefore      int         `json:"layout_cuts_before,omitempty"`
	LayoutCutsAfter       int         `json:"layout_cuts_after,omitempty"`
	MaskLoops             []uint32    `json:"mask_loops,omitempty"`
	DeadPixelReads        []uint32    `json:"dead_pixel_reads,omitempty"`
	EvenWordGuards        []uint32    `json:"even_word_guards,omitempty"`
	EvenWordAccesses      int         `json:"even_word_accesses,omitempty"`
	EvenWordChecks        int         `json:"even_word_checks,omitempty"`
	PairedBranches        int         `json:"paired_branches,omitempty"`
	LoopComponents        int         `json:"loop_components,omitempty"`
	LoopComponentRegions  int         `json:"loop_component_regions,omitempty"`
	EdgeLocalWrites       int         `json:"edge_local_writes,omitempty"`
	EdgeLocalLinks        int         `json:"edge_local_links,omitempty"`
	DispatchPairs         [][2]uint32 `json:"dispatch_pairs,omitempty"`
	DispatchGroups        int         `json:"dispatch_groups"`
	DispatchSlots         uint32      `json:"dispatch_slots"`
	JumpTables            []uint32    `json:"byte_jump_tables,omitempty"`
	JumpEntries           int         `json:"byte_jump_entries,omitempty"`
	JumpChecks            int         `json:"byte_jump_checks,omitempty"`
	DispatchBias          uint32      `json:"dispatch_bias,omitempty"`
	ROMStreams            []uint32    `json:"rom_streams,omitempty"`
	StreamInstructions    int         `json:"stream_instructions,omitempty"`
	GuardedLoops          []uint32    `json:"guarded_loops,omitempty"`
	GuardedInstructions   int         `json:"guarded_instructions,omitempty"`
	LoopTails             []uint32    `json:"loop_tails,omitempty"`
	TailRegions           int         `json:"tail_regions"`
	TailInstructions      int         `json:"tail_instructions"`
	WordPairs             int         `json:"word_pairs"`
	WordCopies            int         `json:"word_copies"`
	ROMPairs              int         `json:"rom_pairs"`
	LocalRegisterWrites   int         `json:"local_register_writes"`
	AlternateRegions      int         `json:"alternate_regions"`
	AlternateInstructions int         `json:"alternate_instructions"`
	DeferredFlagEdges     int         `json:"deferred_flag_edges"`
	SliceRegions          int         `json:"slice_regions"`
	PrefixEdges           int         `json:"prefix_edges"`
	SHA256                string      `json:"sha256"`
	Instructions          int         `json:"instructions"`
	Pages                 int         `json:"pages"`
	Regions               int         `json:"regions"`
	RegionInstructions    int         `json:"region_instructions"`
	DelayedExits          int         `json:"delayed_exits"`
	DirectEdges           int         `json:"direct_edges"`
	RAMGroups             int         `json:"ram_groups"`
	RAMGroupedAccesses    int         `json:"ram_grouped_accesses"`
	Q15Fusions            int         `json:"q15_fusions"`
	PlotLoops             []uint32    `json:"plot_loops,omitempty"`
	FillLoops             []uint32    `json:"fill_loops,omitempty"`
	DivisionLoops         []uint32    `json:"division_loops,omitempty"`
	IndirectSites         []uint32    `json:"indirect_sites"`
	Hooks                 []uint32    `json:"hooks,omitempty"`
	Routines              []Routine   `json:"routines,omitempty"`
}

type Program struct {
	layout, fine bool
	cycleEntries map[uint32]cycleEntry
	cluster      bool
	owners       map[uint32]uint32
	bias         uint32
	jumpTables   []*jumpTable
	slices       map[uint32]*region
	Report       Report
	size         int
	code         []instruction
	entries      []uint32
	regions      map[uint32]*region
}

type instruction struct {
	pc          uint32
	op          byte
	literal     uint16
	size        int
	fused, dest int
	hook        bool
	plotLoop    bool
	fillLoop    bool
}

func length(op byte) int {
	switch {
	case op >= 0xf0:
		return 3
	case op >= 0xa0 && op <= 0xaf, op >= 5 && op <= 15:
		return 2
	}
	return 1
}

func advance(pc uint32, n int) uint32 {
	return (pc & 0xff0000) | uint32(uint16(int(pc)+n))
}

type image []byte

func (rom image) at(pc uint32) byte {
	offset := pc
	if pc < 0x400000 {
		offset = (pc>>16)*32768 + (pc & 32767)
	}
	return rom[int(offset)&(len(rom)-1)]
}
func (rom image) decode(pc uint32) instruction {
	op := rom.at(pc)
	ins := instruction{pc: pc, op: op, size: length(op)}
	if ins.size > 1 {
		ins.literal = uint16(rom.at(advance(pc, 1)))
	}
	if ins.size == 3 {
		ins.literal |= uint16(rom.at(advance(pc, 2))) << 8
	}
	return ins
}

// Compile follows both branch arms, delay slots, literal PC writes and
// LINK continuations. It keeps linear successors even for potential
// transfers when ALT/WITH or a computed arrival could change the effect.
// Explicit entry points supplement the graph for data-dependent transfers.
// Hooks mark existing labels without extending the code graph.
func Compile(data []byte, entries []uint32, limit int, hooks ...uint32) (*Program, error) {
	return (CompileOptions{}).Compile(data, entries, limit, hooks...)
}

// CompileOptions controls optional graph transformations.
type CompileOptions struct {
	Math         bool
	RegionLayout bool
	ClusterPages bool
}

// Compile uses the same decoded roots and observer contract as Compile.
func (o CompileOptions) Compile(data []byte, entries []uint32, limit int, hooks ...uint32) (*Program, error) {
	rom := image(data)
	if len(rom) < 32768 || len(rom) > 2<<20 || len(rom)&(len(rom)-1) != 0 {
		return nil, fmt.Errorf("GSU requires a power-of-two ROM from 32 KiB to 2 MiB")
	}
	if len(entries) == 0 || limit < 1 {
		return nil, fmt.Errorf("need GSU entry points and a positive instruction limit")
	}
	p := &Program{size: len(rom), cluster: o.ClusterPages, layout: o.RegionLayout}
	if o.Math {
		p.Report.Math = &MathReport{}
	}
	p.Report.SHA256 = fmt.Sprintf("%x", sha256.Sum256(data))
	p.entries = slices.Compact(slices.Sorted(slices.Values(entries)))
	queue := append([]uint32(nil), entries...)
	seen := make(map[uint32]bool)
	for len(queue) > 0 {
		pc := queue[0]
		queue = queue[1:]
		if pc >= 0x600000 {
			return nil, fmt.Errorf("GSU entry %06x outside executable ROM banks 00-5f", pc)
		}
		if seen[pc] {
			continue
		}
		if len(seen) >= limit {
			return nil, fmt.Errorf("GSU graph exceeds %d instructions at %06x, review roots or raise --max-instructions", limit, pc)
		}
		seen[pc] = true
		i := rom.decode(pc)
		p.code = append(p.code, i)
		if i.op == 0 {
			continue
		}
		next := advance(pc, i.size)
		queue = append(queue, next)
		// If the slot has operands they consume bytes at the target.
		slotOperands := length(rom.at(next)) - 1
		switch {
		case i.op >= 5 && i.op <= 15:
			queue = append(queue, advance(next, int(int8(i.literal))+slotOperands))
		case i.op == 0xff || i.op == 0xaf:
			target := i.literal
			if i.op == 0xaf {
				target = uint16(int8(target))
			}
			queue = append(queue, advance((pc&0xff0000)|uint32(target), slotOperands))
		case i.op >= 0x91 && i.op <= 0x94:
			queue = append(queue, advance(next, int(i.op&15)))
		}
	}
	marked := make(map[uint32]bool, len(hooks))
	for _, pc := range hooks {
		if !seen[pc] {
			return nil, fmt.Errorf("GSU --hook %06x is not a decoded instruction in this graph", pc)
		}
		marked[pc] = true
	}
	sort.Slice(p.code, func(a, b int) bool { return p.code[a].pc < p.code[b].pc })
	for j := range p.code {
		i := &p.code[j]
		if marked[i.pc] {
			i.hook = true
			p.Report.Hooks = append(p.Report.Hooks, i.pc)
		}
		if j == 0 || p.code[j-1].pc>>8 != i.pc>>8 {
			p.Report.Pages++
		}
		// LOOP resets ALT before its slot. PLOT then draws at (R1,R2)
		// and increments R1, including on the last iteration. Require a
		// live R13 self-edge at execution time. Never skip hook offers,
		// including repeated visits to the loop head.
		if i.op == 0x3c && !i.hook {
			slot := advance(i.pc, 1)
			if !marked[slot] && rom.at(slot) == 0x4c {
				i.plotLoop = true
				p.Report.PlotLoops = append(p.Report.PlotLoops, i.pc)
			}
		}
		// STW (Rn), INC Rn, LOOP, INC Rn. R0 must be invariant and
		// R12/R13 are the counter and loop target. The second increment
		// is the delay slot, including on the final iteration.
		if i.op >= 0x31 && i.op <= 0x3b && !i.hook {
			inc := 0xd0 | (i.op & 15)
			a, b, c := advance(i.pc, 1), advance(i.pc, 2), advance(i.pc, 3)
			if !marked[a] && !marked[b] && !marked[c] && rom.at(a) == inc && rom.at(b) == 0x3c && rom.at(c) == inc {
				i.fillLoop = true
				p.Report.FillLoops = append(p.Report.FillLoops, i.pc)
			}
		}
		if i.op != 0x9f {
			continue
		}
		// Require a straight sequence within the bank. Never remove an
		// intermediate label. Any entry and any slice length still work.
		n := 1
		to := rom.at(advance(i.pc, 1))
		if to >= 0x10 && to <= 0x1d {
			i.dest = int(to & 15)
			n++
		}
		// A hook at the first label can still decline into the fused path.
		// An interior hook must see the state at its own instruction.
		if marked[i.pc+1] || (n == 2 && marked[i.pc+2]) {
			continue
		}
		if int(i.pc&65535)+n+1 < 65536 && rom.at(i.pc+uint32(n)) == 4 {
			i.fused = n + 1
			p.Report.Q15Fusions++
		}
	}
	p.regions = make(map[uint32]*region)
	p.plan(entries)
	p.findDivisionLoops()
	p.linkPrefixes()
	p.planSlices()
	for _, regions := range []map[uint32]*region{p.regions, p.slices} {
		for _, r := range regions {
			r.planExitFlags(regions, &p.Report)
			r.planLocals(&p.Report)
			r.planWords(&p.Report)
		}
	}
	if p.Report.Math != nil {
		for _, op := range p.code {
			if r := p.regions[op.pc]; r != nil {
				p.Report.Math.selectMath(r)
			}
			p.Report.Math.selectCopy(p.slices[op.pc], "slice")
		}
	}
	p.planLoopTails()
	p.planJumpTables()
	p.Report.Instructions = len(p.code)
	return p, nil
}
