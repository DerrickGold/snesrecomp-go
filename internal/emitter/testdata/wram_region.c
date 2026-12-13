#include "snesrecomp/game/cpu.h"
#include "snesrecomp/game/trace.h"
#include <stdio.h>
#include <string.h>

uint32 g_sr_current_guest_block;
#include "regions.inc"

static uint8 ram[0x20000], initial[sizeof ram], expected[sizeof ram];
static unsigned seed = 189247;
static uint16 next(void) {
    seed = seed * 1664525u + 1013904223u;
    return (uint16)(seed >> 8);
}
static unsigned load(unsigned a, unsigned m) {
    return ram[a] | (m ? 0 : ram[a+1] << 8);
}
static void store(unsigned a, unsigned m, unsigned value) {
    ram[a] = value;
    if (!m) ram[a+1] = value >> 8;
}
static void nz(CpuState *s, unsigned v, int narrow) {
    s->_flag_N = v >> (narrow ? 7 : 15);
    s->_flag_Z = v == 0;
}

// Independent byte-wise model. Return the first unexecuted guest block.
// The two stores in the first block overlap the following iteration's load.
// The second block must check its final access before its first write.
static const int x_delta[] = {1, 2, -4, 8, 0};
static int reference(CpuState *s, int mode) {
    unsigned m = (mode >> 1) & 1, x = mode & 1, sub = mode & 4;
    unsigned end = 0x1ffe + m, mask = m ? 255 : 65535, index = x ? 255 : 65535;
    unsigned sign = (mask + 1) >> 1;
    if (s->emulation || s->_flag_D || s->m_flag != m || s->x_flag != x || !s->ram) return 0;
    for (int i = 0; i < (mode & 8 ? 32 : 1); ++i) {
        unsigned start = s->D + s->X, nx = (s->X + x_delta[mode >> 4]) & index;
        if (start + 1 > end || s->D + nx > end) return 0;
        g_sr_current_guest_block = 0x808000;
        unsigned v = load(start, m);
        nz(s, v, m);
        s->P = (s->P & 0x7d) | (s->_flag_Z << 1) | (s->_flag_N << 7);
        unsigned carry = s->_flag_C, r;
        if (sub) {
            r = (v - 12 + carry) & mask;
            s->_flag_C = v >= 12 - carry;
            s->_flag_V = (v & sign) && !(r & sign);
        } else {
            r = (v + 11 + carry) & mask;
            s->_flag_C = v + 11 + carry > mask;
            s->_flag_V = !(v & sign) && (r & sign);
        }
        s->A = (s->A & ~mask) | r;
        store(start + 1, m, r);
        s->X = nx;
        nz(s, nx, x);
        store(s->D + nx, m, r);
        if ((s->DB & 0x40) || 0x80u + s->Y > end || 0x10000u + s->Y > 0x1fffeu + m) return 1;
        g_sr_current_guest_block = 0x808010;
        store(0x10000u + s->Y, m, r);
        store(0x80u + s->Y, m, load(0x80u + s->Y, m) + 1);
        s->Y = (s->Y - 1) & index;
        nz(s, s->Y, x);
        if (s->_flag_Z) return 2;
    }
    return 0;
}

int main(void) {
    _Static_assert(sizeof regions / sizeof *regions == 16 * (sizeof x_delta / sizeof *x_delta), "mode count");
    for (int mode = 0; mode < (int)(sizeof regions / sizeof *regions); ++mode) {
        unsigned seen = 0;
        for (int i = 0; i < 1024; ++i) {
            CpuState a = {0}, b;
            a.ram = ram;
            a.m_flag = (mode >> 1) & 1; a.x_flag = mode & 1;
            a.A = next(); a.X = next() & 63; a.Y = (next() & 63) + 1;
            a.P = next(); a.D = 0x80; a.DB = next() & 0xbf;
            a._flag_C = next() & 1; a._flag_V = next() & 1;
            a._flag_Z = next() & 1; a._flag_N = next() & 1;
            switch (i % 20) {
            case 0: a.D = 0x1ff8; a.X = 0; a.Y = 16; break;
            case 1: a.D = 0xfffe; break;
            case 2: a.DB |= 0x40; break;
            case 3: a._flag_D = 1; break;
            case 4: a.m_flag ^= 1; break;
            case 5: a.emulation = 1; break;
            case 6: a.ram = NULL; break;
            case 7: a.X = 255; a.Y = 1; break;
            case 8: a.X = 0; a.Y = 1; break;
            case 9: a.Y = 32; break;
            case 10: a.Y = 33; break;
            case 11: a.Y = 0; break;
            case 12: a.Y = (mode & 1) ? 255 : 65535; break;
            case 13: a.D = 0x1ffe; a.X = 0; break;
            case 14: a.X = 2; a.Y = 4; break;
            case 15: a.X = 251; a.Y = 2; break;
            case 16: a.D = 0x1ffb; a.X = 0; break;
            case 17: a.x_flag ^= 1; break;
            }
            for (int n = 0; n < 64; ++n) initial[0x80+n] = next();
            memcpy(&b, &a, sizeof a);
            memcpy(ram, initial, sizeof ram);
            g_sr_current_guest_block = 123;
            int want = reference(&a, mode);
            unsigned last = g_sr_current_guest_block;
            memcpy(expected, ram, sizeof ram);
            memcpy(ram, initial, sizeof ram);
            g_sr_current_guest_block = 123;
            int got = regions[mode](&b);
            if (got != want || g_sr_current_guest_block != last ||
                memcmp(&a, &b, sizeof a) || memcmp(ram, expected, sizeof ram)) {
                fprintf(stderr, "mode %d test %d expected %d got %d\n", mode, i, want, got);
                return 1;
            }
            seen |= 1u << got;
        }
        if (seen != 7) return 2;
    }
    return 0;
}
