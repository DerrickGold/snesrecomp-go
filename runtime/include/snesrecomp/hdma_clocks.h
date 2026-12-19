#ifndef SNESRECOMP_HDMA_CLOCKS_H
#define SNESRECOMP_HDMA_CLOCKS_H

#include <stdbool.h>
#include <stdint.h>

#if SNESRECOMP_HDMA_CLOCKS
#ifdef __cplusplus
extern "C" {
#endif

/* Estimated HDMA master clocks for scanout lines 0 through 224 inclusive.
 * Line 0 includes channel setup. Read after a successful run_ppu_scanout.
 * The runner owns this array and replaces it on the next scanout. */
const uint16_t *sr_hdma_line_clocks(void);

/* Keep the current estimate and skip its bookkeeping, for a scheduler that
 * samples a slowly changing table. Takes effect at the next scanout. The
 * transfers themselves are unaffected. Off by default. */
void sr_hdma_clocks_hold(bool hold);

#ifdef __cplusplus
}
#endif
#endif

#endif
