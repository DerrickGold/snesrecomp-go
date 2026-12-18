package gsu

import (
	"fmt"
	"io"
	"math/bits"

	"github.com/DerrickGold/snesrecomp-go/internal/mathir"
)

// Counts describe primary native regions, before any short-credit fallback.
// Dots include intermediate two-term sums. Only selected dots suppress work.
type MathReport struct {
	Signed   []uint32   `json:"combined_signed_reductions,omitempty"`
	Copies   []MathCopy `json:"alternate_paths,omitempty"`
	Passes   int        `json:"max_passes"`
	Products int        `json:"products"`
	MulAdds  int        `json:"multiply_adds"`
	Dots     int        `json:"dots"`
	Groups   int        `json:"row_groups"`
	Wide     []uint32   `json:"extended_regions,omitempty"`
	Dot3     []uint32   `json:"combined_q15_dots,omitempty"`
	Extract  []uint32   `json:"combined_scaled_extracts,omitempty"`
}

// A copied path has its own register and flag proof. Count its selected
// sites separately so a second lowering of the same PC cannot inflate
// the primary opportunity counts.
type MathCopy struct {
	Signed  []uint32 `json:"combined_signed_reductions,omitempty"`
	Path    string   `json:"path"`
	Start   uint32   `json:"start"`
	Dot3    []uint32 `json:"combined_q15_dots,omitempty"`
	Extract []uint32 `json:"combined_scaled_extracts,omitempty"`
}

func (report *MathReport) selectCopy(r *region, path string) {
	if report == nil || r == nil {
		return
	}
	// A private copy may have inherited its parent's action map.
	// Never keep or mutate it after changing liveness or slice length.
	r.math = nil
	var local MathReport
	local.selectMath(r)
	if len(local.Dot3)+len(local.Extract)+len(local.Signed) != 0 {
		report.Copies = append(report.Copies, MathCopy{
			Path: path, Start: r.ops[0].pc, Signed: local.Signed, Dot3: local.Dot3, Extract: local.Extract,
		})
	}
}

type mathPlan struct {
	wide    bool
	actions map[int]mathAction
}
type mathAction struct {
	kind        byte
	term, group int
}

const (
	captureFactor byte = iota + 1
	omitSum
	dot3
	scaledHigh
	signedFold
)

type mathValues struct {
	g      mathir.Graph
	site   map[mathir.ID]int
	result mathir.Analysis
}

// Lift values only. Unknown definitions get fresh identities. In particular
// matching RAM offsets on opposite sides of a store never alias in this IR.
// Keep the originating native operations for flag and observer proofs.
func (r *region) mathValues() mathValues {
	m := mathValues{site: make(map[mathir.ID]int)}
	g := &m.g
	var regs [16]mathir.ID
	reg := func(n byte) mathir.ID {
		if n == 15 {
			return g.Input(16)
		} // Sequential prefetch changes at each instruction.
		if regs[n] == 0 {
			regs[n] = g.Input(16)
		}
		return regs[n]
	}
	low := make(map[mathir.ID]mathir.ID)
	lo := func(id mathir.ID) mathir.ID {
		if low[id] == 0 {
			low[id] = g.Unary(mathir.Trunc, 8, id)
		}
		return low[id]
	}
	for j, o := range r.ops {
		if o.ramBarrier() || o.slot || o.control() || o.hook || o.op == 0x9f && !o.q15 || o.registerWrites()&(3<<14) != 0 {
			regs = [16]mathir.ID{}
			continue
		}
		op, n := o.op, o.op&15
		dst := o.dst
		var value mathir.ID
		switch {
		case o.q15:
			value = g.Binary(mathir.Q15, 16, reg(o.src), reg(6))
			dst = byte(o.dest)
		case op >= 0x80 && op <= 0x8f && o.alt == 0:
			value = g.Binary(mathir.SMul, 16, lo(reg(o.src)), lo(reg(n)))
		case op >= 0x50 && op < 0x70 && o.alt&1 == 0:
			kind := mathir.Add
			if op >= 0x60 {
				kind = mathir.Sub
			}
			other := reg(n)
			if o.alt&2 != 0 {
				other = g.Constant(16, uint32(n))
			}
			value = g.Binary(kind, 16, reg(o.src), other)
		case op == 0xc0:
			value = g.Binary(mathir.LShr, 16, reg(o.src), g.Constant(16, 8))
		}
		for mask := o.registerWrites(); mask != 0; mask &= mask - 1 {
			regs[bits.TrailingZeros16(mask)] = 0
		}
		if value != 0 {
			regs[dst] = value
			m.site[value] = j
		}
	}
	m.result = g.Analyze()
	return m
}

