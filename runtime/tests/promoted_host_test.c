/* Promoted bodies leave registers of the guest in C locals, so none of their
 * accesses may run a callback of the game module. This asks the bus. Every
 * address that does run one has to be refused before anything happens, and
 * the only ones refused without need may be DMA and block moves. */
#include "core/promoted_internal.h"
#include "snes/dma.h"
#include "snes/snes.h"
#include "snesrecomp/game/bootstrap.h"
#include "snesrecomp/game/cpu.h"
#include "snesrecomp/game/generated_support.h"
#include "snesrecomp/game/promoted.h"
#include "snesrecomp/game/runtime.h"

#include <stdio.h>
#include <stdlib.h>
#include <string.h>

extern Snes *g_snes;
void RtlApuLock(void) {}
void RtlApuUnlock(void) {}
const DispatchEntry g_dispatch_table[] = {{0u, {NULL, NULL, NULL, NULL}}};
const unsigned g_dispatch_table_count = 0u;

static unsigned s_calls, s_failures, s_refused, s_accesses;
static void unused_frame(void) {}
static int on_rdnmi(const RtlRdnmiReadContext *context) { (void)context; ++s_calls; return -1; }
static void on_display(uint8_t value) { (void)value; ++s_calls; }
static void on_port(uint8_t port, uint8_t value) { (void)port; (void)value; ++s_calls; }
static bool on_handshake(uint8_t port, uint8_t value) { (void)port; (void)value; ++s_calls; return false; }

static void fail(const char *what, uint32 address, uint32 value) {
    if (++s_failures <= 20) fprintf(stderr, "promoted host access: %s at $%06X, value %04X\n", what, (unsigned)address, (unsigned)value);
}

/* A transfer to VRAM, which is what nearly all DMA of a game looks like. */
static void harmless_dma(void) {
    for (unsigned i = 0; i < kDmaChannelCount; i++)
        g_snes->dma->channel[i] = (DmaChannel){.bAdr = 0x18, .mode = 1, .aBank = 0x7e, .aAdr = 0x2000, .size = 4};
}

static void check_address(uint32 address) {
    const uint8 bank = (uint8)(address >> 16);
    const uint16 at = (uint16)address;
    const bool registers = !(bank & 0x40u) && at < 0x4400u && at >= 0x1ff0u;
    static const uint16 values[] = {0x0000, 0x0101, 0xa55a};
    unsigned before = s_calls;

    const uint32 low = sr_promoted_read8(&g_cpu, address);
    if (s_calls != before) fail("a fast read ran a callback", address, 0);
    (void)cpu_read8(&g_cpu, bank, at);
    if ((s_calls != before) != (low == SR_PROMOTED_HOST)) fail("a read is refused wrongly", address, low);
    s_refused += low == SR_PROMOTED_HOST;

    before = s_calls;
    const uint32 word = sr_promoted_read16(&g_cpu, address);
    if (s_calls != before) fail("a fast word read ran a callback", address, 0);
    (void)cpu_read16(&g_cpu, bank, at);
    if ((s_calls != before) != (word == SR_PROMOTED_HOST)) fail("a word read is refused wrongly", address, word);
    s_refused += word == SR_PROMOTED_HOST;
    s_accesses += 2;

    for (unsigned i = 0; i < (registers ? sizeof values / sizeof *values : 1u); i++) {
        if (registers) harmless_dma();
        before = s_calls;
        const uint32 byte = sr_promoted_write8(&g_cpu, address, values[i] & 0xffu);
        if (s_calls != before) fail("a fast write ran a callback", address, values[i]);
        if (registers) harmless_dma();
        cpu_write8(&g_cpu, bank, at, (uint8)values[i]);
        if ((s_calls != before) != (byte != 0)) fail("a write is refused wrongly", address, values[i]);
        s_refused += byte != 0;

        if (registers) harmless_dma();
        before = s_calls;
        const uint32 both = sr_promoted_write16(&g_cpu, address, values[i]);
        if (s_calls != before) fail("a fast word write ran a callback", address, values[i]);
        if (registers) harmless_dma();
        cpu_write16(&g_cpu, bank, at, values[i]);
        if ((s_calls != before) != (both != 0)) fail("a word write is refused wrongly", address, values[i]);
        s_refused += both != 0;
        s_accesses += 2;
    }
    /* This one knows no direction and no value. */
    bool known = false;
    for (unsigned width = 1; width <= 4; ++width) {
        const uint32 last = address + width - 1u;
        const uint16 reg = (uint16)last;
        known |= !(last & 0x400000u) && (sr_host_read(reg) || sr_host_write(reg) || reg == SR_HOST_MDMAEN);
        if ((sr_promoted_hosts(address, width) != 0) != known)
            fail("wrong callback guard for a span", address, width);
    }
}

