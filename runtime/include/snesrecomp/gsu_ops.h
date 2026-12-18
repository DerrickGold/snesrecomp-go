/* Internal interface for statically translated GSU instructions. No opcode
 * lookup here. ALT and WITH are architectural state across entry points. */
#ifndef SNESRECOMP_GSU_OPS_H
#define SNESRECOMP_GSU_OPS_H
#include "snesrecomp/gsu.h"
#include <string.h>

static inline void fx_clear(SrGsu *g) {
    g->src = g->dst = 0;
    g->sfr &= ~(SR_GSU_ALT1 | SR_GSU_ALT2 | SR_GSU_WITH);
}
static inline uint16_t fx_source(const SrGsu *g) { return g->r[g->src]; }
static inline bool fx_a(const SrGsu *g) { return (g->sfr & SR_GSU_ALT1) != 0; }
static inline bool fx_b(const SrGsu *g) { return (g->sfr & SR_GSU_ALT2) != 0; }
static inline bool fx_c(const SrGsu *g) { return (g->sfr & SR_GSU_C) != 0; }
/* Copy the representation to the exact-width two's-complement type.
 * This also lets a byte load sign-extend without a separate XOR and SUB. */
static inline int fx_signed8(uint8_t x) {
    int8_t value;
    memcpy(&value, &x, sizeof value);
    return value;
}
static inline uint16_t fx_operand(const SrGsu *g, unsigned n) {
    return fx_b(g) ? n : g->r[n];
}
static inline void fx_flag(SrGsu *g, unsigned mask, bool set) {
    g->sfr = (g->sfr & ~mask) | (set ? mask : 0);
}
static inline void fx_sz(SrGsu *g, uint16_t value) {
    g->sfr = (g->sfr & ~(SR_GSU_S|SR_GSU_Z)) |
        (!value ? SR_GSU_Z : (value & 0x8000) ? SR_GSU_S : 0);
}
/* A region may contain data accesses and ROM latches. A refused grant,
 * invalid ROM bank, live prefix or pending transfer stays on scalar code,
 * which can stop precisely on the offending instruction. */
static inline bool fx_linear(const SrGsu *g) {
    return !g->jump && !g->src && !g->dst &&
        !(g->sfr & (SR_GSU_WITH | SR_GSU_ALT1 | SR_GSU_ALT2)) &&
        (g->scmr & SR_GSU_RAN) && g->rombr < 0x60 &&
        g->pbr == (g->pc >> 16) && g->r[15] == (uint16_t)(g->pc + 1);
}
static inline void fx_next(SrGsu *g, uint32_t next) {
    g->pc = next;
    g->r[15] = (uint16_t)(next + 1);
}

static inline void fx_sz8(SrGsu *g, uint8_t v) {
    g->sfr = (g->sfr & ~(SR_GSU_S | SR_GSU_Z)) |
        (!v ? SR_GSU_Z : (v & 128) ? SR_GSU_S : 0);
}

/* The largest possible sum is 0x1ffff. Bit 16 is the carry, and
 * bit 15 of both input/result differences is signed overflow. Keep this
 * expression inside the shared sum helpers even under size optimization,
 * so they can remain leaf functions. */
#if defined(__GNUC__) || defined(__clang__)
__attribute__((always_inline))
#endif
static inline unsigned fx_cv(uint16_t x, uint16_t y, uint32_t sum) {
    return (sum >> 16) * SR_GSU_C |
        ((((x ^ sum) & (y ^ sum)) >> 15) & 1u) * SR_GSU_V;
}
static inline uint16_t fx_sum16(SrGsu *g, uint16_t x, uint16_t y, unsigned carry) {
    uint32_t sum = (uint32_t)x + y + carry;
    unsigned flags = fx_cv(x, y, sum);
    flags |= (uint16_t)sum ? ((sum & 0x8000) ? SR_GSU_S : 0) : SR_GSU_Z;
    g->sfr = (g->sfr & ~(SR_GSU_S | SR_GSU_Z | SR_GSU_C | SR_GSU_V)) | flags;
    return (uint16_t)sum;
}
static inline uint16_t fx_sum_cv(SrGsu *g, uint16_t x, uint16_t y, unsigned carry) {
    uint32_t sum = (uint32_t)x + y + carry;
    g->sfr = (g->sfr & ~(SR_GSU_C | SR_GSU_V)) | fx_cv(x, y, sum);
    return (uint16_t)sum;
}
static inline uint16_t fx_sum_c(SrGsu *g, uint16_t x, uint16_t y, unsigned carry) {
    uint32_t sum = (uint32_t)x + y + carry;
    fx_flag(g, SR_GSU_C, sum >> 16);
    return (uint16_t)sum;
}

