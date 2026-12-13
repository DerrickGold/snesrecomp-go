package codegen

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// Final pool offsets include suffix sharing and physical layout. Keep the
// original call in the fallback argument so a paging backend can still
// replace its record with a page descriptor. Dynamic PCs stay untouched.
func writeRecordTickets(h, c *strings.Builder, files map[string]string, records map[string]string, offsets map[string]int, size int) {
	sites := map[string]ir.RecordTicket{}
	counts := map[uint32]int{}
	for _, src := range files {
		for _, m := range runSite.FindAllStringSubmatch(src, -1) {
			if m[1] != "_block" || !strings.HasPrefix(m[3], "0x") {
				continue
			}
			pc, err := strconv.ParseUint(strings.TrimSuffix(m[3], "u"), 0, 24)
			r, ok := records[m[2]]
			off, found := offsets[r]
			if err != nil || !ok || !found || len(r) == 0 || off > size-len(r) {
				continue
			}
			ticket, ok := ir.MakeRecordTicket(uint32(pc), off, size)
			if !ok {
				continue
			}
			counts[ticket.Prefix]++
			sites[m[0]] = ticket
		}
	}
	var prefixes []uint32
	total, n := 0, 0
	for prefix, count := range counts {
		// Amortize a separate entry point over several static call sites.
		if count >= 4 {
			prefixes = append(prefixes, prefix)
			total += count
		}
	}
	if total == 0 {
		return
	}
	slices.Sort(prefixes)
	for file, src := range files {
		files[file] = runSite.ReplaceAllStringFunc(src, func(call string) string {
			t, ok := sites[call]
			if !ok || counts[t.Prefix] < 4 {
				return call
			}
			n = t.PCBits
			return fmt.Sprintf("sr_compact_ticket(cpu, sr_compact_enter_%06x, 0x%08xu, %s);", t.Prefix, t.Value, strings.TrimSuffix(call, ";"))
		})
	}
	fmt.Fprintf(h, "#define SNESRECOMP_COMPACT_PACKED_TICKETS %d\n", total)
	h.WriteString(`#define SR_COMPACT_RECORD_POOL sr_compact_run_data
#ifdef SR_COMPACT_RECORD_POOL
#define sr_compact_ticket(cpu, entry, arg, fallback) entry((cpu), (arg))
#else
#define sr_compact_ticket(cpu, entry, arg, fallback) fallback
#endif
`)
	c.WriteString(`
#ifdef SR_COMPACT_RECORD_POOL
#ifndef SNESRECOMP_COMPACT_TICKET_ATTRIBUTES
#define SNESRECOMP_COMPACT_TICKET_ATTRIBUTES
#endif
`)
	const useOffsets = "#if defined(SR_COMPACT_RECORD_POOL) && defined(SNESRECOMP_COMPACT_TICKET_OFFSETS) && SNESRECOMP_COMPACT_TICKET_OFFSETS\n"
	h.WriteString(useOffsets)
	c.WriteString(useOffsets)
	writeOffsetEntries(h, c, prefixes, n, size)
	h.WriteString("#else\n")
	c.WriteString("#else\n")
	for _, p := range prefixes {
		signature := fmt.Sprintf("void sr_compact_enter_%06x(CpuState *cpu, uint32 arg)", p)
		fmt.Fprintf(h, "%s;\n", signature)
		fmt.Fprintf(c, `NOINLINE SNESRECOMP_COMPACT_TICKET_ATTRIBUTES %s {
    sr_compact_run_enter_block(cpu, (0x%06xu | (arg & 0x%xu)));
    sr_compact_run(cpu, SR_COMPACT_RECORD_POOL + (arg >> %d));
}
`, signature, p, (1<<n)-1, n)
	}
	h.WriteString("#endif\n")
	c.WriteString("#endif\n#endif\n")
}

// The optional offset form keeps block entry in the caller. A constant
// ticket selects a 64 KiB portion of the pool at compile time. Only two
// bytes remain for the caller to materialize, even on a narrow ISA.
func writeOffsetEntries(h, c *strings.Builder, prefixes []uint32, bits, size int) {
	var cases strings.Builder
	for i := 0; i < size; i += 65536 {
		name := fmt.Sprintf("sr_compact_slice_%02x", i>>16)
		sig := "void " + name + "(CpuState *cpu, uint32 offset)"
		fmt.Fprintf(h, "%s;\n", sig)
		fmt.Fprintf(c, `NOINLINE SNESRECOMP_COMPACT_TICKET_ATTRIBUTES %s {
    sr_compact_run(cpu, SR_COMPACT_RECORD_POOL + %du + offset);
}
`, sig, i)
		fmt.Fprintf(&cases, "    case %d: %s(cpu, low); break;\n", i>>16, name)
	}
	h.WriteString(`#if defined(__GNUC__) || defined(__clang__)
__attribute__((always_inline))
#endif
static inline void sr_compact_offset_entry(CpuState *cpu, uint32 offset) {
    uint32 high = (offset >> 8) & 255u;
#if defined(__GNUC__) || defined(__clang__)
    __asm__("" : "+r"(high));
#endif
    uint32 low = (high << 8) | (offset & 255u);
    switch (offset >> 16) {
`)
	h.WriteString(cases.String())
	h.WriteString("    }\n}\n")
	for _, p := range prefixes {
		fmt.Fprintf(h, `#define sr_compact_enter_%06x(cpu, arg) do { \
    sr_compact_run_enter_block((cpu), (0x%06xu | ((arg) & 0x%xu))); \
    sr_compact_offset_entry((cpu), (arg) >> %d); \
} while (0)
`, p, p, (1<<bits)-1, bits)
	}
}
