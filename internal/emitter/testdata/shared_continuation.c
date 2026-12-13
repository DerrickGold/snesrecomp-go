#include "snesrecomp/game/cpu.h"
#include "snesrecomp/game/trace.h"
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

uint32 g_sr_current_guest_block;
static unsigned middle, calls;
static void WatchdogCheck(void) {}
// The bus fallback uses different storage for a non-WRAM bank.
static void sr_compact_op_111111111111111111111111(CpuState *s, unsigned op) {
    unsigned a = op & 1 ? s->X + 3u + ((s->DB & 0x40) ? 0x4000 : 0) : s->D + 1u;
    unsigned narrow = op >> 1;
    unsigned v = s->ram[a] | (narrow ? 0 : s->ram[a + 1] << 8);
    v = (v + 1) & (narrow ? 255 : 65535);
    s->ram[a] = v;
    if (!narrow) s->ram[a + 1] = v >> 8;
    s->_flag_Z = !v;
    s->_flag_N = v >> (narrow ? 7 : 15);
    calls++;
}
// Check the trace PC immediately before the local exit updates it.
static uint32 previous_pc;
static void capture_trace(CpuState *cpu, uint32 pc) {
    previous_pc = g_sr_current_guest_block;
    cpu_trace_block(cpu, pc);
}
#define cpu_trace_block capture_trace
#include "paths.inc"

int main(void) {
    RecompReturn (*ref[])(CpuState *) = {Old_M0X0, Old_M0X1, Old_M1X0, Old_M1X1};
    RecompReturn (*path[])(CpuState *) = {Owner_M0X0, Owner_M0X1, Owner_M1X0, Owner_M1X1};
    static uint8 expected[0x20000], actual[0x20000];
    for (unsigned k = 0; k < 4; ++k) {
        unsigned seen = 0;
        for (unsigned n = 0; n < 256; ++n) {
            CpuState a = {0}, b;
            middle = (k & 1) && (n & 1);
            a.ram = expected;
            a.A = 0xaabc; a.P = 0xa5; a._flag_C = 1; a._flag_V = 1;
            a.m_flag = k >> 1; a.x_flag = k & 1;
            a.X = 2; a.D = 12;
            switch ((n >> 1) & 7) {
            case 1: a.emulation = 1; break;
            case 2: a.x_flag ^= 1; break;
            case 3: a.m_flag ^= 1; break;
            case 4: a.DB = 0x40; break;
            case 5: a.D = 0x1fff; break;
            case 6: a.X = 0x1ffc + (k >> 1); break;
            case 7: a.D = 4; break; /* alias the two stores */
            }
            memset(expected, 0, sizeof expected);
            memset(expected + a.D + 1, (n & 16) ? 255 : 8, 2);
            memset(expected + a.X + 3, (n & 32) ? 0x88 : 1, 2);
            memcpy(actual, expected, sizeof actual);
            memcpy(&b, &a, sizeof b);
            g_sr_current_guest_block = 0;
            calls = 0;
            unsigned want = ref[k](&a);
            unsigned total = calls, second = calls - !middle;
            // With an 8-bit negative second operand the loop can outlast
            // the 32 native iterations. A middle entry skips the first store.
            unsigned slow = (k >= 2 && total > 64) ? total - (64 - middle) : 0;
            unsigned pc = g_sr_current_guest_block, previous = previous_pc;
            calls = 0;
            g_sr_current_guest_block = 0;
            a.ram = b.ram = actual;
            unsigned got = path[k](&b);
            if (got != want || pc != g_sr_current_guest_block || previous != previous_pc ||
                memcmp(&a, &b, sizeof a) || memcmp(actual, expected, sizeof actual) ||
                (SNESRECOMP_FAST_BUS > 1
                    ? ((!(n & 14) && calls != slow) || (((n >> 1) & 7) == 4 && calls != second))
                    : calls != total)) {
                fprintf(stderr, "mode %u case %u want %u got %u pc %x/%x slow %u\n",
                        k, n, want, got, pc, g_sr_current_guest_block, calls);
                return 1;
            }
            seen |= 1u << (got & 7);
        }
        if (seen != (k < 2 ? 28 : 12)) return 2;
    }
    return 0;
}
