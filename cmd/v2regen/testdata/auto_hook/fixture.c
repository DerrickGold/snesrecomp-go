#include "snesrecomp/game/script.h"
#include "snesrecomp/game/runtime.h"
#include <stdio.h>
#include <stdlib.h>

#if !SR_SCRIPT_FAST
#error Expected fast script execution
#endif

void RtlApuLock(void) {}
void RtlApuUnlock(void) {}
RecompReturn Caller_M0X0(CpuState *);
enum { decline, direct, chain_decline, chain_accept };
static unsigned mode, admitted, predicates, calls, second_predicates, second_calls;

static void verify(int condition, int line) {
    if (!condition) {
        fprintf(stderr, "Automatic script hook failed at fixture.c:%d, admitted=%u\n", line, admitted);
        abort();
    }
}
#define check(condition) verify((condition), __LINE__)

bool Ready(CpuState *cpu, RecompCompiledEntry e) {
    check(e.entry_pc24 == 0x8810 && cpu->S == 0x1fd && cpu->X == 0x8580);
    check(cpu->ram[0x1fe] == 5 && cpu->ram[0x1ff] == 0x80);
    ++predicates;
    if (!admitted) cpu->ram[0x35] += 6;
    return admitted;
}

/* Deliberately unlike the guest INC. If a compiler treats the ordinary
 * source qualifier as permission to bypass the hook, this test must fail.
 * The live tail reaches the second handler before the next indexed call. */
RecompReturn Increment(CpuState *cpu, RecompCompiledEntry e) {
    ++calls;
    cpu->ram[0x38] = 9;
    cpu->X = 0x8584;
    check(cpu_hle_tailcall_request(mode == direct ? 0x8820 : 0x8830, e.entry_pc24));
    return RECOMP_RETURN_TAILCALL;
}

/* This entry is only reached via the public dispatcher. It must inherit
 * the live registers, side effects and original short return bytes. */
bool SecondReady(CpuState *cpu, RecompCompiledEntry e) {
    check(e.entry_pc24 == 0x8830 && cpu->S == 0x1fd && cpu->X == 0x8584);
    check(cpu->ram[0x38] == 9 && cpu->ram[0x1fe] == 5 && cpu->ram[0x1ff] == 0x80);
    ++second_predicates;
    return mode == chain_accept;
}
RecompReturn Continue(CpuState *cpu, RecompCompiledEntry e) {
    ++second_calls;
    cpu->ram[0x38] += 2;
    check(cpu_hle_tailcall_request(0x8820, e.entry_pc24));
    return RECOMP_RETURN_TAILCALL;
}

#if defined(SNESRECOMP_SCRIPT_OWNER_EXTERNAL) && SNESRECOMP_SCRIPT_OWNER_EXTERNAL
#include "script_calls.h"
#endif

int main(void) {
    /* No ROM or external script dispatcher. Both indexed callers must use
     * the generated plan, including when the C predicate declines. */
    static _Alignas(4) uint8 bytes[0x20000];
    for (unsigned i = 0; i < 4; ++i) {
        CpuState cpu = {0};
        mode = i;
        admitted = mode != decline;
        predicates = calls = second_predicates = second_calls = 0;
        bytes[0x35] = bytes[0x36] = bytes[0x38] = bytes[0x39] = 0;
        cpu.ram = bytes;
        cpu.S = 0x1ff;
        cpu.host_return_valid = 1;
        check(Caller_M0X0(&cpu) == RECOMP_RETURN_NORMAL);
        check(predicates == 1 && calls == admitted && cpu.S == 0x201);
        check(second_predicates == (mode >= chain_decline) && second_calls == (mode == chain_accept));
        check(bytes[0x35] == 7 * !admitted && bytes[0x36] == 1 + (mode == direct || mode == chain_accept));
        check(bytes[0x38] == 9 * admitted + 2 * second_calls);
        check(bytes[0x39] == (mode == chain_decline));
        check(bytes[0x1fe] == 11 && bytes[0x1ff] == 0x80);
    }
}
