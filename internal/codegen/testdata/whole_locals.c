#include <stddef.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include "snesrecomp/game/generated_support.h"
#include "snesrecomp/game/trace.h"

// Test both live and proven widths, including deliberately stale packed P.
#define STATE_BYTES offsetof(CpuState, ram)
static uint8 memory[2][0x20000];
static struct Observation {
    uint8 state[STATE_BYTES];
    uint32 kind, address, value;
} events[2][128];
static unsigned which, count[2], seed;

static uint16 observe(CpuState *cpu, unsigned kind, uint8 bank, uint16 addr, uint16 value) {
    if (count[which] >= 128) abort();
    struct Observation *e = &events[which][count[which]++];
    memcpy(e->state, cpu, STATE_BYTES);
    e->kind = kind;
    e->address = ((uint32)bank << 16) | addr;
    e->value = value;
    if (seed & 0x10) {
        cpu->X ^= addr;
        cpu->Y += 37;
        cpu->A ^= (uint16)(value + 0x9347);
        cpu->P ^= 0xc3;
        cpu->_flag_C ^= 1;
        cpu->_flag_D ^= 1;
        cpu->m_flag ^= 1;
        cpu->x_flag ^= 1;
    }
    return (uint16)(addr ^ cpu->A ^ cpu->ram[addr] ^ seed * 377u);
}
uint8 cpu_read8(CpuState *cpu, uint8 bank, uint16 addr) {
    return (uint8)observe(cpu, 1, bank, addr, 0);
}
uint16 cpu_read16(CpuState *cpu, uint8 bank, uint16 addr) {
    return observe(cpu, 2, bank, addr, 0);
}
void cpu_write8(CpuState *cpu, uint8 bank, uint16 addr, uint8 v) {
    observe(cpu, 3, bank, addr, v);
}
void cpu_write16(CpuState *cpu, uint8 bank, uint16 addr, uint16 v) {
    observe(cpu, 4, bank, addr, v);
}

typedef void (*Run)(CpuState *, const uint32 *, unsigned);
struct Sample { Run run; uint32 arg[3]; };
#define ADAPTER(id, ...) static void run##id(CpuState *cpu, const uint32 *a, unsigned optimized) { \
    if (optimized) sr_compact_whole_##id(__VA_ARGS__); else old_##id(__VA_ARGS__); \
}
#include "helpers.inc"

int main(void) {
    static const uint16 edge[] = {0, 1, 0xff, 0x100, 0x7fff, 0x8000, 0xff00, 0xffff};
    unsigned cases = sizeof(samples) / sizeof(samples[0]);
    for (size_t k=0; k<sizeof(memory[0]); ++k)
        memory[0][k] = memory[1][k] = (uint8)(k ^ (k >> 8));
    for (unsigned i=0; i<cases; ++i) {
        for (seed=0; seed<SEEDS; ++seed) {
            CpuState cpu[2];
            memset(cpu, 0, sizeof cpu);
            for (which=0; which<2; ++which) {
                CpuState *c = &cpu[which];
                c->ram = memory[which];
                c->A = edge[(seed >> 3) & 7] ^ (uint16)((seed >> 6)*487u);
                c->X = seed * 93u;
                c->Y = 0xffffu - seed * 197u;
                c->DB = seed * 71u;
                c->PB = 128u + seed;
                c->S = 0x1ffu - seed;
                c->D = seed * 31u;
                c->P = (uint8)(seed * 181u);
                c->m_flag = seed & 1;
                c->x_flag = (seed >> 1) & 1;
                c->_flag_D = (seed >> 2) & 1;
                c->_flag_C = (seed >> 3) & 1;
                c->emulation = (seed >> 5) & 1;
                c->_flag_N = c->_flag_I = (seed ^ (seed >> 2)) & 1;
                c->_flag_Z = c->_flag_V = (seed >> 1) & 1;
                count[which] = 0;
                samples[i].run(c, samples[i].arg, which);
            }
            if (memcmp(cpu, cpu+1, STATE_BYTES) || count[0] != count[1] ||
                memcmp(events[0], events[1], count[0]*sizeof(struct Observation)) ||
                memcmp(memory[0], memory[1], sizeof(memory[0]))) {
                fprintf(stderr, "state, bus or WRAM mismatch at sample %u seed %u\n", i, seed);
                return 1;
            }
        }
    }
    printf("%u samples x %u states\n", cases, SEEDS);
    return 0;
}