static inline uint32_t fx_multiply(SrGsu *g, uint16_t src, bool wide) {
    uint32_t p = sr_product16(src, g->r[6]);
    if (wide) g->r[4] = (uint16_t)p;
    return p;
}
static inline uint16_t fx_product(SrGsu *g, uint16_t src, bool wide) {
    uint32_t p = fx_multiply(g, src, wide);
    fx_sz(g, p >> 16);
    fx_flag(g, SR_GSU_C, p & 0x8000);
    return (uint16_t)(p >> 16);
}

static inline uint16_t fx_shift16(SrGsu *g, uint16_t v, unsigned kind) {
    uint16_t result;
    unsigned c = v & 1;
    switch (kind) {
    case 0: result = v >> 1; break;
    case 1: result = (v << 1) | fx_c(g); c = v >> 15; break;
    case 3: result = (v >> 1) | (fx_c(g) << 15); break;
    default: result = ((v >> 1) | (v & 0x8000)) + (kind == 4 && v == 0xffff); break;
    }
    fx_flag(g, SR_GSU_C, c);
    fx_sz(g, result);
    return result;
}

/* The bank and the low 16 address bits do not overlap. A compiled run
 * shares the high bits. Keep byte operations portable to odd host buffers
 * and either host byte order. Reversing the guest lane is local to a word. */
static inline uint8_t *fx_ram_bank(SrGsu *g) {
    return g->ram + ((g->rambr * 65536u) & (g->ram_size - 1u));
}

/* For proven even addresses the high byte immediately follows the low
 * byte. Preserve the byte buffer's aliasing rules with a fixed-size copy.
 * The optional host alignment contract is checked once at board init. */
#if SNESRECOMP_GSU_ALIGNED_RAM && (defined(__GNUC__) || defined(__clang__)) && \
    defined(__BYTE_ORDER__) && defined(__ORDER_LITTLE_ENDIAN__) && \
    __BYTE_ORDER__ == __ORDER_LITTLE_ENDIAN__
#define FX_RAM_HALFWORD 1
#else
#define FX_RAM_HALFWORD 0
#endif
#if defined(__GNUC__) || defined(__clang__)
__attribute__((always_inline))
#endif
static inline uint16_t fx_ram_even_word(const uint8_t *p) {
#if FX_RAM_HALFWORD
    uint16_t v;
    memcpy(&v, __builtin_assume_aligned(p, 2), sizeof v);
    return v;
#else
    return p[0] | ((uint16_t)p[1] << 8);
#endif
}
#if defined(__GNUC__) || defined(__clang__)
__attribute__((always_inline))
#endif
static inline void fx_ram_store_even_word(uint8_t *p, uint16_t v) {
#if FX_RAM_HALFWORD
    memcpy(__builtin_assume_aligned(p, 2), &v, sizeof v);
#else
    p[0] = (uint8_t)v;
    p[1] = (uint8_t)(v >> 8);
#endif
}
#undef FX_RAM_HALFWORD

static inline uint16_t fx_ram_word(const uint8_t *bank, unsigned i) {
    return bank[i] | ((uint16_t)bank[i ^ 1u] << 8);
}
static inline void fx_ram_store_word(uint8_t *bank, unsigned i, uint16_t v) {
    bank[i] = (uint8_t)v;
    bank[i ^ 1u] = (uint8_t)(v >> 8);
}

/* The mask wraps each index in the selected bank. Keep the first
 * store before the second load in case the two streams overlap.
 * Byte lanes work even for an unaligned allocation or an odd index. */
static inline uint32_t fx_ram_read_pair(const uint8_t *bank, unsigned src, unsigned mask) {
    /* Form the packed result directly. Size-oriented compilers may turn
     * calls to the individual word helpers into a second layer of calls. */
    unsigned a = src & mask, b = (src + 2u) & mask;
    return bank[a] | ((uint32_t)bank[a ^ 1u] << 8) |
           ((uint32_t)bank[b] << 16) | ((uint32_t)bank[b ^ 1u] << 24);
}
static inline uint32_t fx_ram_copy_pair(uint8_t *bank, unsigned src, unsigned dst, unsigned mask) {
    unsigned a = src & mask, b = dst & mask;
    uint8_t lo0 = bank[a], hi0 = bank[a ^ 1u];
    bank[b] = lo0;
    bank[b ^ 1u] = hi0;
    a = (src + 2u) & mask;
    b = (dst + 2u) & mask;
    uint8_t lo1 = bank[a], hi1 = bank[a ^ 1u];
    bank[b] = lo1;
    bank[b ^ 1u] = hi1;
    return lo0 | ((uint32_t)hi0 << 8) | ((uint32_t)lo1 << 16) | ((uint32_t)hi1 << 24);
}

