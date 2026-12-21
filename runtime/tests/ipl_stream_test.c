#include "snesrecomp/apu_packets.h"
#include "snesrecomp/game/apu_sync.h"
#include "snesrecomp/game/cpu.h"
#include "snesrecomp/game/runtime.h"
#include "snesrecomp/game/generated_support.h"
#include "snesrecomp/game/trace.h"
#include "snesrecomp/platform_hooks.h"
#include "runner_internal.h"
#include "snesrecomp/game/bootstrap.h"
#include "runner_state_internal.h"
#include "snes/apu.h"
#include "snes/cart.h"
#include "snes/cart_map.h"
#include "snes/snes.h"

#include <stdio.h>
#include <stdlib.h>
#include <string.h>

void RtlApuLock(void) {}
void RtlApuUnlock(void) {}
const DispatchEntry g_dispatch_table[] = {{0}};
const unsigned g_dispatch_table_count = 0;
bool g_sr_ppu_headless;

enum { PollPC = 0x918230, Port = 0x2140, Ptr = 0x1a, Ret = 0x822e };
static uint8 code_bank = PollPC >> 16;
static Apu apu, expected_apu;
static Dsp dsp;
static Cart cart;
static Snes machine;
static uint8 rom[0x40000], expected_ram[kSnesWramSize];
static SrApuPacketReply reply, prefix;
static unsigned offers, callbacks, deliveries, expected_count;
static bool accept;
static const uint32 byte_trace[] = { PollPC + 5, PollPC + 6, PollPC - 16, PollPC - 1 };
static unsigned checkpoint_blocks;
static bool batch;

#define CHECK(condition) do { if (!(condition)) { \
    fprintf(stderr, "IPL stream, line %d: %s\n", __LINE__, #condition); exit(1); \
} } while (0)

#if SNESRECOMP_ROM_PAGING
static bool cache_hit;
static unsigned peeks, reads;
uint8_t sr_platform_rom_read8(uint32_t offset) {
    ++reads;
    CHECK(offset < sizeof rom);
    return rom[offset];
}
bool sr_platform_rom_peek(uint32_t offset, void *dest, size_t size) {
    ++peeks;
    CHECK(offset < sizeof rom && size <= sizeof rom - offset);
    if (!cache_hit) return false;
    memcpy(dest, rom + offset, size);
    return true;
}
void sr_platform_rom_copy(uint32_t offset, void *dest, size_t size) {
    CHECK(offset < sizeof rom && size <= sizeof rom - offset);
    reads += (unsigned)size;
    memcpy(dest, rom + offset, size);
}
bool sr_platform_rom_patch(uint32_t offset, const void *src, size_t size) {
    (void)offset; (void)src; (void)size;
    CHECK(0);
    return false;
}
#endif

static void run(uint32_t cycles) { (void)cycles; }

/* Use the real bus and timing services in both executions. Supply only the
 * remote processor's observations, captured from the scalar execution. */
static void deliver(uint8_t port, uint8_t value, uint64_t target) {
    CHECK(deliveries < SR_APU_PACKET_WORDS * 2 && port == 1u - (deliveries & 1u));
    CHECK(value == (port ? cpu_read_b(&g_cpu) : cpu_read_a8(&g_cpu)));
    reply.packets[deliveries++ / 2u].target[port] = target;
}

static void transfer(const SrApuPacketRequest *request, SrApuPacketReply *out) {
    ++offers;
#if SNESRECOMP_ROM_PAGING
    if (checkpoint_blocks) CHECK(peeks && !reads);
#endif
    const bool first = prefix.count && offers == 1;
    CHECK(request->format == SR_APU_PACKET_IPL_BYTE);
    CHECK(request->count == (first ? SR_APU_PACKET_WORDS : expected_count));
    CHECK(request->token == cpu_read_a8(&g_cpu) && request->words[0] == cpu_read_b(&g_cpu));
    for (unsigned i = 1; i < request->count; ++i) {
        unsigned dp = g_cpu.D + Ptr;
        unsigned addr = cpu_read16_dp(&g_cpu, dp) + g_cpu.Y + i - 1u;
        CHECK(request->words[i] == cpu_read8(&g_cpu, g_ram[dp + 2], (uint16)addr));
    }
#if SNESRECOMP_ROM_PAGING
    reads = 0; /* Exclude this mock's payload validation from the next offer. */
#endif
    *out = first ? prefix : reply;
}

/* poll() preloads the remote reply at the scalar read boundary. */
static void live_reply(Apu *a, uint8_t mask) {
    CHECK(a == &apu && mask == 1u);
}

static const SrApuBackend backend = {
    .run = run, .port_deliver = deliver, .read_ports = live_reply, .transfer_packets = transfer
};

static void poll(uint8 value) {
    cpu_trace_block(&g_cpu, PollPC);
    apu.outPorts[0] = value;
    uint8 read = cpu_read8(&g_cpu, g_cpu.DB, Port);
    uint8 token = g_cpu.x_flag ? (uint8)g_cpu.X : cpu_read_a8(&g_cpu);
    g_cpu._flag_C = token >= read;
    g_cpu._flag_N = (uint8)(token - read) >> 7;
    g_cpu._flag_Z = token == read;
}

static void setup_unpolled(uint8 token, uint16 base, uint16 index, uint16 remaining, uint8 mapper) {
    memset(&apu, 0, sizeof apu);
    memset(&machine, 0, sizeof machine);
    memset(&g_cpu, 0, sizeof g_cpu);
    memset(g_ram, 0xa5, sizeof g_ram);
    g_snes = &machine;
    machine.apu = &apu;
    machine.cart = &cart;
    machine.ram = g_ram;
    apu.dsp = &dsp;
    cart.type = mapper;
    cart.romSize = sizeof rom;
    g_rom = rom;
    g_sr_apu_backend = &backend;
    g_sr_apu_packet_wait = NULL;
    g_sr_runner_event_mask = SR_EVENT_MASK_ERROR; /* an error sink is harmless */
    snes_frame_counter = 0;
    g_main_cpu_cycles_estimate = g_apu_pace_cycles_estimate = g_apu_last_sync_cycles = 0;
    g_cpu.ram = g_ram;
    g_cpu.A = 0xb700u | token;
    g_cpu.X = remaining;
    g_cpu.Y = index;
    g_cpu.S = 0x1efu;
    g_cpu.D = 0x0200u;
    g_cpu.DB = 0x83;
    g_cpu.PB = code_bank;
    g_cpu.host_return_valid = 1;
    g_cpu.P = CPU_P_M | CPU_P_I | CPU_P_Z | CPU_P_D | CPU_P_C;
    cpu_p_to_mirrors(&g_cpu);
    g_cpu._flag_V = 1; /* packed P can be stale on entry */
    cpu_write16(&g_cpu, 0, g_cpu.S - 1u, Ret);
    cpu_write16(&g_cpu, 0, g_cpu.D + Ptr, base);
    g_ram[g_cpu.D + Ptr + 2] = 0x82;
    callbacks = offers = deliveries = 0;
}

