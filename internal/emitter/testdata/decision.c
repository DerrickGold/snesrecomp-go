#include "snesrecomp/game/cpu.h"
#include "snesrecomp/game/trace.h"
#include <stdio.h>
#include <string.h>

uint32 g_sr_current_guest_block;
#include "graphs.inc"

static uint8 ram[0x2000];
static uint32 seed = 879259u;
static uint16 next(void) {
    seed = seed * 1664525u + 1013904223u;
    return (uint16)(seed >> 12);
}
static unsigned read_le(unsigned i, int narrow) {
    return ram[i] | (narrow ? 0 : ram[i+1] << 8);
}
static void nz(CpuState *s, unsigned v, int narrow) {
    s->_flag_Z = v == 0;
    s->_flag_N = v >> (narrow ? 7 : 15);
    s->P = (s->P & 0x7d) | (s->_flag_Z << 1) | (s->_flag_N << 7);
}

// Independent reference. The original speculation discards everything on a
// failed read. Checked continuations resume before the failed block and
// preserve the preceding LDX. The invariant DB check moves to the entry.
static int reference(CpuState *s, int m, int x) {
    if (!s->ram || s->emulation || s->m_flag != m || s->x_flag != x ||
        s->D + 4 > 0x1ffe + x) return 0;
    unsigned index = read_le(s->D + 4, x);
#ifdef TEST_LOCAL_CONTINUATIONS
    if (s->DB & 0x40) return 0;
#else
    if (index && ((s->DB & 0x40) || index + 3 > 0x1ffe + m)) return 0;
#endif
    s->X = index;
    nz(s, index, x);
    if (!index) return 3;
#ifdef TEST_LOCAL_CONTINUATIONS
    if (index + 3 > 0x1ffe + m) return 1;
#endif
    unsigned value = read_le(index + 3, m);
    s->A = value | (m ? s->A & 0xff00 : 0);
    nz(s, value, m);
    s->_flag_N = ((value - 117u) >> (m ? 7 : 15)) & 1;
    s->_flag_Z = value == 117;
    s->_flag_C = value >= 117;
    return s->_flag_C ? 4 : 2;
}

int main(void) {
    int (*graphs[])(CpuState *) = {graph00, graph01, graph10, graph11};
    for (unsigned mode = 0; mode < 4; ++mode) {
        int m = mode >> 1, x = mode & 1;
        unsigned seen = 0;
        for (unsigned i = 0; i < 10000; ++i) {
            CpuState a = {0}, b;
            a.ram = ram;
            a.A = next(); a.X = next(); a.Y = next(); a.P = next();
            a._flag_C = next() & 1; a._flag_V = next() & 1;
            a._flag_N = next() & 1; a._flag_Z = next() & 1;
            a.m_flag = m; a.x_flag = x; a.DB = next() & 0xbf;
            a.D = 0x100;
            unsigned index = next() & (x ? 0xff : 0xfff);
            switch (i % 16) {
            case 0: index = 0; break;
            case 1: index = 0x1ffb + m; break;
            case 2: index = 0x1ffc + m; break;
            case 3: a.D = 0x1ffb + x; break;
            case 4: a.DB = 0x40; break;
            case 5: a.D = 0xffff; break;
            case 6: a.emulation = 1; break;
            case 7: a.m_flag ^= 1; break;
            case 8: a.x_flag ^= 1; break;
            case 9: a.ram = NULL; break;
            case 10: a.D = 0x1ffa + x; break;
            }
            if (a.D + 4 < 0x2000) ram[a.D + 4] = index;
            if (a.D + 5 < 0x2000) ram[a.D + 5] = index >> 8;
            unsigned v = i % 3 ? next() : 117;
            if (index + 3 < 0x2000) ram[index + 3] = v;
            if (index + 4 < 0x2000) ram[index + 4] = v >> 8;
            memcpy(&b, &a, sizeof a);
            g_sr_current_guest_block = 0xabcd;
            int expected = reference(&a, m, x);
            int got = graphs[mode](&b);
            unsigned pc = expected == 0 ? 0xabcd : (expected == 3 || expected == 1) ? 0x808000 : 0x808010;
            if (expected != got || pc != g_sr_current_guest_block || memcmp(&a, &b, sizeof a)) {
                fprintf(stderr, "mode %u iteration %u expected %d got %d\n", mode, i, expected, got);
                return 1;
            }
            seen |= 1u << got;
        }
        unsigned want = 0x1d;
#ifdef TEST_LOCAL_CONTINUATIONS
        if (!x) want |= 2;
#endif
        if (seen != want) return 2;
    }
    return 0;
}
