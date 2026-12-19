/* Check row hints against VRAM changes outside the PPU register path. */
#include "snesrecomp/game/cpu.h"
#include "snesrecomp/game/runtime.h"
#include "snesrecomp/game_runtime.h"
#include "snesrecomp/platform_hooks.h"
#include "runner_internal.h"
#include "runner_state_internal.h"
#include "snes/dma.h"
#include "snes/ppu.h"
#include "snes/snes.h"
#include <stdio.h>
#include <stdlib.h>

const DispatchEntry g_dispatch_table[] = {{0}};
const unsigned g_dispatch_table_count = 0;
void RtlApuLock(void) {}
void RtlApuUnlock(void) {}

#define CHECK(test) do { if (!(test)) { fprintf(stderr, "DMA rows line %d: %s\n", \
    __LINE__, #test); exit(1); } } while (0)

static uint8_t wram[kSnesWramSize];
static unsigned hints;

static bool describe(const uint8_t *src, uint32_t bytes, SrDmaRows *rows) {
    CHECK(bytes == 32);
    for (unsigned i = 16; i < bytes; ++i) CHECK(!src[i]);
    *rows = (SrDmaRows){32, 0, 16};
    ++hints;
    return true;
}

static void upload(void) {
    const unsigned before = hints;
    g_ppu->vramPointer = 0;
    g_dma->channel[0] = (DmaChannel){.bAdr = 0x18, .mode = 1, .aBank = 0x7e, .size = 32};
    dma_startDma(g_dma, 1, false);
    dma_run_to_idle(g_dma);
    CHECK(hints == before + 1 && g_ppu->vramPointer == 16);
}

static void check_clear(uint16_t word) {
    CHECK(g_ppu->vram[12] == word);
    g_sr_ppu_vram_dirty[0] = 0;
    upload();
    CHECK(!g_ppu->vram[12] && g_sr_ppu_vram_dirty[0] == 2);
}

static void check_runner_writes(void) {
    const SnesRunnerApi *api = sr_runner_get_api(SR_RUNNER_ABI_VERSION);
    SrRunnerHandle *runner = sr_runner_handle(g_snes);
    SrPpuVramWordPatch patch = {.word_address = 12, .replacement = 0xabcd};
    SrPpuVramPatchRequest request = {
        .struct_size = sizeof request, .patch_count = 1, .patches = &patch,
        .lifetime_generation = g_snes->abiLifetimeGeneration,
    };
    upload();
    CHECK(api->compare_exchange_ppu_vram_words(runner, &request) == SR_RESULT_OK);
    CHECK(g_sr_ppu_vram_dirty[0] == 2);
    check_clear(0xabcd);

    SrMutationCommand command = {
        .struct_size = sizeof command, .type = SR_MUTATION_WRITE_MEMORY,
        .memory_region = SR_MEMORY_VRAM, .address = 25, .byte_count = 1, .bytes = {0xef},
    };
    uint64_t id;
    g_sr_ppu_vram_dirty[0] = 0;
    CHECK(api->queue_mutation(runner, &command, &id) == SR_RESULT_OK);
    sr_runner_apply_pending_mutations(g_snes, NULL, 1);
    CHECK(g_sr_ppu_vram_dirty[0] == 2);
    check_clear(0xef00);
}

static void check_checkpoint(void) {
    RtlVideoCheckpoint *checkpoint = RtlVideoCheckpoint_Create();
    g_ppu->vramPointer = 12;
    ppu_write(g_ppu, 0x18, 0x55);
    CHECK(RtlVideoCheckpoint_Capture(checkpoint));
    check_clear(0x55);
    CHECK(RtlVideoCheckpoint_Restore(checkpoint));
    check_clear(0x55);
    RtlVideoCheckpoint_Destroy(checkpoint);
}

static void check_second_ppu(void) {
    Ppu *other = ppu_init();
    CHECK(other);
    ppu_write(other, 0x15, 0x80);
    other->vramPointer = 12;
    ppu_write(other, 0x18, 0x77);
    upload();
    other->vramPointer = 0;
    ppu_dmaVramFast(other, wram, 32, 1);
    CHECK(!other->vram[12]);
    ppu_free(other);
}

static void check_overlap(void) {
    /* The hint is valid on entry. The first 16 bytes then overwrite the
     * second half of the source before the hardware would read it. */
    g_ppu->vramPointer = 0;
    ppu_write(g_ppu, 0x18, 0x5a);
    g_ppu->vramPointer = 8;
    ppu_dmaVramFast(g_ppu, wram, 32, 1);
    g_ppu->vramPointer = 8;
    ppu_dmaVramFast(g_ppu, (const uint8_t *)g_ppu->vram, 32, 1);
    CHECK(g_ppu->vram[8] == 0x5a && g_ppu->vram[16] == 0x5a);
    g_ppu->vramPointer = 8;
    ppu_dmaVramFast(g_ppu, wram, 32, 1);
    CHECK(!g_ppu->vram[16]);
}

int main(void) {
    g_sr_dma_rows = describe;
    g_snes = snes_init(wram);
    CHECK(g_snes);
    g_ppu = g_snes->ppu;
    g_dma = g_snes->dma;
    ppu_write(g_ppu, 0x15, 0x80);
    check_runner_writes();
    check_checkpoint();
    check_second_ppu();
    check_overlap();
    snes_free(g_snes);
    return 0;
}
