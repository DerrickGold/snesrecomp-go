package codegen

import (
	"strconv"
	"strings"
)

// Only wrap constants from typed operand bindings. Preserve the operand
// type, the original helper identity and the full guest address.
func (c *CompactCatalog) literalArgument(value string) string {
	if !c.PackedLiterals {
		return value
	}
	n, err := strconv.ParseUint(strings.TrimSuffix(value, "u"), 0, 16)
	if err != nil || n <= 255 {
		return value
	}
	return "sr_compact_literal16(" + value + ")"
}

// Splitting a literal without a register constraint simply folds back to
// a constant pool load. The empty constraint contains no machine instruction.
// Keep the original pointer on relocatable pools and non-GNU targets.
const literalHelpers = `
#include <stdint.h>
#define SNESRECOMP_COMPACT_PACKED_LITERALS 1
#if defined(__GNUC__) || defined(__clang__)
static inline __attribute__((always_inline)) uint32 sr_compact_literal16(uint32 v) {
    uint32 hi = v >> 8;
    __asm__("" : "+r"(hi));
    return (hi << 8) + (v & 255u);
}
static inline __attribute__((always_inline)) const uint8 *sr_compact_cursor(const uint8 *p) {
    uintptr_t addr = (uintptr_t)p;
    if (__builtin_constant_p(addr)) {
        uintptr_t base = addr & ~(uintptr_t)255u;
        __asm__("" : "+r"(base));
        return (const uint8 *)(base + (addr & 255u));
    }
    return p;
}
#else
#define sr_compact_literal16(v) (v)
#define sr_compact_cursor(p) (p)
#endif
`