/* An odd word swaps byte lanes within its aligned word. */
static inline uint16_t fx_load(SrGsu *g, uint16_t addr, bool byte) {
    g->ramaddr = addr;
    uint32_t i = (addr + g->rambr*65536u) & (g->ram_size-1);
    uint16_t v = g->ram[i];
    if (!byte) v |= g->ram[i^1] << 8;
    return v;
}
static inline void fx_store(SrGsu *g, uint16_t addr, uint16_t value, bool byte) {
    g->ramaddr = addr;
    uint32_t i = (addr + g->rambr*65536u) & (g->ram_size-1);
    g->ram[i] = (uint8_t)value;
    if (!byte) g->ram[i^1] = value >> 8;
}

static inline void fx_put(SrGsu *g, unsigned n, uint16_t v) {
    g->r[n] = v;
    if (n == 14) sr_gsu_latch_rom(g);
    if (n == 15) g->jump = true;
}
static inline void fx_value(SrGsu *g, uint16_t value) {
    fx_sz(g, value);
    fx_put(g, g->dst, value);
}
static inline void fx_byte(SrGsu *g, uint8_t value) {
    fx_sz8(g, value);
    fx_put(g, g->dst, value);
}
static inline void fx_to(SrGsu *g, unsigned n) {
    if (g->sfr & SR_GSU_WITH) {
        fx_put(g, n, fx_source(g));
        fx_clear(g);
    } else g->dst = n;
}
static inline void fx_from(SrGsu *g, unsigned n) {
    if (g->sfr & SR_GSU_WITH) {
        uint16_t v = g->r[n];
        fx_value(g, v);
        fx_flag(g, SR_GSU_V, v & 128);
        fx_clear(g);
    } else g->src = n;
}
static inline void fx_shift_right(SrGsu *g, unsigned fill, bool divide) {
    uint16_t x = fx_source(g);
    fx_flag(g, SR_GSU_C, x & 1);
    fx_value(g, ((x >> 1) | fill) + (divide && x == 0xffff));
}
static inline void fx_rol(SrGsu *g) {
    uint16_t x = fx_source(g);
    fx_value(g, (x << 1) | fx_c(g));
    fx_flag(g, SR_GSU_C, x & 0x8000);
}
static inline void fx_arithmetic(SrGsu *g, unsigned n, bool subtract) {
    uint16_t x = fx_source(g);
    uint16_t y = subtract && fx_a(g) ? g->r[n] : fx_operand(g, n);
    /* Subtraction uses the complemented operand. Carry means no borrow. */
    bool carry = subtract ? (!fx_a(g) || fx_b(g) || fx_c(g)) : (fx_a(g) && fx_c(g));
    if (subtract) y ^= 0xffff;
    uint16_t sum = fx_sum16(g, x, y, carry);
    if (!(subtract && fx_a(g) && fx_b(g))) fx_put(g, g->dst, sum);
}
static inline uint16_t fx_merge_value(uint16_t r7, uint16_t r8) {
    return (r7 & 0xff00) | (r8 >> 8);
}
/* Both bytes contribute independently. In particular Z is a nonzero
 * high-nibble test, so a normal word or byte S/Z update is incorrect. */
static inline void fx_merge_flags(SrGsu *g, uint16_t v, bool sz, bool carry, bool overflow) {
    if (sz) {
        fx_flag(g, SR_GSU_S, v & 0x8080);
        fx_flag(g, SR_GSU_Z, v & 0xf0f0);
    }
    if (carry) fx_flag(g, SR_GSU_C, v & 0xe0e0);
    if (overflow) fx_flag(g, SR_GSU_V, v & 0xc0c0);
}
static inline void fx_merge(SrGsu *g) {
    uint16_t v = fx_merge_value(g->r[7], g->r[8]);
    fx_put(g, g->dst, v);
    fx_merge_flags(g, v, true, true, true);
}
static inline void fx_mult(SrGsu *g, unsigned n) {
    uint8_t a = fx_source(g), b = fx_operand(g, n);
    fx_value(g, fx_a(g) ? a*b : fx_signed8(a)*fx_signed8(b));
}
static inline void fx_fmult(SrGsu *g) {
    uint16_t result = fx_product(g, fx_source(g), fx_a(g));
    fx_put(g, g->dst, result);
}
/* FMULT, optional TO rN, ROL. The emitter retains each scalar entry for
 * short scheduling slices, alternate prefixes and non-linear arrivals. */