static void setup(uint8 token, uint16 base, uint16 index, uint16 remaining, uint8 mapper) {
    setup_unpolled(token, base, index, remaining, mapper);
    poll((uint8)(token + 1u)); /* the failed compare was already charged */
    CHECK(!g_cpu._flag_Z);
}

static void xba(void) {
    g_cpu.A = (uint16)((g_cpu.A >> 8) | (g_cpu.A << 8));
    g_cpu._flag_Z = !cpu_read_a8(&g_cpu);
    g_cpu._flag_N = cpu_read_a8(&g_cpu) >> 7;
}

/* Scalar reference at the taken edge. LDA updates packed N/Z. INY,
 * optional CPY, XBA and subsequent failed compares update mirrors only.
 * Here zero denotes a reader with no CPY. CPY #0 is a separate refusal. */
static void step(uint16 limit) {
    uint8 token = cpu_read_a8(&g_cpu);
    poll((uint8)(token - 1u));
    poll(token);
    if (checkpoint_blocks) cpu_trace_block(&g_cpu, byte_trace[0]);
    cpu_write_a8(&g_cpu, (uint8)(token + 1u));
    g_cpu._flag_N = cpu_read_a8(&g_cpu) >> 7;
    g_cpu._flag_Z = !cpu_read_a8(&g_cpu);
    if (checkpoint_blocks) cpu_trace_block(&g_cpu, byte_trace[1]);
    g_cpu.m_flag = 0;
    cpu_mirrors_to_p(&g_cpu);
    cpu_write16(&g_cpu, g_cpu.DB, Port, g_cpu.A);
    g_cpu.m_flag = 1;
    cpu_mirrors_to_p(&g_cpu);
    --g_cpu.X;
    if (checkpoint_blocks) cpu_trace_block(&g_cpu, byte_trace[2]);
    xba();
    if (!checkpoint_blocks) {
        cpu_write8(&g_cpu, 0, g_cpu.S--, Ret >> 8);
        cpu_write8(&g_cpu, 0, g_cpu.S--, Ret & 255u);
    }
    unsigned dp = g_cpu.D + Ptr;
    uint16 addr = cpu_read16_dp(&g_cpu, dp) + g_cpu.Y;
    uint8 payload = cpu_read8(&g_cpu, g_ram[dp + 2], addr);
    cpu_write_a8(&g_cpu, payload);
    g_cpu.P = (uint8)((g_cpu.P & ~(CPU_P_Z | CPU_P_N)) |
                      (payload & CPU_P_N) | (!payload ? CPU_P_Z : 0));
    ++g_cpu.Y;
    if (limit) {
        CHECK(g_cpu.Y < limit); /* CPY equality takes the scalar rollover arm. */
        g_cpu._flag_C = g_cpu.Y >= limit;
        g_cpu._flag_Z = g_cpu.Y == limit;
        g_cpu._flag_N = (uint16)(g_cpu.Y - limit) >> 15;
    }
    CHECK(g_cpu.X && g_cpu.Y);
    if (!checkpoint_blocks) {
        CHECK(cpu_read16_dp(&g_cpu, g_cpu.S + 1u) == Ret);
        g_cpu.S += 2;
    } else if (checkpoint_blocks == 4) {
        cpu_trace_block(&g_cpu, byte_trace[3]);
    }
    xba();
    if (!checkpoint_blocks) cpu_trace_block(&g_cpu, PollPC);
}

static void setup_compare(uint8 token, uint16 base, uint16 index, uint16 remaining, uint8 mapper) {
    if (!checkpoint_blocks) {
        setup(token, base, index, remaining, mapper);
        return;
    }
    setup_unpolled(token, base, index, remaining, mapper);
    /* In-game transfer. IRQ is armed but masked and no reader JSR is needed. */
    snes_frame_counter = 1400;
    machine.hIrqEnabled = machine.vIrqEnabled = true;
    g_cpu.host_return_valid = 0;
    memset(g_sr_block_ring, 0, sizeof g_sr_block_ring);
    memset(g_sr_block_aux, 0, sizeof g_sr_block_aux);
    memset(g_sr_block_stack, 0, sizeof g_sr_block_stack);
    g_sr_block_index = 0;
#if SNESRECOMP_ROM_PAGING
    g_rom = NULL;
    cache_hit = true;
    peeks = reads = 0;
#endif
}

static void compare_stream(uint8 token, uint16 base, uint16 index, uint16 remaining,
                           unsigned offered, unsigned done, unsigned tail, uint8 mapper,
                           uint16 limit) {
    CHECK(done <= offered && (!limit || index + offered < limit));
    setup_compare(token, base, index, remaining, mapper);
    memset(&reply, 0, sizeof reply);
    memset(&prefix, 0, sizeof prefix);
    uint64_t start = apu.cycleClock;
    for (unsigned i = 0; i < done; ++i) {
        if (i == SR_APU_PACKET_WORDS) {
            CHECK(checkpoint_blocks && deliveries == 2u * i);
            prefix = reply;
            prefix.count = i;
            prefix.last_reply = apu.outPorts[0];
            prefix.phase = (uint64_t)(machine.apuCatchupCycles * SR_APU_PACKET_PHASE_UNIT);
            prefix.elapsed_cycles = (uint32)(apu.cycleClock - start);
            start = apu.cycleClock;
            deliveries = 0;
            memset(&reply, 0, sizeof reply);
        }
        step(limit);
        SrApuPacketTiming *t = &reply.packets[i - prefix.count];
        t->polls = 2;
        t->data_cycle = t->token_cycle = (uint32)(apu.cycleClock - start);
    }
    for (unsigned i = 0; i < tail; ++i) poll((uint8)(token + done + 1u + i));
    reply.tail_polls = tail;
    reply.count = done - prefix.count;
    reply.last_reply = apu.outPorts[0];
    reply.phase = (uint64_t)(machine.apuCatchupCycles * SR_APU_PACKET_PHASE_UNIT);
    reply.elapsed_cycles = (uint32)(apu.cycleClock - start);
    CHECK(deliveries == 2u * reply.count);
    const uint64_t cycles = g_main_cpu_cycles_estimate, pace = g_apu_pace_cycles_estimate;
    const double fraction = machine.apuCatchupCycles;
    CpuState scalar;
    memcpy(&scalar, &g_cpu, sizeof scalar);
    memcpy(&expected_apu, &apu, sizeof apu);
    memcpy(expected_ram, g_ram, sizeof g_ram);

    /* The scalar checkpoint records the next CMP on return. Check the
     * entire ring including index, M/X flags, X and stack for each block. */
#if SNESRECOMP_BLOCK_TRACE_MODE == SNESRECOMP_BLOCK_TRACE_FULL
    cpu_trace_block(&g_cpu, PollPC);
    const unsigned trace_size = g_sr_block_index;
    uint32 pcs[kRuntimeBlockTraceRingCapacity], aux[kRuntimeBlockTraceRingCapacity];
    uint16 stacks[kRuntimeBlockTraceRingCapacity];
    memcpy(pcs, g_sr_block_ring, sizeof pcs);
    memcpy(aux, g_sr_block_aux, sizeof aux);
    memcpy(stacks, g_sr_block_stack, sizeof stacks);
#endif
    setup_compare(token, base, index, remaining, mapper);
    expected_count = offered - prefix.count;
    if (checkpoint_blocks) {
        batch = true;
        cpu_trace_block(&g_cpu, PollPC);
        batch = false;
#if SNESRECOMP_BLOCK_TRACE_MODE == SNESRECOMP_BLOCK_TRACE_FULL
        CHECK(callbacks == 1 && g_sr_block_index == trace_size);
        CHECK(!memcmp(pcs, g_sr_block_ring, sizeof pcs));
        CHECK(!memcmp(aux, g_sr_block_aux, sizeof aux));
        CHECK(!memcmp(stacks, g_sr_block_stack, sizeof stacks));
#endif
    } else if (limit)
        cpu_offer_ipl_stream_limit(&g_cpu, PollPC, Port, Ptr, Ret, limit);
    else
        cpu_offer_ipl_stream(&g_cpu, PollPC, Port, Ptr, Ret);
    CHECK(offers == 1u + (prefix.count != 0) && !deliveries);
    if (limit && done && !tail)
        CHECK(!g_cpu._flag_C && (g_cpu.P & CPU_P_C)); /* CPY vs earlier CMP */
    CHECK(!memcmp(&scalar, &g_cpu, sizeof scalar));
    CHECK(!memcmp(expected_ram, g_ram, sizeof g_ram));
#if SNESRECOMP_BLOCK_TRACE_MODE == SNESRECOMP_BLOCK_TRACE_LATEST
    CHECK(g_sr_current_guest_block == PollPC);
#endif
    CHECK(g_main_cpu_cycles_estimate == cycles && g_apu_pace_cycles_estimate == pace);
    CHECK(g_apu_last_sync_cycles == pace && machine.apuCatchupCycles == fraction);
    CHECK(!memcmp(&expected_apu, &apu, sizeof apu));
}