static uint32 s_random = 0x2026u;
static uint32 next_random(void) {
    s_random ^= s_random << 13;
    s_random ^= s_random >> 17;
    s_random ^= s_random << 5;
    return s_random;
}

static void check_dma(void) {
    static const DmaChannel usual[] = {
        {.bAdr = 0x18, .mode = 1, .aBank = 0x7e, .aAdr = 0x2000, .size = 0x800},
        {.bAdr = 0x22, .mode = 2, .aBank = 0x00, .aAdr = 0x8000, .size = 0x200},
        {.bAdr = 0x04, .mode = 0, .aBank = 0x00, .aAdr = 0x0200, .size = 0x220},
        {.bAdr = 0x80, .mode = 0, .aBank = 0xc1, .aAdr = 0x0000, .size = 0},
        {.bAdr = 0x19, .mode = 0, .aBank = 0x80, .aAdr = 0xffff, .size = 0x1000, .fixed = true},
        {.bAdr = 0x18, .mode = 1, .aBank = 0x05, .aAdr = 0xf000, .size = 0x1000},
    };
    unsigned needed = 0, refused = 0;
    for (unsigned i = 0; i < sizeof usual / sizeof *usual; i++) {
        g_snes->dma->channel[3] = usual[i];
        const unsigned before = s_calls;
        if (sr_promoted_write8(&g_cpu, 0x00420b, 8u) || s_calls != before) fail("an ordinary transfer is refused", 0x00420b, i);
    }
    for (unsigned n = 0; n < 200000u; n++) {
        static const uint8 ports[] = {0x18, 0x3c, 0x3d, 0x40, 0x43, 0x44, 0x80, 0x22}, banks[] = {0x00, 0x7e, 0x80, 0xc0, 0x3f, 0x7f};
        static const uint16 starts[] = {0x0000, 0x1ff0, 0x20f0, 0x2138, 0x4200, 0x4210, 0x7ff0, 0xfff0, 0x8000};
        for (unsigned i = 0; i < 2; i++) {
            const uint32 a = next_random(), b = next_random();
            g_snes->dma->channel[i] = (DmaChannel){.bAdr = ports[a & 7u], .mode = a >> 3 & 7u, .aBank = banks[(a >> 6) % 6u],
                .aAdr = (uint16)(starts[(a >> 12) % 9u] + (b & 31u)), .size = (uint16)(b >> 11 & 63u ? b >> 5 & 63u : b >> 16), .fixed = !(a >> 20 & 3u),
                .decrement = !(a >> 22 & 3u), .fromB = !(a >> 24 & 3u)};
            /* One that writes to the DMA registers starts itself over and over. */
            if (g_snes->dma->channel[i].fromB && ((starts[(a >> 12) % 9u] & 0xff00u) == 0x4200u || g_snes->dma->channel[i].size - 1u > 63u))
                g_snes->dma->channel[i].fromB = false;
        }
        const uint32 channels = next_random() & 3u;
        const DmaChannel saved[2] = {g_snes->dma->channel[0], g_snes->dma->channel[1]};
        const unsigned before = s_calls;
        const uint32 left = sr_promoted_write8(&g_cpu, 0x80420b, channels);
        if (s_calls != before) fail("a fast transfer ran a callback", 0x80420b, channels);
        memcpy(g_snes->dma->channel, saved, sizeof saved);
        cpu_write8(&g_cpu, 0x80, 0x420b, (uint8)channels);
        if (s_calls != before && !left) fail("a transfer is let through", 0x80420b, channels);
        needed += s_calls != before;
        refused += left != 0;
    }
    if (needed < 1000u || refused > 4u * needed) fail("the transfers say little", needed, refused);
    printf("DMA: %u of 200000 ran a callback, %u were refused\n", needed, refused);
}

