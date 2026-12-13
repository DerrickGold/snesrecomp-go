#include <stdio.h>
#include <string.h>
#include "snesrecomp/game/generated_support.h"
#include "snesrecomp/game/trace.h"

// The callbacks observe and modify the live CPU. A native replacement must
// visit them in order, including when the data bank points at devices.
static unsigned events[256], n;
static void record(unsigned v) { events[n++] = v; }
#define cpu_trace_block(cpu,pc) record(pc)
#define WatchdogCheck() record(0xffffffffu)
#undef cpu_read16
#undef cpu_write16
uint16 cpu_read16(CpuState *cpu, uint8 bank, uint16 offset) {
    record(bank << 16 | offset);
    record(cpu->P | (uint32)cpu->A << 8);
    cpu->X ^= offset;
    return (uint16)(cpu->A ^ cpu->X ^ 0x5843);
}
void cpu_write16(CpuState *cpu, uint8 bank, uint16 offset, uint16 value) {
    record(bank << 16 | offset);
    record(value);
    cpu->A ^= value;
}
#include "compact_v2.c"
static void execute(CpuState *cpu, uint32 pc) {
#include "calls.inc"
}

int main(void) {
    for (unsigned i = 0; i < 512; ++i) {
        CpuState cpu;
        memset(&cpu, 0, sizeof cpu);
        cpu.A = i * 91;
        cpu.X = i * 37;
        cpu.DB = i;
        cpu.P = i * 19;
        cpu.x_flag = i & 1;
        cpu.m_flag = (i >> 1) & 1;
        cpu._flag_D = (i >> 2) & 1;
        cpu._flag_C = (i >> 3) & 1;
        n = 0;
        execute(&cpu, 0x101234);
        if (n != 17 * 6 + 4 || events[0] != 0x101234 || events[1] != 0xffffffffu) return 2;
        printf("%x %x %x %x %x %x %x", cpu.A, cpu.X, cpu.P, cpu._flag_N, cpu._flag_Z,
               cpu._flag_V, cpu._flag_C);
        for (unsigned j = 0; j < n; ++j) printf(" %x", events[j]);
        puts("");
    }
}