static void compare(uint8 token, uint16 base, uint16 index, uint16 remaining,
                    unsigned offered, unsigned done, unsigned tail, uint8 mapper) {
    compare_stream(token, base, index, remaining, offered, done, tail, mapper, 0);
}

static void limit_decline(uint16 index, uint16 limit) {
    setup(0xff, 0x8000, index, 12, SR_CART_MAPPING_LOROM);
    CpuState initial;
    memcpy(&initial, &g_cpu, sizeof initial);
    memcpy(&expected_apu, &apu, sizeof apu);
    memcpy(expected_ram, g_ram, sizeof g_ram);
    uint64_t cycles = g_main_cpu_cycles_estimate;
    cpu_offer_ipl_stream_limit(&g_cpu, PollPC, Port, Ptr, Ret, limit);
    CHECK(!offers && !callbacks && !deliveries);
    CHECK(!memcmp(&initial, &g_cpu, sizeof initial));
    CHECK(!memcmp(&expected_apu, &apu, sizeof apu));
    CHECK(!memcmp(expected_ram, g_ram, sizeof g_ram));
    CHECK(g_main_cpu_cycles_estimate == cycles);
}

static void compare_limits(void) {
    /* The refill before a CPY hit must remain scalar. Exercise both
     * endpoints of the interval where an offer of two bytes is legal. */
    limit_decline(0, 0);
    limit_decline(1, 0);
    limit_decline(0x42, 0x41);
    limit_decline(0x42, 0x42);
    limit_decline(0x42, 0x43);
    limit_decline(0x42, 0x44);
    compare_stream(0x7f, 0x8000, 0, 12, 2, 2, 0, SR_CART_MAPPING_LOROM, 3);
    compare_stream(0xfe, 0x8000, 0x7ffd, 12, 2, 2, 0, SR_CART_MAPPING_LOROM, 0x8000);
    compare_stream(0x71, 0, 0xfffc, 12, 2, 2, 0, SR_CART_MAPPING_HIROM, 0xffff);
    /* The count and the source bank can each give a tighter bound. */
    compare_stream(0xff, 0x8000, 0x11, 3, 2, 2, 0, SR_CART_MAPPING_LOROM, 0x1234);
    compare_stream(0x41, 0x8000, 0x7ffe, 12, 2, 2, 0, SR_CART_MAPPING_LOROM, 0x9001);
    /* A short reply may leave CPY carry clear or replace it with a
     * trailing CMP against zero. No progress must retain the entry flags. */
    compare_stream(0xfd, 0x8000, 0x100, 40, 5, 2, 1, SR_CART_MAPPING_LOROM, 0x106);
    for (unsigned n = 0; n <= 5; ++n) {
        compare_stream(0xff, 0x8000, 0x100, 40, 5, n, 0, SR_CART_MAPPING_LOROM, 0x106);
        if (n < 5)
            compare_stream(0x27, 0, 0x8123, 40, 5, n, 3, SR_CART_MAPPING_HIROM, 0x8129);
    }
}

static bool custom(CpuState *cpu, uint32 pc, uint16 address, uint8 width) {
    CHECK(cpu == &g_cpu && pc == PollPC && address == Port && width == 1);
    ++callbacks;
    cpu->A ^= 0x4000u; /* even a decline must preserve the adapter's changes */
    return accept;
}

/* A distinct word protocol. CPX uses X8, STA sends A16 via 2/1 and STX
 * commits the new token on 0. No ROM addresses or actual samples are needed. */
enum { Counter = 0x34 };
static const uint32 word_trace[] = {PollPC + 5, PollPC - 8, PollPC - 6};
static unsigned equal_polls;
static uint8 word_token;

static void word_deliver(uint8_t port, uint8_t value, uint64_t target) {
    CHECK(deliveries < 3u * SR_APU_PACKET_WORDS && port == 2u - deliveries % 3u);
    /* INX executes before both bytes of STA and before STX. */
    CHECK(g_cpu.X == (uint8)(word_token + deliveries / 3u + 1u));
    CHECK(g_cpu._flag_C && g_cpu._flag_N == (g_cpu.X >> 7) && g_cpu._flag_Z == !g_cpu.X);
    CHECK(value == (port == 2 ? cpu_read_b(&g_cpu) :
                    port == 1 ? cpu_read_a8(&g_cpu) : (uint8)g_cpu.X));
    reply.packets[deliveries++ / 3u].target[port] = target;
}

static uint16 refill(unsigned y) {
    const uint16 dp = g_cpu.D + Ptr;
    const uint32 at = (cpu_read16_dp(&g_cpu, dp) | ((uint32)g_ram[dp + 2] << 16)) + y;
    return cpu_read16(&g_cpu, (uint8)(at >> 16), (uint16)at);
}

