#ifndef SNESRECOMP_HDMA_CLOCKS_H
#define SNESRECOMP_HDMA_CLOCKS_H

#include <stdint.h>

#if SNESRECOMP_HDMA_CLOCKS
#ifdef __cplusplus
extern "C" {
#endif

/* Estimated HDMA master clocks for scanout lines 0 through 224 inclusive.
 * Line 0 includes channel setup. Read after a successful run_ppu_scanout.
 * The runner owns this array and replaces it on the next scanout. */
const uint16_t *sr_hdma_line_clocks(void);

#ifdef __cplusplus
}
#endif
#endif

#endif
