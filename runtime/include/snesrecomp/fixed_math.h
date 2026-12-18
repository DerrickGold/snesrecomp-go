#ifndef SNESRECOMP_FIXED_MATH_H
#define SNESRECOMP_FIXED_MATH_H

#include <stdint.h>

/* Both factors are signed two's-complement words. Extend before multiplying
 * and shift an unsigned product so negative results and $8000² wrap. */
static inline uint32_t sr_product16(uint16_t x, uint16_t y) {
    int32_t a = (int32_t)(x ^ 32768u) - 32768;
    int32_t b = (int32_t)(y ^ 32768u) - 32768;
    return (uint32_t)(a * b);
}
static inline uint16_t sr_product_q15(uint32_t product) {
    return (uint16_t)(product >> 15);
}

/* Shift each product separately. Summing full products first can carry
 * discarded fraction bits into the result. Only the low word survives. */
static inline uint16_t sr_dot3_q15(uint16_t x, uint16_t a, uint16_t y,
                                   uint16_t b, uint16_t z, uint16_t c) {
    return (uint16_t)((uint32_t)sr_product_q15(sr_product16(x, a)) +
                      sr_product_q15(sr_product16(y, b)) +
                      sr_product_q15(sr_product16(z, c)));
}
#endif