static void word_transfer(const SrApuPacketRequest *request, SrApuPacketReply *out) {
    ++offers;
    CHECK(request->format == SR_APU_PACKET_WORD && request->count == expected_count);
#if SNESRECOMP_ROM_PAGING
    CHECK(reads == 0); /* no physical read before the service accepts */
#endif
    CHECK(request->token == g_cpu.X && request->words[0] == g_cpu.A);
    for (unsigned i = 1; i < request->count; ++i)
        CHECK(request->words[i] == refill(g_cpu.Y + 2u * (i - 1u)));
#if SNESRECOMP_ROM_PAGING
    reads = 0; /* exclude the test oracle's own refill reads */
#endif
    *out = reply;
}

static const SrApuBackend word_backend = {
    .run = run, .port_deliver = word_deliver, .read_ports = live_reply,
    .transfer_packets = word_transfer
};

static void setup_word_unpolled(uint8 token, uint32 source, uint8 index, uint16 remaining, uint8 mapper) {
    setup_unpolled(token, (uint16)source, index, remaining, mapper);
#if SNESRECOMP_ROM_PAGING
    g_rom = NULL;
    cache_hit = true;
    peeks = reads = 0;
    memset(g_sr_block_ring, 0, sizeof g_sr_block_ring);
    g_sr_block_index = kRuntimeBlockTraceRingCapacity - 3u;
#endif
    g_sr_apu_backend = &word_backend;
    g_cpu.P = CPU_P_X | CPU_P_D | CPU_P_Z;
    cpu_p_to_mirrors(&g_cpu);
    g_cpu._flag_V = 1;
    word_token = token;
    g_cpu.X = token;
    g_cpu.A = 0x39b7;
    snes_frame_counter = 7;
    g_ram[g_cpu.D + Ptr + 2] = (uint8)(source >> 16);
    cpu_write16(&g_cpu, 0, g_cpu.D + Counter, remaining);
    for (unsigned i = 0; i < 256; ++i) g_ram[0x10000u + i] = (uint8)(i * 97u + 11u);
    g_ram[0x1007c] = g_ram[0x1007d] = 0;
    g_ram[0x1007f] = 0x80;
    equal_polls = 0;
}

static void setup_word(uint8 token, uint32 source, uint8 index, uint16 remaining, uint8 mapper) {
    setup_word_unpolled(token, source, index, remaining, mapper);
    poll((uint8)(token + 1u)); /* CPX, with A16 and X8 already live */
    CHECK(!g_cpu._flag_Z && g_cpu._flag_N && g_cpu._flag_C == (token == 0xffu));
}

static bool word_offer(void) {
    return cpu_offer_apu_word_stream(&g_cpu, PollPC, Port, Ptr, Counter,
                                     sizeof word_trace / sizeof *word_trace, word_trace);
}

/* Scalar success edge between the two CPX sites. Only LDA updates
 * the cached P bits, even when the final INY leaves different mirrors. */
static void word_step(SrApuPacketTiming *t, uint64_t start) {
    CHECK(g_cpu._flag_Z && g_cpu._flag_C && !g_cpu._flag_N);
    cpu_trace_block(&g_cpu, word_trace[0]);
    g_cpu.X = (uint8)(g_cpu.X + 1u);
    g_cpu._flag_N = g_cpu.X >> 7;
    g_cpu._flag_Z = !g_cpu.X;
    cpu_write16(&g_cpu, g_cpu.DB, Port + 1, g_cpu.A);
    t->data_cycle = (uint32)(apu.cycleClock - start);
    cpu_write8(&g_cpu, g_cpu.DB, Port, (uint8)g_cpu.X);
    t->token_cycle = (uint32)(apu.cycleClock - start);
    const uint16 left = cpu_read16(&g_cpu, 0, g_cpu.D + Counter) - 1u;
    cpu_write16(&g_cpu, 0, g_cpu.D + Counter, left);
    g_cpu._flag_N = left >> 15;
    g_cpu._flag_Z = !left;
    CHECK(!g_cpu._flag_Z); /* terminal iteration remains scalar */
    cpu_trace_block(&g_cpu, word_trace[1]);
    g_cpu.A = refill(g_cpu.Y);
    g_cpu._flag_N = g_cpu.A >> 15;
    g_cpu._flag_Z = !g_cpu.A;
    g_cpu.P = (uint8)((g_cpu.P & ~(CPU_P_N | CPU_P_Z)) |
                      (g_cpu._flag_N ? CPU_P_N : 0) | (g_cpu._flag_Z ? CPU_P_Z : 0));
    cpu_trace_block(&g_cpu, word_trace[2]);
    for (unsigned i = 0; i < 2; ++i) {
        g_cpu.Y = (uint8)(g_cpu.Y + 1u);
        g_cpu._flag_N = g_cpu.Y >> 7;
        g_cpu._flag_Z = !g_cpu.Y;
    }
    CHECK(!g_cpu._flag_Z); /* no pointer carry */
}

static void compare_word(uint8 token, uint32 source, uint8 index, uint16 remaining,
                         unsigned offered, unsigned done, unsigned tail, uint8 mapper) {
    CHECK(done <= offered && offered < remaining && index + 2u * offered <= 255u);
    setup_word(token, source, index, remaining, mapper);
    memset(&reply, 0, sizeof reply);
    const uint64_t start = apu.cycleClock;
    for (unsigned i = 0; i < done; ++i) {
        SrApuPacketTiming *t = &reply.packets[i];
        t->polls = 1u + i % 3u;
        for (unsigned j = 1; j < t->polls; ++j) poll((uint8)(g_cpu.X - j));
        poll((uint8)g_cpu.X);
        word_step(t, start);
    }
    for (unsigned i = 0; i < tail; ++i) poll((uint8)(g_cpu.X + 1u + i));
    CHECK(deliveries == 3u * done);
    reply.count = done;
    reply.tail_polls = tail;
    reply.last_reply = apu.outPorts[0];
    reply.elapsed_cycles = (uint32)(apu.cycleClock - start);
    reply.phase = (uint64_t)(machine.apuCatchupCycles * SR_APU_PACKET_PHASE_UNIT);
#if SNESRECOMP_BLOCK_TRACE_MODE == SNESRECOMP_BLOCK_TRACE_LATEST
    const uint32 block = g_sr_current_guest_block;
#else
    const unsigned end = g_sr_block_index;
    uint32 trace[kRuntimeBlockTraceRingCapacity];
    memcpy(trace, g_sr_block_ring, sizeof trace);
#endif
    const uint64_t cycles = g_main_cpu_cycles_estimate, pace = g_apu_pace_cycles_estimate;
    const double fraction = machine.apuCatchupCycles;
    CpuState scalar;
    memcpy(&scalar, &g_cpu, sizeof scalar);
    memcpy(&expected_apu, &apu, sizeof apu);
    memcpy(expected_ram, g_ram, sizeof g_ram);

    setup_word(token, source, index, remaining, mapper);
    expected_count = offered;
    CHECK(!word_offer());
    CHECK(offers == 1 && !deliveries && !callbacks);
#if SNESRECOMP_ROM_PAGING
    CHECK(reads == (peeks && done ? 2u : 0u));
#endif
    CHECK(!memcmp(&scalar, &g_cpu, sizeof scalar));
    CHECK(!memcmp(expected_ram, g_ram, sizeof g_ram));
#if SNESRECOMP_BLOCK_TRACE_MODE == SNESRECOMP_BLOCK_TRACE_LATEST
    CHECK(g_sr_current_guest_block == block);
#else
    CHECK(g_sr_block_index == end && !memcmp(trace, g_sr_block_ring, sizeof trace));
#endif
    CHECK(g_main_cpu_cycles_estimate == cycles && g_apu_pace_cycles_estimate == pace);
    CHECK(g_apu_last_sync_cycles == pace && machine.apuCatchupCycles == fraction);
    CHECK(!memcmp(&expected_apu, &apu, sizeof apu));
}

