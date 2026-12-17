/* What a port might put in place of a routine, for the composition test in
 * internal/regen. Each replacement shows every register it is handed, can call
 * back into guest code, and changes state on its way out. */
#include "snesrecomp/game/cpu.h"
#include "snesrecomp/game/generated_support.h"

RecompReturn Nested_M0X0(CpuState *cpu);
bool CheckA(CpuState *cpu);
bool CheckB(CpuState *cpu);
RecompReturn HostA(CpuState *cpu);
RecompReturn HostB(CpuState *cpu);

/* The comparison logs what is written to VRAM, and answers reads of the beam
 * position from that log. */
static void show(CpuState *cpu) {
    const uint16 all[] = {cpu->A, cpu->X, cpu->Y, cpu->S, cpu->D, cpu->DB, cpu->PB, cpu->m_flag, cpu->x_flag, cpu->_flag_N,
                          cpu->_flag_V, cpu->_flag_Z, cpu->_flag_C, cpu->_flag_D, cpu->_flag_I, cpu->host_return_valid};
    for (unsigned i = 0; i < sizeof all / sizeof *all; i++) cpu_write16(cpu, 0, 0x2118, all[i]);
}

/* JSR Nested, from a place in the replaced routine. */
static void nested(CpuState *cpu) {
    const uint16 top = cpu->S;
    cpu_write8(cpu, 0, cpu->S--, 0x81);
    cpu_write8(cpu, 0, cpu->S--, 0x45);
    cpu->host_return_valid = 1;
    CpuReturnScope scope;
    cpu_return_scope_begin(&scope, cpu, (uint32)cpu->PB << 16 | 0x8146u, top, 2);
    const uint8 m = cpu->m_flag, x = cpu->x_flag;
    if (Nested_M0X0(cpu) == RECOMP_RETURN_OWNED_UNWIND) (void)cpu_finish_owned_unwind(&scope, cpu);
    cpu_return_scope_end(&scope);
    cpu->S = top;
    cpu->m_flag = m;
    cpu->x_flag = x;
}

static RecompReturn replace(CpuState *cpu, uint8 *counter) {
    show(cpu);
    ++*counter;
    const uint8 pick = cpu_read8(cpu, 0, 0x4212);
    if ((pick & 1u) && !cpu->m_flag && !cpu->x_flag) nested(cpu);
    if (pick & 0x02u) cpu->A ^= 0x1234u;
    if (pick & 0x04u) cpu->X = (uint16)(cpu->X + 3u) & (cpu->x_flag ? 0xffu : 0xffffu);
    if (pick & 0x08u) cpu->_flag_C ^= 1u;
    if (pick & 0x10u) cpu->_flag_N ^= 1u;
    if ((pick & 0xe0u) == 0x20u) cpu->DB = 0xc1; /* where no work RAM is */
    if ((pick & 0xe0u) == 0x40u) cpu->D = 0x2100;
    show(cpu);
    cpu->S += 2; /* RTS */
    return RECOMP_RETURN_NORMAL;
}

bool CheckA(CpuState *cpu) { return (cpu->ram[0x1f0] & 3u) == 0; }
bool CheckB(CpuState *cpu) { return cpu->ram[0x1f1] & 1u; }
RecompReturn HostA(CpuState *cpu) { return replace(cpu, &cpu->ram[0x1f0]); }
RecompReturn HostB(CpuState *cpu) { return replace(cpu, &cpu->ram[0x1f1]); }