// Replan from the original instructions before local register, RAM and
// flag analysis. Only span the ordinary 32-op boundary for a reduction or
// group of rows actually split there. Keep every original scalar label.
func (report *MathReport) extend(base *region, code []instruction, heads map[uint32]bool) *region {
	if base.count < 30 || base.delayed || len(code) <= base.count {
		return base
	}
	wide := planBoundedRegion(code, heads, 96)
	if wide == nil || wide.count <= base.count || wide.delayed || wide.exit != (operands{}) {
		return base
	}
	m := wide.mathValues()
	boundary := code[base.count].pc
	spans := func(a, b int) bool { return wide.ops[a].pc < boundary && wide.ops[b].pc >= boundary }
	split := false
	for _, p := range m.result.Patterns {
		if p.Kind != mathir.Dot {
			continue
		}
		for _, id := range p.Terms {
			if spans(m.site[id], m.site[p.Root]) {
				split = true
			}
		}
	}
	for _, rows := range m.result.Groups {
		if spans(m.site[rows[0]], m.site[rows[len(rows)-1]]) {
			split = true
		}
	}
	if !split {
		return base
	}
	for _, o := range wide.ops {
		if o.ramBarrier() || o.hook || o.control() || o.slot || o.registerWrites()&(3<<14) != 0 {
			return base
		}
	}
	wide.math = &mathPlan{wide: true}
	report.Wide = append(report.Wide, wide.ops[0].pc)
	return wide
}

func (report *MathReport) selectMath(r *region) {
	if len(r.ops) < 2 || r.joinAt != 0 || len(r.joins) != 0 {
		return
	}
	m := r.mathValues()
	report.Passes = max(report.Passes, m.result.Passes)
	report.Groups += len(m.result.Groups)
	// Try complete consumers first. A rejected suffix leaves the
	// original producers available to the shorter patterns below.
	for i := len(m.result.Signed) - 1; i >= 0; i-- {
		report.selectSigned(r, m, m.result.Signed[i])
	}
	for _, p := range m.result.Patterns {
		j := m.site[p.Root]
		switch p.Kind {
		case mathir.Q15, mathir.SMul:
			report.Products++
		case mathir.MulAdd:
			report.MulAdds++
		case mathir.Dot:
			report.Dots++
			if len(p.Terms) == 3 && m.g.Node(p.Terms[0]).Op == mathir.Q15 && r.selectDot(m, p, j) {
				report.Dot3 = append(report.Dot3, r.ops[j].pc)
			}
		case mathir.ScaledExtract:
			if r.selectHigh(j) {
				report.Extract = append(report.Extract, r.ops[j].pc)
			}
		}
	}
}

func (r *region) markAction(j int, action mathAction) {
	if r.math == nil {
		r.math = &mathPlan{}
	}
	if r.math.actions == nil {
		r.math.actions = make(map[int]mathAction)
	}
	r.math.actions[j] = action
}

// Keep final arithmetic when carry, overflow, a partial sum or either
// multiply result is still live. The only intervening data effects allowed
// are fresh literal word loads into R6. Sample each pair at its original
// position so even the last RAM address and load order are unchanged.
func (r *region) selectDot(m mathValues, p mathir.Pattern, end int) bool {
	root := m.g.Node(p.Root)
	partial := root.A
	if m.g.Node(partial).Op != mathir.Add {
		partial = root.B
	}
	if m.g.Node(partial).Op != mathir.Add {
		return false
	}
	if p.Terms[0] == p.Terms[1] || p.Terms[1] == p.Terms[2] || p.Terms[0] == p.Terms[2] {
		return false
	}
	sum := m.site[partial]
	start := end
	var positions [3]int
	for i, id := range p.Terms {
		positions[i] = m.site[id]
		start = min(start, positions[i])
	}
	var omitted uint16
	for j := start; j <= end; j++ {
		o := r.ops[j]
		if r.math != nil && r.math.actions[j].kind != 0 || o.hook || o.slot || o.control() || o.ramBarrier() || o.deferFlags || o.beforeSlot {
			return false
		}
		switch {
		case j == end:
			if o.op>>4 != 5 || o.alt != 0 || o.live != 0 || o.dst >= 14 {
				return false
			}
		case o.q15:
			if j != positions[0] && j != positions[1] && j != positions[2] || o.src >= 14 || o.dest >= 14 || omitted&(1<<o.src|1<<6) != 0 {
				return false
			}
		case j == sum:
			if o.op>>4 != 5 || o.alt != 0 {
				return false
			}
		case (o.op == 0xa6 || o.op == 0xf6) && o.alt&1 != 0:
			omitted &^= 1 << 6
			continue
		case o.op >= 0x10 && o.op <= 0x1f && !o.with ||
			o.op >= 0x20 && o.op <= 0x2f ||
			o.op >= 0x3d && o.op <= 0x3f ||
			o.op >= 0xb0 && o.op <= 0xbf && !o.with || o.op == 1:
			continue
		default:
			return false
		}
		if j != end {
			if o.live != 0 || o.registerWrites()&^o.localWrite != 0 {
				return false
			}
			omitted |= o.registerWrites()
		}
	}
	// A local may still be read before its promised overwrite. The final
	// sum overwrites its destination, and the other skipped values must
	// die before any potential use (including a helper's implicit inputs).
	omitted &^= 1 << r.ops[end].dst
	if !r.unusedAfter(end, omitted) {
		return false
	}
	for i, j := range positions {
		r.markAction(j, mathAction{captureFactor, i, end})
	}
	r.markAction(sum, mathAction{kind: omitSum})
	r.markAction(end, mathAction{kind: dot3, group: end})
	return true
}