static unsigned equal_reply(Apu *a, unsigned port, unsigned width, uint16_t token,
                            uint32_t long_polls) {
    (void)long_polls;
    CHECK(a == &apu && port == 0 && width == 1 && token == g_cpu.X);
    ++equal_polls;
    a->outPorts[0] = (uint8)token;
    return 1;
}

static unsigned miss_reply(Apu *a, unsigned port, unsigned width, uint16_t token,
                           uint32_t long_polls) {
    (void)long_polls;
    CHECK(a == &apu && port == 0 && width == 1 && token == g_cpu.X);
    ++equal_polls;
    a->outPorts[0] = (uint8)(token + 1u);
    return 32;
}

/* Mirror the generated short-circuit BNE. An immediate CPX match skips
 * the offer. At the count boundary the old poll service can match once
 * or run out of polls and leave the next compare to the original loop. */
static void word_compare_edges(void) {
    const unsigned misses[] = {0, 1, 33};
    for (unsigned i = 0; i < sizeof misses / sizeof *misses; ++i) {
        const unsigned failed = misses[i];
        const uint8 token = failed ? 0x7fu : 0xffu;
        const uint16 remaining = failed ? 2u : 5u;
        setup_word_unpolled(token, 0x7f0000, 124, remaining, SR_CART_MAPPING_HIROM);
        SrApuBackend fallback = word_backend;
        fallback.poll_ports = failed == 33 ? miss_reply : equal_reply;
        g_sr_apu_backend = &fallback;
        if (!failed) g_sr_apu_packet_wait = custom;
        const uint8 p = g_cpu.P;
        poll((uint8)(token + (failed != 0)));
        const uint64_t cycle_cost = g_main_cpu_cycles_estimate;
        const uint64_t pace_cost = g_apu_pace_cycles_estimate;
        CHECK(cycle_cost && pace_cost);
        if (!g_cpu._flag_Z && !word_offer()) {
            CHECK(failed == 33 && !g_cpu._flag_C && g_cpu._flag_N && !g_cpu._flag_Z);
            CHECK(g_cpu.P == p && g_cpu.X == token && !deliveries);
            poll(token);
        }
        CHECK(!offers && !callbacks && equal_polls == (unsigned)(failed != 0));
        CHECK(g_cpu.P == p && g_cpu.X == token && !deliveries);
        word_step(&reply.packets[0], 0);
        CHECK(deliveries == 3 && g_cpu.X == (uint8)(token + 1u) && g_cpu.Y == 126);
        CHECK(g_cpu.A == 0 && g_cpu.P == p && g_cpu._flag_C && !g_cpu._flag_N && !g_cpu._flag_Z);
        CHECK(cpu_read16_dp(&g_cpu, g_cpu.D + Counter) == remaining - 1u);
        CHECK(g_main_cpu_cycles_estimate == cycle_cost * (failed + 3u));
        CHECK(g_apu_pace_cycles_estimate == pace_cost * (failed + 3u));
        CHECK(g_apu_last_sync_cycles == g_apu_pace_cycles_estimate);
    }
}

static void word_decline(uint8 counter, unsigned count, const uint32 *trace) {
    CpuState before;
    memcpy(&before, &g_cpu, sizeof before);
    memcpy(&expected_apu, &apu, sizeof apu);
    memcpy(expected_ram, g_ram, sizeof g_ram);
    const uint64_t cycles = g_main_cpu_cycles_estimate, pace = g_apu_pace_cycles_estimate;
    CHECK(!cpu_offer_apu_word_stream(&g_cpu, PollPC, Port, Ptr, counter, count, trace));
    CHECK(!offers && !callbacks && !deliveries && !equal_polls);
    CHECK(!memcmp(&before, &g_cpu, sizeof before));
    CHECK(!memcmp(&expected_apu, &apu, sizeof apu));
    CHECK(!memcmp(expected_ram, g_ram, sizeof g_ram));
    CHECK(g_main_cpu_cycles_estimate == cycles && g_apu_pace_cycles_estimate == pace);
}

static void word_guards(void) {
#if SNESRECOMP_ROM_PAGING
    setup_word(0xfe, 0xc00200, 0, 5, SR_CART_MAPPING_HIROM);
    cache_hit = false;
    word_decline(Counter, 3, word_trace);
    CHECK(peeks == 1 && reads == 0);
#endif
    SrApuBackend fallback = word_backend;
    fallback.poll_ports = equal_reply;
    for (unsigned i = 0; i < 2; ++i) {
        setup_word(0xfe, 0x7f0000, 2, 5, SR_CART_MAPPING_HIROM);
        g_sr_apu_backend = &fallback;
        g_sr_apu_packet_wait = custom;
        accept = i != 0;
        uint16 before = g_cpu.A;
        CHECK(word_offer() == !accept);
        CHECK(callbacks == 1 && !offers && equal_polls == (unsigned)!accept);
        CHECK(g_cpu.A == (before ^ 0x4000u) && g_cpu._flag_Z == !accept);
    }

    setup_word(0xfe, 0x7f0000, 2, 5, SR_CART_MAPPING_HIROM);
    word_decline(Counter, 0, word_trace);
    word_decline(Counter, 1, NULL);
    word_decline(Counter, 10, word_trace);
    for (unsigned c = Ptr - 1; c <= Ptr + 2; ++c) word_decline((uint8)c, 3, word_trace);
    /* Even overlap at just one end of the prefetched source is unsafe. */
    const uint32 live = 0x7e0200u + Counter;
    const uint32 unsafe[] = {live - 7u, live, live + 1u, 0x002140, 0x827fff, 0x82fffe,
                             0x7ffffd, 0xfffffe};
    for (unsigned i = 0; i < sizeof unsafe / sizeof *unsafe; ++i) {
        setup_word(0xfe, unsafe[i], 0, 5, SR_CART_MAPPING_HIROM);
        word_decline(Counter, 3, word_trace);
    }
#define WORD_DECLINE(field, value) do { \
        setup_word(0xfe, 0x7f0000, 2, 5, SR_CART_MAPPING_HIROM); \
        field = (value); \
        word_decline(Counter, 3, word_trace); \
    } while (0)
    WORD_DECLINE(g_cpu.m_flag, 1);
    WORD_DECLINE(g_cpu.x_flag, 0);
    WORD_DECLINE(g_cpu._flag_Z, 1);
    WORD_DECLINE(g_cpu.X, 0x100);
    WORD_DECLINE(g_cpu.Y, 0x100);
    WORD_DECLINE(g_cpu.Y, 252);
    WORD_DECLINE(g_cpu.DB, 0x7e);
    WORD_DECLINE(g_cpu.PB, 0);
    WORD_DECLINE(g_cpu.emulation, 1);
    WORD_DECLINE(g_cpu.D, 0x1fffu - Counter);
    WORD_DECLINE(g_ram[g_cpu.D + Counter], 2);
    WORD_DECLINE(g_sr_runner_event_mask, SR_EVENT_MASK_MEMORY_WRITE);
    WORD_DECLINE(g_sr_runner_event_mask, SR_EVENT_MASK_REGISTER_ACCESS);
    WORD_DECLINE(g_sr_runner_event_mask, SR_EVENT_MASK_EXECUTION_BLOCK);
    WORD_DECLINE(g_sr_runner_event_mask, SR_EVENT_MASK_INTERRUPT);
    WORD_DECLINE(g_sr_runner_event_mask, SR_EVENT_MASK_AUDIO);
    WORD_DECLINE(g_sr_runner_event_mask, SR_EVENT_MASK_RECOMP_FUNCTION);
    WORD_DECLINE(g_sr_runner_event_mask, SR_EVENT_MASK_DYNAMIC_DISPATCH);
    WORD_DECLINE(g_apu_pace_cycles_estimate, g_apu_last_sync_cycles + 1u);
    SrApuBackend incomplete = word_backend;
    incomplete.read_ports = NULL;
    WORD_DECLINE(g_sr_apu_backend, &incomplete);
    incomplete = word_backend;
    incomplete.transfer_packets = NULL;
    WORD_DECLINE(g_sr_apu_backend, &incomplete);
    WORD_DECLINE(g_sr_apu_backend, NULL);