static void check_moves(void) {
    unsigned needed = 0, refused = 0;
    for (unsigned n = 0; n < 20000u; n++) {
        static const uint8 banks[] = {0x00, 0x7e, 0x80, 0x3f, 0xc0};
        static const uint16 starts[] = {0x20f0, 0x2130, 0x4200, 0x1ff0, 0xfff8, 0x0100, 0x5000};
        const uint32 a = next_random();
        const uint8 from = banks[(a & 0xffu) % 5u], to = banks[(a >> 8 & 0xffu) % 5u];
        uint32 x = starts[(a >> 16 & 0xffu) % 7u] + (next_random() & 31u), y = starts[(a >> 24) % 7u] + (next_random() & 31u);
        const uint32 count = 1u + (next_random() & 63u);
        const int delta = next_random() & 1u ? 1 : -1;
        harmless_dma();
        x &= 0xffffu;
        y &= 0xffffu;
        const unsigned before = s_calls;
        const uint32 left = sr_promoted_move(&g_cpu, (uint32)from << 8 | to, x, y, count, delta);
        if (s_calls != before) fail("a fast block move ran a callback", (uint32)to << 16 | y, count);
        for (uint32 i = 0; i < count; i++) {
            harmless_dma();
            cpu_write8(&g_cpu, to, (uint16)(y + (uint32)((int)i * delta)), cpu_read8(&g_cpu, from, (uint16)(x + (uint32)((int)i * delta))));
        }
        if (s_calls != before && !left) fail("a block move is let through", (uint32)to << 16 | y, count);
        needed += s_calls != before;
        refused += left != 0;
    }
    if (needed < 1000u || refused > 2u * needed) fail("the block moves say little", needed, refused);
    printf("block moves: %u of 20000 ran a callback, %u were refused\n", needed, refused);
}

int main(void) {
    static const RtlGameIdentity identity = {
        .struct_size = RTL_GAME_IDENTITY_V1_SIZE, .game_id = "promoted-host",
        .display_name = "Promoted host", .save_name_prefix = "promoted-host"};
    static const RtlGameExecutionApi execution = {
        .struct_size = RTL_GAME_EXECUTION_API_V2_SIZE, .run_frame = unused_frame,
        .read_rdnmi = on_rdnmi, .ppu_display_control_write = on_display};
    static const RtlGameAudioApi audio = {
        .struct_size = RTL_GAME_AUDIO_API_V5_SIZE, .capabilities = RTL_GAME_AUDIO_CAP_PRESENTATION,
        .apu_port_pace = on_port, .apu_port_write = on_port, .apu_port_write_is_handshaked = on_handshake};
    static const RtlGameModule module = {
        .abi_version = RTL_GAME_MODULE_ABI_VERSION, .struct_size = RTL_GAME_MODULE_V2_SIZE,
        .capabilities = RTL_GAME_MODULE_CAP_IDENTITY | RTL_GAME_MODULE_CAP_EXECUTION | RTL_GAME_MODULE_CAP_AUDIO,
        .identity = &identity, .execution = &execution, .audio = &audio};
    static uint8 rom[0x10000];
    memcpy(rom + 0x7fc0u, "PROMOTED HOST TEST    ", 21u);
    rom[0x7fd5u] = 0x20u;
    rom[0x7fd6u] = 0x02u; /* ROM, RAM and battery */
    rom[0x7fd7u] = 6u;
    rom[0x7fd8u] = 3u;
    rom[0x7fdcu] = rom[0x7fddu] = 0xffu;
    rom[0x7ffdu] = 0x80u;
    if (RtlRegisterGame(&module) != SR_RESULT_OK || !SnesInit(rom, sizeof rom)) {
        fprintf(stderr, "promoted host access: no machine\n");
        return 2;
    }
    cpu_state_init(&g_cpu, g_ram);
    RtlSetApuCatchupSuppressed(true);
    static const uint8 banks[] = {0x00, 0x01, 0x3f, 0x40, 0x6f, 0x70, 0x7d, 0x7e, 0x7f, 0x80, 0xbf, 0xc0, 0xff};
    for (unsigned b = 0; b < sizeof banks; b++)
        for (uint32 at = 0; at < 0x10000u; at++) check_address((uint32)banks[b] << 16 | at);
    if (s_refused < 100u) fail("nothing was refused", 0, s_refused);
    printf("%u accesses in %u banks, %u refused\n", s_accesses, (unsigned)sizeof banks, s_refused);
    check_dma();
    check_moves();
    SnesShutdown();
    return s_failures ? 1 : 0;
}
