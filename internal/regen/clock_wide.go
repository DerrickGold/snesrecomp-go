package regen

import (
	"fmt"
	"math"
	"strings"
)

// A new coarse price for a formerly untagged block can move a deadline.
// Index only complete timing rows and encode the exact estimator terms,
// including the live width, data-bank rebate, D and taken penalty. Keep
// the original untagged entry, so device checks remain unchanged.
func wideClockHeader(header string, costs map[uint32]uint32, rows []clockBlock) string {
	var code strings.Builder
	code.WriteString(clockWideC)
	count := 0
	// clockBlocks sorts by PC and M/X. Merge identical rows at one PC.
	for start := 0; start < len(rows); {
		pc := rows[start].PC
		end := start + 1
		for end < len(rows) && rows[end].PC == pc {
			end++
		}
		group := rows[start:end]
		start = end
		if pc > 0xffffff || costs[pc] <= 4*coarseMaxCode {
			continue
		}
		var seen uint8
		for _, r := range group {
			if r.MX > 3 || seen&(1<<r.MX) != 0 || r.Base > math.MaxUint16 || !r.validExtent() || r.End-pc > math.MaxUint16 || r.DirectPage > 255 || r.IORebate > 255 || r.IORebate > r.Base || r.Taken != 0 && (r.Taken != 6 || !r.Stop) {
				continue
			}
			var mask uint8
			for _, alt := range group {
				if alt.MX <= 3 && alt.validExtent() && alt.Base == r.Base && alt.End == r.End && alt.DirectPage == r.DirectPage && alt.IORebate == r.IORebate && alt.Stop == r.Stop && alt.Taken == r.Taken {
					mask |= 1 << alt.MX
				}
			}
			seen |= mask
			if r.Stop {
				mask |= 16
			}
			if r.Taken != 0 {
				mask |= 32
			}
			if count == 0 {
				code.WriteString("    static const struct sr_wide_row { uint32_t pc_mask; uint16_t length, base; uint8_t dp, io; } prices[] = {\n")
			}
			fmt.Fprintf(&code, "        {0x%06x%02xu,%d,%d,%d,%d},\n", pc, mask, r.End-pc, r.Base, r.DirectPage, r.IORebate)
			count++
		}
	}
	if count == 0 {
		code.WriteString("    (void)token; (void)next; (void)mx; (void)dp; (void)db; (void)clocks;\n")
	} else {
		code.WriteString(clockWideLookupC)
	}
	code.WriteString("    return false;\n}\n")
	end := strings.LastIndex(header, "#endif")
	if end < 0 {
		return header + code.String()
	}
	return header[:end] + code.String() + header[end:]
}

const clockWideC = `
/* --clock-wide. Keep the untagged checkpoint. This time-only shortcut
 * returns the same clocks as sr_clock_estimate_token for one complete
 * timing row. On a miss retry that estimator with the original inputs. */
#define SR_CLOCK_WIDE 1
static inline bool sr_clock_wide_cost(uint32_t token, uint32_t next, unsigned mx,
                                      unsigned dp, unsigned db, uint32_t *clocks) {
`

const clockWideLookupC = `    };
    if (!clocks || token > 0xffffffu || mx > 3u) return false;
    const uint32_t n = sizeof prices / sizeof prices[0];
    uint32_t lo = 0, hi = n;
    while (lo < hi) {
        uint32_t mid = (lo + hi) >> 1;
        if ((prices[mid].pc_mask >> 8) < token) lo = mid + 1u;
        else hi = mid;
    }
    for (; lo < n && (prices[lo].pc_mask >> 8) == token; ++lo) {
        const struct sr_wide_row *r = &prices[lo];
        if (!(r->pc_mask & (1u << mx))) continue;
        const uint32_t end = sr_clock_fallthrough(token, token + r->length);
        if (!(r->pc_mask & 16u) && next != end) return false;
        uint32_t cost = r->base;
        if (dp) cost += r->dp;
        if ((db & 127u) < 64u) cost -= r->io;
        if ((r->pc_mask & 32u) && next != end) cost += 6u;
        *clocks = cost;
        return true;
    }
`