#undef WORD_DECLINE
}

static void compare_words(void) {
    word_compare_edges();
    /* Counter and index cap separately. LDA N/Z and INY N/Z can disagree. */
    compare_word(0xff, 0x7f0000, 124, 3, 2, 1, 0, SR_CART_MAPPING_HIROM);
    compare_word(0x7f, 0x7f0000, 126, 3, 2, 1, 3, SR_CART_MAPPING_HIROM);
    compare_word(0x34, 0x7f0000, 251, 6, 2, 2, 0, SR_CART_MAPPING_LOROM);
    compare_word(0x21, 0x7efffc, 0, 5, 4, 4, 0, SR_CART_MAPPING_HIROM);
    compare_word(0xff, 0x828010, 4, 4, 3, 2, 1, SR_CART_MAPPING_LOROM);
    compare_word(0x01, 0x828020, 2, 5, 4, 4, 0, SR_CART_MAPPING_HIROM);
    compare_word(0x24, 0xc0fffc, 2, 6, 5, 5, 0, SR_CART_MAPPING_HIROM);
    /* The generated call names the bank that owns the code. The program can
     * run the loop from the mirror. */
    code_bank ^= 0x80u;
    compare_word(0x21, 0x7efffc, 0, 5, 4, 4, 0, SR_CART_MAPPING_HIROM);
    compare_word(0xff, 0x828010, 4, 4, 3, 2, 1, SR_CART_MAPPING_LOROM);
    code_bank ^= 0x80u;
    for (unsigned n = 0; n <= SR_APU_PACKET_WORDS; ++n) {
        compare_word(0xf7, 0x7f0000, 100, 300, 32, n, 0, SR_CART_MAPPING_LOROM);
        if (n < SR_APU_PACKET_WORDS)
            compare_word(0xfc, 0xc10200, 1, 300, 32, n, 3, SR_CART_MAPPING_HIROM);
    }
    word_guards();
}

static void guards(void) {
    setup(0xff, 0x8000, 1, 5, SR_CART_MAPPING_LOROM);
    const uint64_t cycles = g_main_cpu_cycles_estimate;
    g_sr_apu_packet_wait = custom;
    for (unsigned i = 0; i < 2; ++i) {
        accept = i != 0;
        uint16 before = g_cpu.A;
        cpu_offer_ipl_stream(&g_cpu, PollPC, Port, Ptr, Ret);
        CHECK(g_cpu.A == (before ^ 0x4000u));
        cpu_offer_ipl_stream_limit(&g_cpu, PollPC, Port, Ptr, Ret, 0x51);
        CHECK(g_cpu.A == before);
    }
    CHECK(callbacks == 4 && offers == 0);
    g_sr_apu_packet_wait = NULL;
    cpu_offer_ipl_stream(&g_cpu, PollPC, Port + 1, Ptr, Ret);
    cpu_offer_ipl_stream(&g_cpu, PollPC, Port, Ptr, Ret + 1);
    cpu_offer_ipl_stream(&g_cpu, PollPC ^ 0x10000u, Port, Ptr, Ret);
    CHECK(offers == 0);
#define DECLINE(field, value) do { \
        setup(0xff, 0x8000, 1, 5, SR_CART_MAPPING_LOROM); \
        field = (value); \
        CpuState initial; memcpy(&initial, &g_cpu, sizeof initial); \
        cpu_offer_ipl_stream(&g_cpu, PollPC, Port, Ptr, Ret); \
        CHECK(!offers && !memcmp(&initial, &g_cpu, sizeof initial)); \
        CHECK(cycles == g_main_cpu_cycles_estimate); \
        cpu_offer_ipl_stream_limit(&g_cpu, PollPC, Port, Ptr, Ret, 0xffff); \
        CHECK(!offers && !memcmp(&initial, &g_cpu, sizeof initial)); \
        CHECK(cycles == g_main_cpu_cycles_estimate); \
    } while (0)
    DECLINE(g_cpu._flag_Z, 1);
    DECLINE(g_cpu._flag_I, 0);
    DECLINE(g_cpu.m_flag, 0);
    DECLINE(g_cpu.x_flag, 1);
    DECLINE(g_cpu.emulation, 1);
    DECLINE(g_cpu.host_return_valid, 0);
    DECLINE(g_cpu.DB, 0x7e);
    DECLINE(g_cpu.X, 2);
    DECLINE(g_cpu.S, 1);
    DECLINE(g_cpu.S, 0x2000);
    DECLINE(g_cpu.Y, 0x7fff); /* one-byte lookahead before bank end */
    DECLINE(g_cpu.Y, 0x8000);
    DECLINE(g_cpu.D, g_cpu.S - 1u - Ptr);
    DECLINE(g_cpu.D, 0x1fffu - Ptr);
    DECLINE(g_ram[g_cpu.D + Ptr + 1], 0x7f); /* not in the ROM half */
    DECLINE(g_ram[g_cpu.D + Ptr + 2], 0x7f);
    DECLINE(cart.romSize, 0x10002u); /* span would wrap physical ROM */
    DECLINE(snes_frame_counter, 1);
    DECLINE(machine.inIrq, true);
    DECLINE(machine.nmiEnabled, true);
    DECLINE(g_sr_runner_event_mask, SR_EVENT_MASK_MEMORY_WRITE);
    DECLINE(g_sr_runner_event_mask, SR_EVENT_MASK_REGISTER_ACCESS);
    DECLINE(g_sr_runner_event_mask, SR_EVENT_MASK_EXECUTION_BLOCK);
    DECLINE(g_sr_runner_event_mask, SR_EVENT_MASK_AUDIO);
    DECLINE(g_sr_runner_event_mask, SR_EVENT_MASK_RECOMP_FUNCTION);
    DECLINE(g_sr_runner_event_mask, SR_EVENT_MASK_DYNAMIC_DISPATCH);
    DECLINE(g_apu_pace_cycles_estimate, g_apu_last_sync_cycles + 1u);
    SrApuBackend incomplete = backend;
    incomplete.read_ports = NULL;
    DECLINE(g_sr_apu_backend, &incomplete);
    incomplete = backend;
    incomplete.transfer_packets = NULL;
    DECLINE(g_sr_apu_backend, &incomplete);
    DECLINE(g_sr_apu_backend, NULL);