static inline uint32_t fx_q15_registers(SrGsu *g, uint16_t src, unsigned dst) {
    uint32_t p = sr_product16(src, g->r[6]);
    g->r[0] = p >> 16;
    g->r[dst] = sr_product_q15(p);
    return p;
}
static inline void fx_q15_value(SrGsu *g, uint16_t src, unsigned dst) {
    uint32_t p = fx_q15_registers(g, src, dst);
    fx_sz(g, g->r[dst]);
    fx_flag(g, SR_GSU_C, p >> 31);
}
static inline void fx_q15(SrGsu *g, unsigned dst, unsigned count) {
    fx_q15_value(g, fx_source(g), dst);
    fx_clear(g);
    g->jump = false; /* Like scalar issue, consume any pending delay slot. */
    g->r[15] += count;
    g->pc += count;
}
static inline void fx_loop(SrGsu *g) {
    fx_sz(g, --g->r[12]);
    if (g->r[12]) fx_put(g, 15, g->r[13]);
}
/* Fuse only complete LOOP/PLOT pairs. An odd final instruction, a
 * pending redirect, a different R13 or a missing grant stays scalar.
 * A dispatch may stop mid-run. PC and R15 then remain at the loop head
 * and its slot, exactly as after a taken LOOP and the delayed PLOT. */
static inline unsigned fx_plot_loop(SrGsu *g, unsigned budget) {
    const uint16_t pc = (uint16_t)g->pc;
    if (budget < 2 || g->jump || g->r[13] != pc ||
        g->pbr != g->pc >> 16 || g->r[15] != (uint16_t)(pc + 1) ||
        !(g->scmr & SR_GSU_RAN)) return 0;
    unsigned count = g->r[12] ? (unsigned)g->r[12] : 65536u;
    if (count > budget / 2u) count = budget / 2u;
    g->r[12] = (uint16_t)(g->r[12] - count);
    fx_sz(g, g->r[12]);
    fx_clear(g);
    sr_gsu_plot_span(g, count);
    if (!g->r[12]) {
        g->pc = (g->pc & 0xff0000u) | (uint16_t)(pc + 2);
        g->r[15] = (uint16_t)(pc + 3);
    }
    return 2u * count;
}

/* A slice can finish anywhere in STW/INC/LOOP/INC. Word transfers swap lanes
 * for an odd address. Use byte stores so alignment and host endian do not
 * matter. Respect 16-bit address wrap even on a board with two RAM banks. */
static inline unsigned fx_fill_loop(SrGsu *g, unsigned budget, unsigned reg) {
    const uint16_t pc = (uint16_t)g->pc;
    if (budget < 4 || g->jump || g->r[13] != pc || g->src || fx_a(g) ||
        g->pbr != g->pc >> 16 || g->r[15] != (uint16_t)(pc + 1) ||
        !(g->scmr & SR_GSU_RAN)) return 0;
    const unsigned remaining = g->r[12] ? (unsigned)g->r[12] : 65536u;
    const unsigned count = remaining < budget / 4u ? remaining : budget / 4u;
    // Count incomplete iterations once, and only when a store is due.
    const unsigned partial = count < remaining ? budget & 3u : 0u;
    const unsigned stores = count + (partial != 0);
    const uint32_t mask = g->ram_size - 1;
    uint8_t *bank = g->ram + ((g->rambr * 65536u) & mask);
    const uint16_t value = g->r[0];
    uint16_t x = g->r[reg];
    /* With identical lanes, even an odd Rn writes consecutive pairs
     * beginning at the aligned address. Split at the earlier of the
     * 16-bit register wrap and the physical mirror. The instruction
     * budget above already excludes any unretired stores. */
    if (stores >= 8 && (uint8_t)value == value >> 8) {
        unsigned size = (mask & 0xffffu) + 1u;
        unsigned first = (x & ~1u) & (size - 1u);
        unsigned bytes = 2u * stores;
        if (bytes >= size) {
            memset(bank, (uint8_t)value, size);
        } else {
            unsigned n = bytes < size - first ? bytes : size - first;
            memset(bank + first, (uint8_t)value, n);
            if (bytes > n) memset(bank, (uint8_t)value, bytes - n);
        }
        x = (uint16_t)(x + bytes);
    } else {
        for (unsigned n = stores; n; --n, x += 2) {
            bank[x & mask] = (uint8_t)value;
            bank[(x ^ 1u) & mask] = (uint8_t)(value >> 8);
        }
    }
    g->ramaddr = (uint16_t)(x - 2);
    if (partial) x = (uint16_t)(g->ramaddr + (partial >= 2));
    g->r[reg] = x;
    g->r[12] = (uint16_t)(g->r[12] - count);
    fx_clear(g);
    fx_sz(g, x);
    if (partial || !g->r[12]) {
        unsigned advance = partial ? partial : 4u;
        fx_next(g, (g->pc & 0xff0000u) | (uint16_t)(pc + advance));
        // LOOP leaves its INC slot prefetched. Only a taken LOOP replaces
        // R15 with the head and sets the pending jump.
        if (partial == 3) fx_loop(g);
    }
    return 4u * count + partial;
}

