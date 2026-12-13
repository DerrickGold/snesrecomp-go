#include "snesrecomp/game/cpu.h"
extern "C" uint16 sr_test_cpp_bus_read16(CpuState *cpu, uint8 bank, uint16 address) {
    return sr_bus_read16(cpu, bank, address);
}
extern "C" uint8 sr_test_cpp_bus_read8(CpuState *cpu, uint8 bank, uint16 address) {
    return sr_bus_read8(cpu, bank, address);
}
