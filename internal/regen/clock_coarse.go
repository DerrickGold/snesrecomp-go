package regen

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// --clock-coarse replaces the timing-row hint in a literal checkpoint token
// with a constant cost for the block, so a consumer can charge it without
// walking the tables. The generated statements are the same as with
// --clock-hints; only the high byte of each literal token differs.
//
//   - Bits 0..6 hold the block's clocks / 4, rounded, from its entry through
//     every fallthrough row that has no checkpoint of its own, at the widest
//     of its decoded widths, with D aligned, the low bus quadrant and half
//     the taken-branch penalty when it ends in a conditional branch.
//   - Bit 7 marks a block that needs an exact checkpoint before it runs
//     (cpu65816.NeedsExactClock: device or coprocessor addresses, data
//     through pointers, block moves, interrupt flag changes and waits).
//   - Zero (no hint): the PC has no timing row or costs more than 508 clocks.
//
// A block entered inside a linked packed run carries the same token in the run's
// stream, and counts as a checkpoint when the block before it is priced.
//
// The header's estimators ignore the high byte in this mode.
const (
	coarseExact    = 0x80
	coarseMaxCode  = 127
	coarseMaxSteps = 64
)

const clockCoarseC = `
/* --clock-coarse. A literal token's high byte is bit 7: run an exact
 * checkpoint before this block (it may touch a device or coprocessor
 * address, read data through a pointer, move a block, or change or wait on
 * the interrupt flag); bits 0..6: the block's clocks / 4, rounded, through
 * fallthrough rows without a checkpoint of their own, at its widest decoded
 * width, with D aligned, the low bus quadrant and half a taken branch.
 * Zero: no constant; use the estimator with the PC. */
#define SR_CLOCK_COARSE 1
#define SR_CLOCK_COARSE_EXACT 0x80000000u
static inline uint32_t sr_clock_coarse_clocks(uint32_t token) {
    return ((token >> 24) & 127u) * 4u;
}
`

const clockHintLine = "    uint32_t pc = token & 0xffffffu, hint = token >> 24;\n"

// coarseClockHeader adapts a header built without hints: its estimators must
// not read a coarse byte as a timing row.
func coarseClockHeader(header string) string {
	header = strings.Replace(header, clockHintLine,
		"    uint32_t pc = token & 0xffffffu, hint = 0; /* --clock-coarse: the high byte is a cost */\n", 1)
	end := strings.LastIndex(header, "#endif")
	if end < 0 {
		return header + clockCoarseC
	}
	return header[:end] + clockCoarseC + header[end:]
}

// coarseClockTags derives one byte per PC from the validated rows. sites holds
// every PC that has a checkpoint statement of its own.
func coarseClockTags(rows []clockBlock, sites map[uint32]bool, tags map[uint32]uint8) {
	priceCoarse(rows, sites, tags, nil, nil)
}

// priceCoarse resolves the final checkpoint graph. A conditional token
// travels with the exact bit SET. Only the generated guard at an actual
// entry may clear that bit. Shared PCs must satisfy every applicable width.
func priceCoarse(rows []clockBlock, sites map[uint32]bool, tags map[uint32]uint8, guards map[uint32]ir.ClockGuard, long map[uint32]uint32) {
	byKey := make(map[clockKey]*clockBlock, len(rows))
	for i := range rows {
		byKey[rows[i].clockKey] = &rows[i]
	}
	type summary struct {
		cost       uint32
		exact      bool
		safety     ir.ClockSafety
		incomplete bool
		decoded    bool // a non-alternate row was seen
		seen       bool
	}
	pcs := make(map[uint32]*summary)
	for i := range rows {
		r := &rows[i]
		s := pcs[r.PC]
		if s == nil {
			s = &summary{}
			pcs[r.PC] = s
		}
		// One token covers every width at this PC. Even a length-compatible
		// alternate may reach a device, but only decoded widths set the
		// price when available.
		cost, exact, proof, complete := coarseWalk(r, byKey, sites)
		s.incomplete = s.incomplete || !complete
		s.safety.Exact = s.safety.Exact || proof.Exact
		s.safety.Guard.Require(proof.Guard.Inputs, proof.Guard.Limit)
		s.exact = s.exact || exact
		if r.Alternate && s.decoded {
			continue
		}
		if !r.Alternate && !s.decoded {
			s.decoded, s.cost = true, 0
		}
		s.cost = max(s.cost, cost)
		s.seen = true
	}
	for pc, s := range pcs {
		if !s.seen {
			continue
		}
		// A missing continuation invalidates the safety proof for every
		// width. Preserve the original coarse time charge: substituting
		// the estimator here could move a deadline on a decoded path.
		if guards != nil && s.incomplete {
			s.exact = true
		}
		code := (s.cost + 2) / 4
		if code > coarseMaxCode {
			if long != nil && sites[pc] && !s.incomplete {
				long[pc] = s.cost
			}
			continue
		}
		tag := uint8(max(code, 1))
		if guards != nil && s.exact && !s.safety.Exact && !s.incomplete {
			s.exact = s.safety.Guard.Inputs != 0
			if s.exact {
				guards[pc] = s.safety.Guard
			}
		}
		if s.exact {
			tag |= coarseExact
		}
		tags[pc] = tag
	}
}

func coarseWalk(r *clockBlock, byKey map[clockKey]*clockBlock, sites map[uint32]bool) (uint32, bool, ir.ClockSafety, bool) {
	var proof ir.ClockSafety
	var cost uint32
	exact := false
	for step := 0; r != nil && step < coarseMaxSteps; step++ {
		cost += r.Base - r.IORebate
		exact = exact || r.device
		proof.Append(r.safety)
		if r.Stop {
			cost += r.Taken / 2
			return cost, exact, proof, true
		}
		if r.wrapsBank() || sites[r.End] {
			return cost, exact, proof, true
		}
		r = byKey[clockKey{r.End, r.ExitMX}]
	}
	return cost, exact, proof, false
}

// A literal checkpoint statement, before ClockPositions decorates it.
var clockSite = regexp.MustCompile(`(?:cpu_trace_block|sr_compact_run_block)\(cpu, (?:\w+, )?0x([0-9A-Fa-f]{6})u?\)`)

// Shared checkpoints previously took the exact estimator. Their price
// must be independent of the branch, alignment, data bank and live width.
// Never introduce one as a new stop when pricing its predecessors.
func fixedSharedTags(rows []clockBlock, sites map[uint32]bool, tags map[uint32]uint8) map[uint32]uint8 {
	fixed := make(map[uint32]uint8)
	for _, r := range rows {
		tag := tags[r.PC]
		if last, seen := fixed[r.PC]; seen && last == 0 {
			continue
		}
		if tag == 0 || tag&coarseExact != 0 || !r.Stop && !sites[r.fallthroughPC()] || r.Uncertain ||
			r.DirectPage != 0 || r.IORebate != 0 || r.Taken != 0 || r.Base != uint32(tag)*4 {
			tag = 0
		}
		fixed[r.PC] = tag
	}
	return fixed
}

func collectClockSites(source string, sites map[uint32]bool) {
	for _, m := range clockSite.FindAllStringSubmatch(source, -1) {
		if pc, err := strconv.ParseUint(m[1], 16, 32); err == nil {
			sites[uint32(pc)] = true
		}
	}
}