#undef DECLINE
}

static void run_frame(void) {}
static void test_checkpoint(CpuState *cpu, uint32 pc) {
    CHECK(checkpoint_blocks != 0); /* LATEST must never enter the checkpoint. */
    if (batch) {
        CHECK(pc == PollPC);
        ++callbacks;
        cpu_checkpoint_ipl_stream(cpu, pc, Ptr, checkpoint_blocks, byte_trace);
    }
}

static void offer_while_yielded(void *context) {
    CpuState before;
    memcpy(&before, &g_cpu, sizeof before);
    cpu_offer_ipl_stream(&g_cpu, PollPC, Port, Ptr, Ret);
    cpu_offer_ipl_stream_limit(&g_cpu, PollPC, Port, Ptr, Ret, 0x51);
    CHECK(!offers && !memcmp(&g_cpu, &before, sizeof before));
    setup_word(0x7f, 0x7f0000, 1, 4, SR_CART_MAPPING_LOROM);
    word_decline(Counter, 3, word_trace);
    *(bool *)context = true;
}

#if SNESRECOMP_BLOCK_TRACE_MODE == SNESRECOMP_BLOCK_TRACE_FULL
static void offer_from_host(void *context) {
    (void)context;
    cpu_checkpoint_ipl_stream(&g_cpu, PollPC, Ptr, checkpoint_blocks, byte_trace);
}

static void compare_checkpoints(void) {
    for (checkpoint_blocks = 3; checkpoint_blocks <= 4; ++checkpoint_blocks) {
        compare(0xfe, 0, 0x8000, 33, 32, 32, 0, SR_CART_MAPPING_LOROM);
        compare(0xf3, 0, 0x8000, 43, 42, 42, 0, SR_CART_MAPPING_LOROM);
        compare(0xe0, 0x8000, 4, 43, 42, 36, 2, SR_CART_MAPPING_HIROM);
        compare(0x7f, 0, 0xfffd, 10, 2, 2, 0, SR_CART_MAPPING_LOROM);
        compare(0x41, 0x8000, 0x7ffe, 10, 2, 2, 0, SR_CART_MAPPING_HIROM);
        for (unsigned n = 0; n < 7; ++n) {
            compare(0xff, 0x8000, 1, 8, 7, n, 0, SR_CART_MAPPING_LOROM);
            compare(0x7f, 0x8000, 1, 8, 7, n, 3, SR_CART_MAPPING_HIROM);
        }
    }
    checkpoint_blocks = 3;
    setup_compare(0x7f, 0x8000, 1, 4, SR_CART_MAPPING_LOROM);
    offer_from_host(NULL);
    cpu_yield_execution(offer_from_host, NULL);
    CHECK(!offers && !peeks && !reads);
    batch = true;
#define REFUSE(field, value) do { \
        setup_compare(0x7f, 0x8000, 1, 4, SR_CART_MAPPING_LOROM); \
        field = (value); \
        CpuState initial = g_cpu; \
        memcpy(&expected_apu, &apu, sizeof apu); \
        cpu_trace_block(&g_cpu, PollPC); \
        CHECK(callbacks == 1 && !offers && !deliveries && !reads); \
        CHECK(!memcmp(&initial, &g_cpu, sizeof initial) && g_sr_block_index == 1); \
        CHECK(!memcmp(&expected_apu, &apu, sizeof apu)); \
        CHECK(!g_main_cpu_cycles_estimate); \
    } while (0)
    REFUSE(g_cpu._flag_I, 0);
    REFUSE(machine.nmiEnabled, true);
    REFUSE(machine.forceNmi, true);
    REFUSE(g_cpu.x_flag, 1);
    REFUSE(g_cpu.m_flag, 0);
    REFUSE(g_cpu.X, 2);
    REFUSE(g_cpu.DB, 0x7e);
    REFUSE(g_cpu.Y, 0x7fff);
    REFUSE(g_cpu.D, 0x1fff - Ptr);
    REFUSE(g_ram[g_cpu.D + Ptr + 2], 0x7e);
    REFUSE(g_sr_runner_event_mask, SR_EVENT_MASK_REGISTER_ACCESS);
    REFUSE(g_sr_runner_event_mask, SR_EVENT_MASK_EXECUTION_BLOCK);
    REFUSE(g_sr_runner_event_mask, SR_EVENT_MASK_AUDIO);
    REFUSE(g_sr_apu_packet_wait, custom);
    REFUSE(g_apu_pace_cycles_estimate, 1);
    REFUSE(cache_hit, false);
    CHECK(peeks);
#undef REFUSE
    batch = false;
}
#endif

static void checkpoint_guards(void) {
    static const RtlGameIdentity identity = {
        .struct_size = RTL_GAME_IDENTITY_V1_SIZE,
        .game_id = "ipl-test", .display_name = "IPL test", .save_name_prefix = "ipl-test",
    };
    static const RtlGameExecutionApi execution = {
        .struct_size = RTL_GAME_EXECUTION_API_V3_SIZE, .run_frame = run_frame,
        .execution_checkpoint = test_checkpoint,
    };
    static const RtlGameModule module = {
        .abi_version = RTL_GAME_MODULE_ABI_VERSION, .struct_size = RTL_GAME_MODULE_V2_SIZE,
        .capabilities = RTL_GAME_MODULE_CAP_IDENTITY | RTL_GAME_MODULE_CAP_EXECUTION,
        .identity = &identity, .execution = &execution,
    };
    g_snes = NULL; /* Register before attaching the new test machine. */
    CHECK(RtlRegisterGame(&module) == SR_RESULT_OK);
#if SNESRECOMP_BLOCK_TRACE_MODE == SNESRECOMP_BLOCK_TRACE_FULL
    compare_checkpoints();
    return;
#endif
    setup(0x7f, 0x8000, 1, 4, SR_CART_MAPPING_LOROM);
    bool called = false;
    cpu_yield_execution(offer_while_yielded, &called);
    CHECK(called);
    /* Once execution resumes, registration alone cannot suppress batching. */
    compare_word(0x7f, 0x7f0000, 1, 4, 3, 1, 0, SR_CART_MAPPING_LOROM);
    if (SNESRECOMP_BLOCK_TRACE_MODE != SNESRECOMP_BLOCK_TRACE_LATEST) return;
    compare(0x7f, 0x8000, 1, 4, 3, 1, 0, SR_CART_MAPPING_LOROM);
    compare_stream(0x7f, 0x8000, 1, 4, 3, 1, 0, SR_CART_MAPPING_LOROM, 0x51);
}