/* Rejoin at the first INC, LOOP or its delay slot. Only finish a taken
 * lap whose actual continuation is the proved store. Never repeat the
 * previous store. A complete following lap overwrites all intermediate
 * SZ results and the RAM address latch. */
static inline unsigned fx_continue_fill(SrGsu *g, unsigned budget, unsigned reg, unsigned offset) {
    const unsigned prefix = 4u - offset;
    if (budget < prefix + 4u || g->r[13] != (uint16_t)(g->pc - offset))
        return 0;
    if (offset == 3) {
        if (!g->jump || g->r[15] != g->r[13] || g->pbr != (g->pc >> 16) ||
            !(g->scmr & SR_GSU_RAN) || g->rombr >= 0x60) return 0;
        g->jump = false;
        fx_clear(g);
    } else {
        if (g->r[12] == 1 || !fx_linear(g)) return 0;
        --g->r[12];
    }
    g->r[reg] += 1u + (offset == 1);
    fx_next(g, (g->pc & 0xff0000u) | g->r[13]);
    return prefix + fx_fill_loop(g, budget - prefix, reg);
}

/* Older generated programs only recognize the first INC. */
static inline unsigned fx_resume_fill(SrGsu *g, unsigned budget, unsigned reg) {
    return fx_continue_fill(g, budget, reg, 1);
}

static inline void fx_jmp(SrGsu *g, unsigned n) {
    uint16_t dest = g->r[n];
    if (fx_a(g)) {
        g->pbr = dest & 127;
        dest = fx_source(g);
        g->cbr = dest & 0xfff0;
    }
    fx_put(g, 15, dest);
}
static inline void fx_inc(SrGsu *g, unsigned n, int delta) {
    uint16_t v = g->r[n] + delta;
    fx_put(g, n, v);
    fx_sz(g, v);
}
static inline void fx_transfer(SrGsu *g, uint16_t addr, unsigned reg, bool write, bool byte) {
    if (write) fx_store(g, addr, g->r[reg], byte);
    else fx_put(g, reg, fx_load(g, addr, byte));
}
static inline void fx_immediate(SrGsu *g, unsigned n, uint16_t operand, bool short_form) {
    if (fx_a(g) || fx_b(g)) {
        fx_transfer(g, short_form ? operand*2 : operand, n, !fx_a(g), false);
    } else fx_put(g, n, short_form ? fx_signed8(operand) : operand);
}
static inline void fx_getb(SrGsu *g) {
    uint16_t v = g->romdr;
    if (fx_a(g)) v = fx_b(g) ? fx_signed8(v) : (v << 8) | (fx_source(g) & 255);
    else if (fx_b(g)) v |= fx_source(g) & 0xff00;
    fx_put(g, g->dst, v);
}
static inline void fx_getc(SrGsu *g) {
    if (!fx_b(g)) sr_gsu_color(g, g->romdr);
    else if (fx_a(g)) g->rombr = fx_source(g) & 127;
    else g->rambr = fx_source(g) & 1;
}

/* The opcode in the branch delay slot is already prefetched. Only its
 * operand bytes are read from the taken target in this exceptional path. */
static inline uint16_t fx_literal(SrGsu *g, unsigned bytes) {
    uint16_t value = 0;
    for (unsigned i = 0; i < bytes; ++i) {
        uint16_t a = g->r[15] + i;
        uint32_t offset = g->pbr < 64 ? g->pbr*32768u + (a & 32767)
                                      : g->pbr*65536u + a;
        value |= g->read(g->context, offset & (g->program->rom_size-1)) << (8*i);
    }
    return value;
}
#endif