func (r *region) unusedAfter(j int, mask uint16) bool {
	for _, o := range r.ops[j+1:] {
		if mask == 0 {
			return true
		}
		if o.ramBarrier() || o.slot || o.control() || o.hook {
			return false
		}
		switch {
		case o.q15:
			if mask&(1<<o.src|1<<6) != 0 {
				return false
			}
		case o.op >= 0x10 && o.op <= 0x1f && !o.with || o.op >= 0x20 && o.op <= 0x2f ||
			o.op >= 0x3d && o.op <= 0x3f || o.op >= 0xb0 && o.op <= 0xbf && !o.with || o.op == 1:
		case o.op>>4 == 0xa || o.op>>4 == 0xf:
			if o.alt == 2 && mask&(1<<(o.op&15)) != 0 {
				return false
			}
		default:
			return false
		}
		mask &^= o.registerWrites()
	}
	return mask == 0
}

// A dead wrapping double followed by high-byte extraction can use the
// middle byte directly. Keep the ordinary flag behavior of HIB.
func (r *region) selectHigh(j int) bool {
	if j == 0 {
		return false
	}
	a, b := r.ops[j-1], r.ops[j]
	if a.op>>4 != 5 || a.alt != 0 || a.src != a.op&15 || a.src != a.dst || a.dst != b.src || b.dst != a.dst ||
		b.op != 0xc0 || a.dst >= 14 || a.live != 0 || a.deferFlags || a.beforeSlot || a.slot || b.slot || a.ramBarrier() || b.ramBarrier() ||
		a.localWrite&(1<<a.dst) == 0 || r.math != nil && (r.math.actions[j-1].kind != 0 || r.math.actions[j].kind != 0) {
		return false
	}
	r.markAction(j-1, mathAction{kind: omitSum})
	// Read from the site before the skipped definition.
	r.markAction(j, mathAction{kind: scaledHigh, term: j - 1})
	return true
}

func (a mathAction) emit(w io.Writer, o nativeOp, reg func(byte) string, put func(byte, string, bool)) {
	if a.kind == captureFactor || a.kind == omitSum {
		emitRegs(w, o.localWrite, "            (void)sizeof(tmp%[1]d);\n")
	}
	switch a.kind {
	case captureFactor:
		fmt.Fprintf(w, "            uint16_t mx%d_%d = %s, my%d_%d = %s;\n", a.group, a.term, reg(o.src), a.group, a.term, reg(6))
	case dot3:
		fmt.Fprintf(w, "            SR_GSU_ACCOUNT(g, 0x%06xu, SR_GSU_WORK_DOT, 0);\n", o.pc)
		put(o.dst, fmt.Sprintf("sr_dot3_q15(mx%[1]d_0, my%[1]d_0, mx%[1]d_1, my%[1]d_1, mx%[1]d_2, my%[1]d_2)", a.group), false)
	case scaledHigh:
		fmt.Fprintf(w, "            SR_GSU_ACCOUNT(g, 0x%06xu, SR_GSU_WORK_SCALE, 0);\n", o.pc)
		put(o.dst, "(uint8_t)("+reg(o.src)+" >> 7)", true)
	}
}
