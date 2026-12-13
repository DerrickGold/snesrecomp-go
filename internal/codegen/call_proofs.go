package codegen

import (
	"fmt"
	"strings"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

const leafFastPath = `#if SNESRECOMP_FAST_WRAM_CALLS && SNESRECOMP_FAST_BUS > 1 && SNESRECOMP_COMPACT_SHIPPING && SNESRECOMP_MINIMAL_ACTIVATION_STACK && SNESRECOMP_MINIMAL_ENTRY_DIAGNOSTICS && !SNESRECOMP_TRACE && !SNESRECOMP_TRACE_RECORDER && !SNESRECOMP_WATCHDOG && !SNESRECOMP_COUNT_WATCHDOG_HEADERS && !defined(SNESRECOMP_FAST_BUS_IMPLEMENTATION) && !defined(SNESRECOMP_CALL_STATS) && SNESRECOMP_BLOCK_TRACE_MODE != SNESRECOMP_BLOCK_TRACE_FULL
`

// Share the invariant part of preflight. Return a pointer without writing
// through it. Each caller must still finish its own address and stack tests.
const checkedFrameSupport = leafFastPath + `
static NOINLINE uint8 *sr_checked_leaf_frame(CpuState *cpu, uint16 entry_s, unsigned bytes, unsigned mx) {
    extern bool g_tailcall_context_valid;
    const unsigned top = cpu->S;
    if (cpu->emulation || !cpu->ram || g_tailcall_context_valid ||
        (unsigned)g_recomp_stack_top >= kRuntimeRecompStackCapacity ||
        top - 3u >= 0x2000u - 3u || top - bytes > entry_s ||
        cpu->m_flag != (mx >> 1) || cpu->x_flag != (mx & 1u)) return NULL;
    return cpu->ram + top + 1u - bytes;
}
#endif
`

// Scan only proven ordinary WRAM. A failed scan touches no destination
// bytes. Reject index wrap, bank carry, overlapping copies and writes to
// the current stack images. The sentinel is read but never copied.
const checkedCopySupport = `
#include <string.h>
static NOINLINE int sr_checked_terminated_copy(CpuState *real, unsigned src, unsigned dst,
        unsigned x, unsigned y, unsigned mask, unsigned width, unsigned stop, unsigned low) {
    unsigned base=0, size=0x2000u;
    if (real->DB==0x7eu || real->DB==0x7fu) {
        base=(real->DB-0x7eu)<<16;
        size=0x10000u;
    } else if (real->DB & 0x40u) return -1;
    src+=x;
    dst+=y;
    for (unsigned n=0; n<256u*width; n+=width) {
        if (x+n>mask || y+n>mask || src+n+width>size) return -1;
        unsigned value=real->ram[base+src+n];
        if (width==2u) value|=(unsigned)real->ram[base+src+n+1u]<<8;
        if (value!=stop) continue;
        if (!n) return 0;
        if (dst+n>size || (src<dst+n && dst<src+n+width) ||
            (base+dst<=real->S && low<base+dst+n)) return -1;
        memcpy(real->ram+base+dst, real->ram+base+src, n);
        return (int)n;
    }
    return -1;
}
`

func writeTerminatedCopy(b *strings.Builder, cp *ir.TerminatedCopy, stack int) {
	fmt.Fprintf(b, `        {
        int step = sr_checked_terminated_copy(real, %du, %du, %s, %s, %du, %du, %du, top + 1u - %du);
        if (step < 0) goto leaf_retry;
        cpu->X = (uint16)(cpu->X + step);
        cpu->Y = (uint16)(cpu->Y + step);
        }
`, cp.Source.Offset, cp.Destination.Offset, regName(*cp.Source.Index), regName(*cp.Destination.Index), (1<<(8*cp.IndexWidth))-1, cp.Width, cp.Stop, stack)
}

// Equivalent to mirrors_to_p, the width-only change and p_to_mirrors.
// D and I are immutable on this path. The staged mode must be restored
// on every return, but truncation of X and Y is observable after return.
func writeLeafStatus(b *strings.Builder, ins []ir.Op) bool {
	if len(ins) != 1 {
		return false
	}
	var mask, bit byte
	switch op := ins[0].(type) {
	case ir.RepFlags:
		mask = op.Mask
	case ir.SepFlags:
		mask, bit = op.Mask, 1
	default:
		return false
	}
	if mask & ^byte(0x30) != 0 {
		return false
	}
	if mask&0x10 != 0 {
		fmt.Fprintf(b, "        cpu->x_flag = %d;\n", bit)
	}
	if mask&0x20 != 0 {
		fmt.Fprintf(b, "        cpu->m_flag = %d;\n", bit)
	}
	b.WriteString(`        if (cpu->x_flag) { cpu->X &= 255u; cpu->Y &= 255u; }
        cpu->P = (uint8)((cpu->_flag_C ? 1 : 0) | (cpu->_flag_Z ? 2 : 0) |
            (real->_flag_I ? 4 : 0) | (real->_flag_D ? 8 : 0) |
            (cpu->x_flag ? 16 : 0) | (cpu->m_flag ? 32 : 0) |
            (cpu->_flag_V ? 64 : 0) | (cpu->_flag_N ? 128 : 0));
`)
	return true
}

func writeRegisterStack(b *strings.Builder, op ir.RegisterStack, depth *int) {
	field := regName(op.Reg)
	if !op.Pull {
		for i := op.Width - 1; i >= 0; i-- {
			*depth++
			fmt.Fprintf(b, "        low[-%d] = (uint8)(%s >> %d);\n", *depth, field, 8*i)
		}
		return
	}
	fmt.Fprintf(b, "        { %s v = low[-%d];\n", ctype(op.Width), *depth)
	*depth--
	rhs := "v"
	if op.Width == 2 {
		fmt.Fprintf(b, "          v |= (uint16)low[-%d] << 8;\n", *depth)
		*depth--
	} else if op.Reg == ir.A {
		rhs = preserveHigh(field, "v")
	}
	fmt.Fprintf(b, "          %s = %s;\n", field, rhs)
	for _, line := range setNZ("v", op.Width) {
		fmt.Fprintf(b, "          %s\n", line)
	}
	b.WriteString("        }\n")
}