/* Check every prefix including the first addition's binary64 rounding. */
static void check_phase(double phase) {
    const double step = 16.0 / 7.0;
    const SrApuPollPlan plan = sr_apu_poll_plan(phase, step);
    unsigned elapsed = 0;
    for (unsigned n = 1; n <= 32; ++n) {
        phase += step;
        const unsigned whole = (unsigned)phase;
        phase -= whole;
        elapsed += whole;
        CHECK(whole == 2u + ((plan.long_polls >> (n - 1u)) & 1u));
        const uint64_t time = sr_apu_poll_time(plan, n);
        CHECK((time >> SR_APU_PACKET_PHASE_BITS) == elapsed);
        CHECK((double)(time & (SR_APU_PACKET_PHASE_UNIT - 1u)) / SR_APU_PACKET_PHASE_UNIT == phase);
    }
}

static unsigned accumulator_reply(Apu *a, unsigned port, unsigned width, uint16_t token,
                                  uint32_t long_polls) {
    CHECK(port == 4u - width && token == (width == 1 ? 0x7fu : 0xb77fu));
    CHECK(long_polls == sr_apu_poll_plan(machine.apuCatchupCycles, 16.0 / 7.0).long_polls);
    ++offers;
    a->outPorts[port] = (uint8)token;
    if (width == 2) a->outPorts[port + 1] = (uint8)(token >> 8);
    if (accept) ++a->outPorts[3];
    return expected_count;
}

static void compare_accumulator(void) {
    for (unsigned width = 1; width <= 2; ++width) {
        const uint16 port = Port + 4 - width;
        for (unsigned changed = 0; changed <= 1; ++changed) {
            for (unsigned hit = 0; hit <= 1; ++hit) {
                setup(0x7f, 0x8000, 1, 4, SR_CART_MAPPING_LOROM);
                g_cpu.DB = 0x7e; /* CMP long does not consult DB */
                g_cpu.m_flag = 2u - width;
                SrApuBackend remote = backend;
                if (changed) remote.poll_changed = accumulator_reply;
                else remote.poll_ports = accumulator_reply;
                g_sr_apu_backend = &remote;
                const uint64_t pace = g_apu_pace_cycles_estimate;
                expected_count = hit ? 3 : 32;
                accept = changed == hit; /* unequal reply */
                CHECK(!cpu_poll_apu_port_a(&g_cpu, PollPC, port, width, !changed));
                CHECK(!cpu_poll_apu_port_a(&g_cpu, PollPC, port, 3 - width, changed));
                CHECK(!cpu_poll_apu_port_a(&g_cpu, PollPC, port + 1, width, changed));
                g_sr_runner_event_mask = SR_EVENT_MASK_REGISTER_ACCESS;
                CHECK(!cpu_poll_apu_port_a(&g_cpu, PollPC, port, width, changed));
                g_sr_runner_event_mask = 0;
                CHECK(!offers && pace == g_apu_pace_cycles_estimate);
                const bool done = cpu_poll_apu_port_a(&g_cpu, PollPC, port, width, changed);
                if (SNESRECOMP_BLOCK_TRACE_MODE == SNESRECOMP_BLOCK_TRACE_FULL) {
                    CHECK(!offers && !done && pace == g_apu_pace_cycles_estimate);
                } else {
                    CHECK(done == hit && offers == 1 && g_cpu.A == 0xb77fu && g_cpu._flag_V);
                    CHECK(g_cpu._flag_C == !accept && g_cpu._flag_N == accept && g_cpu._flag_Z == !accept);
                    CHECK(g_apu_pace_cycles_estimate == pace * (1u + expected_count));
                }
                g_sr_apu_backend = &backend;
            }
        }
    }
}

int main(void) {
    compare_accumulator();
    if (SNESRECOMP_BLOCK_TRACE_MODE == SNESRECOMP_BLOCK_TRACE_LATEST) {
        for (unsigned i = 0; i < 7; ++i)
            for (int j = -64; j <= 64; ++j) {
                double phase = i / 7.0 + j * 0x1p-54;
                if (phase >= 0 && phase < 1) check_phase(phase);
            }
        check_phase(1.0 - 0x1p-53);
        uint32_t seed = 1;
        for (unsigned i = 0; i < 100000; ++i) {
            seed = seed * 1664525u + 1013904223u;
            check_phase(seed * 0x1p-32);
        }
    }
    for (unsigned i = 0; i < sizeof rom; ++i) rom[i] = (uint8)(i * 7u + (i >> 15) * 113u);
    if (SNESRECOMP_BLOCK_TRACE_MODE == SNESRECOMP_BLOCK_TRACE_FULL) {
        checkpoint_guards();
        return 0;
    }
    if (SNESRECOMP_BLOCK_TRACE_MODE == SNESRECOMP_BLOCK_TRACE_RING) {
        compare_words();
        checkpoint_guards();
        return 0;
    }
    rom[0x10001] = 0; /* LDA zero followed by an XBA with the sign bit set */
    compare(0x7f, 0x8000, 1, 4, 3, 1, 0, SR_CART_MAPPING_LOROM);
    compare(0xfd, 0, 0x8004, 8, 7, 2, 3, SR_CART_MAPPING_HIROM);
    compare(0xff, 0x8000, 0, 3, 2, 1, 0, SR_CART_MAPPING_LOROM);
    compare(0x7f, 0, 0x8001, 5, 4, 1, 2, SR_CART_MAPPING_HIROM);
    compare(0x41, 0, 0xfffd, 9, 2, 2, 0, SR_CART_MAPPING_LOROM);
    compare(0x7e, 0x8000, 0x7ffe, 9, 2, 2, 0, SR_CART_MAPPING_HIROM);
    for (unsigned n = 0; n <= SR_APU_PACKET_WORDS; ++n) {
        compare(0xf3, 0, 0x8000, 40, 32, n, 0, SR_CART_MAPPING_LOROM);
        if (n < SR_APU_PACKET_WORDS)
            compare(0x68, 0x8000, 0x20, 40, 32, n, 3, SR_CART_MAPPING_HIROM);
    }
    compare_limits();
    compare_words();
    guards();
    checkpoint_guards();
    return 0;
}

