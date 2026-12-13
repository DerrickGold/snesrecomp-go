#include <stdio.h>
#include <string.h>
#include "snesrecomp/game/cpu.h"

// Stand in for possible bus callbacks. Native WRAM accesses must agree
// with this path, including an alias between the store and increment.
#undef cpu_write16
#undef cpu_read16
static unsigned hits, io;
static unsigned address(uint8 bank, uint16 offset) {
    if (offset >= 0x1fff || (bank & 0x40)) {
        ++io;
        return (unsigned)offset + 0x8000u;
    }
    return offset;
}
uint16 cpu_read16(CpuState *cpu, uint8 bank, uint16 offset) {
    return sr_read_wram16(cpu, address(bank, offset));
}
void cpu_write16(CpuState *cpu, uint8 bank, uint16 offset, uint16 value) {
    sr_write_wram16(cpu, address(bank, offset), value);
}
#include "runs.inc"

int main(void) {
    static uint8 a[0x20000], b[0x20000];
    unsigned accepted = 0, rejected = 0;
    for (unsigned k = 0; k < 2; ++k) {
        const uint8 *seq = samples[k];
        if (seq[0] != 1) return 2;
        for (unsigned i = 0; i < 2048; ++i) {
            CpuState expected, actual;
            memset(&expected, 0, sizeof expected);
            expected.ram = a;
            expected.A = i * 97;
            expected.P = i * 33;
            expected._flag_C = (i >> 2) & 1;
            expected._flag_V = (i >> 6) & 1;
            expected.m_flag = i & 1;
            expected.x_flag = (i >> 1) & 1;
            expected.X = (i >> 8) & 7;
            expected.Y = i ^ 0x8421;
            expected.D = 12;
            switch ((i >> 3) & 7) {
            case 1: expected._flag_D = 1; break;
            case 2: expected.emulation = 1; break;
            case 3: expected.DB = 0x40; break;
            case 4: expected.D = 0x1ffe; break;
            case 5: expected.X = expected.x_flag ? 255 : 65535; break;
            case 6: expected.X = 0x1ff9; break;
            case 7: expected.DB = 0x80; break;
            }
            memset(a, (i * 37) >> 2, sizeof a);
            memcpy(b, a, sizeof a);
            memcpy(&actual, &expected, sizeof expected);
            actual.ram = b;
            io = hits = 0;
            // The bytes after the prefix are exactly the original instructions.
            sr_compact_run(&expected, seq + 2);
            unsigned callbacks = io;
            if (hits) return 3;
            io = 0;
            sr_compact_run(&actual, seq);
            if (hits) ++accepted;
            else ++rejected;
            actual.ram = a;
            if (hits > 1 || (hits && callbacks) || io != callbacks ||
                memcmp(&expected, &actual, sizeof actual) || memcmp(a, b, sizeof a)) {
                fprintf(stderr, "sample %u case %u hits %u callbacks %u/%u\n", k, i, hits, callbacks, io);
                return 1;
            }
        }
    }
    return !rejected || ((SNESRECOMP_FAST_BUS > 1) != !!accepted);
}
