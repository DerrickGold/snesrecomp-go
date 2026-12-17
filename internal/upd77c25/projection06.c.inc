/* DSP-1 project (06). Coordinates use split 32-bit words. The matrix,
 * displacement and projection distance come from the previous camera command.
 * Count DSP cycles algebraically, including the normalization loops.
 * A pair (m,e) means signed m times 2^(signed e - 15). The unsigned
 * fields preserve the 16-bit wrap of the DSP's intermediate registers. */
typedef struct { uint16_t m, e; } SrDsp1Float;

/* Ports can group the projection and its shared arithmetic in fast
 * executable memory. The arithmetic is the same in either location. */
#ifndef SNESRECOMP_HOT_DSP1_PROJECTION
#ifdef SNESRECOMP_HOT_DSP1_MATH
/* A port with less fast memory can place the arithmetic without also
 * placing the independent scalar input/output adapter. */
#define SNESRECOMP_HOT_DSP1_PROJECTION(name) SNESRECOMP_HOT_DSP1_MATH(name)
#else
#define SNESRECOMP_HOT_DSP1_PROJECTION(name)
#endif
#endif

static inline uint16_t sr_dsp1_mul(uint16_t x, uint16_t y) {
    /* Only bits 15..30 survive the doubled product's high-word read.
     * Shift once, keeping the unsigned wrap at -32768 times -32768. */
    return (uint16_t)((uint32_t)((int32_t)(int16_t)x * (int32_t)(int16_t)y) >> 15);
}

static inline unsigned sr_dsp1_shift(uint16_t v) {
#if defined(__GNUC__) || defined(__clang__)
    /* The first change between adjacent bits ends the sign run. */
    unsigned changes = (uint16_t)(v ^ ((unsigned)v << 1));
    return (unsigned)__builtin_clz(changes | 1u) - 16u;
#else
    unsigned n = 0;
    while (n < 15 && !((v ^ (v << 1)) & 0x8000u)) {
        v = (uint16_t)(v << 1);
        ++n;
    }
    return n;
#endif
}

static inline SrDsp1Float sr_dsp1_norm(uint16_t v, uint16_t e, unsigned *cycles) {
    SrDsp1Float result = {0, 0};
    *cycles += 4;
    if (v) {
        unsigned n = sr_dsp1_shift(v);
        result.m = (uint16_t)((uint32_t)v << n);
        result.e = (uint16_t)(e - n);
        *cycles += 3 + 2 * n;
    }
    return result;
}

/* The DSP normalizes the two halves separately. Counting redundant
 * sign bits of the entire value gives the same exponent. For n < 15
 * the low part normally contributes floor(lo / 2^(16-n)). Only n == 4
 * differs: this image has 1 in scale slot 60 instead of 16, so all four
 * low bits of the result must be cleared. */
#if defined(__GNUC__) || defined(__clang__)
__attribute__((noinline))
#endif
SNESRECOMP_HOT_DSP1_PROJECTION(sr_dsp1_wide)
static SrDsp1Float sr_dsp1_wide(uint32_t value, unsigned *cycles) {
    uint32_t sign = value >> 31;
    uint32_t bits = (value ^ (value << 1)) | 1u;
#if defined(__GNUC__) || defined(__clang__)
    unsigned n = (unsigned)__builtin_clz(bits);
#else
    unsigned n = 0;
    while (!(bits >> 31)) {
        bits <<= 1;
        ++n;
    }
#endif
    unsigned cost = 22 + 2 * n;
    if (n >= 15) {
        /* The high word was all sign bits. The DSP has separate exits
         * for an opposite low sign, a zero, or a normalized low word. */
        cost = 8 - 2 * sign;
        cost += n == 15 ? 2 : value ? 2 * n - 25 : 4;
    }
    *cycles += cost;
    unsigned m = (value << n) >> 16;
    if (n == 4) m &= ~15u;
    SrDsp1Float result = {(uint16_t)m, (uint16_t)(31 - n)};
    return result;
}

static inline uint32_t sr_dsp1_expand(uint16_t m, uint16_t e, unsigned *cycles) {
    SrDsp1Float f = sr_dsp1_norm(m, e, cycles);
    int d = (int16_t)(f.e - 15);
    /* The shared exponent is in [1,32]. Normalization subtracts at
     * most 15, so d is in [-29,17] and both table indices are bounded. */
    if (d > 0) {
        /* At this shift the sign word multiplied by the scale table
         * overflows the representable negative range before the low
         * word is added. The firmware clips only this case. */
        if (d == 16 && (f.m & 0x8000u)) {
            *cycles += 26;
            return 0x80010000u;
        }
        *cycles += 27 + 4 * (f.m >> 15);
        return sr_upd77c25_product(f.m, kData[65 - d]);
    }
    *cycles += d ? 12 : 7 + (f.m >> 15);
    if (d) f.m = sr_dsp1_mul(f.m, kData[49 + d]);
    return (uint32_t)(int32_t)(int16_t)f.m;
}

/* The stand-alone reciprocal command exposes intermediate multiplier
 * state at its next wait. Most callers only need the numeric pair. */
static inline SrDsp1Float sr_dsp1_reciprocal(SrDsp1Float f, unsigned *cycles,
                                             SrUpd77c25State *out) {
    if (!f.m) {
        f.m = 0x7fff;
        f.e = 47;
        *cycles += 5;
        return f;
    }
    unsigned neg = f.m >> 15;
    uint16_t abs_m = neg ? (uint16_t)(0u - f.m) : f.m;
    *cycles += 24 + 4 * neg + (abs_m == 0x8000u);
    if (abs_m == 0x8000u) abs_m = 0x7fff;
    /* The nonzero normalized magnitude is in [0x4000,0x7fff] here.
     * Refine the table seed twice, rounding each multiply separately. */
    uint16_t index = (uint16_t)((abs_m >> 7) - 27);
    uint16_t v = kData[index];
    if (out) {
        out->tr = 0x8000;
        out->trb = abs_m;
        out->rp = index;
        uint16_t b = (uint16_t)~f.e;
        out->flag_b = sr_upd77c25_logical_flags(b, 0);
        b = sr_upd77c25_add(b, 1, 0, &out->flag_b);
        (void)sr_upd77c25_add(b, 1, 0, &out->flag_b);
    }
    for (int i = 0; i < 2; ++i) {
        uint16_t correction = (uint16_t)(0x8000u - sr_dsp1_mul(abs_m, v));
        if (out && i == 1) {
            out->k = correction;
            out->l = v;
            out->product = sr_upd77c25_product(correction, v);
        }
        uint16_t half = sr_dsp1_mul(correction, v);
        v = (uint16_t)(half << 1);
        if ((v ^ half) & 0x8000u) {
            v = 0x7fff;
            *cycles += 1;
        }
    }
    f.m = neg ? (uint16_t)(0u - v) : v;
    f.e = (uint16_t)(1 - f.e);
    return f;
}

static inline SrDsp1Float sr_dsp1_inverse(SrDsp1Float f, unsigned *cycles) {
    return sr_dsp1_reciprocal(f, cycles, 0);
}

/* Only the final output leaves its multiplier and flag state live. */
/* Share normalization, rounding and saturation across all three outputs
 * and the geometry commands. Only the last output publishes ALU state. */
#if defined(__GNUC__) || defined(__clang__)
__attribute__((noinline))
#endif
SNESRECOMP_HOT_DSP1_PROJECTION(sr_dsp1_clip)
static uint16_t sr_dsp1_clip(uint16_t value, uint16_t e,
    unsigned *cycles, SrUpd77c25State *out, uint16_t saved_k) {
    SrDsp1Float f = sr_dsp1_norm(value, e, cycles);
    int d = (int16_t)(f.e - 15);
    *cycles += d ? 9 : 6;
    if (d < 0) {
        unsigned rp = (49 + d) & 1023;
        uint16_t l = kData[rp];
        uint32_t product = sr_upd77c25_product(f.m, l);
        uint16_t v = (uint16_t)(product >> 16);
        if (out) {
            out->rp = (uint16_t)rp;
            out->k = f.m;
            out->l = l;
            out->product = product;
            out->flag_a = v == 0 ? SR_UPD77C25_FLAG_Z : v & 0x8000 ? SR_UPD77C25_FLAG_S0 : 0;
        }
        return v;
    }
    if (out) {
        uint8_t flags = 0;
        (void)sr_upd77c25_add(f.m, f.m, 0, &flags);
        out->flag_a = d ? sr_upd77c25_logical_flags(f.m, 0) : flags;
        out->rp = 15;
        out->k = saved_k;
        out->l = f.m;
        out->product = sr_upd77c25_product(out->k, out->l);
    }
    return d ? (f.m & 0x8000u ? 0x8001u : 0x7fffu) : f.m;
}

static inline uint16_t sr_dsp1_align(SrDsp1Float f, unsigned common) {
    return sr_dsp1_mul((uint16_t)((int16_t)f.m >> 1), kData[49 + common - f.e]);
}

static inline uint16_t sr_dsp1_dot(const uint16_t *p, int16_t x, int16_t y, int16_t z) {
    return (uint16_t)(((uint32_t)(x * (int16_t)p[32]) >> 15) +
                      ((uint32_t)(y * (int16_t)p[16]) >> 15) +
                      ((uint32_t)(z * (int16_t)p[0]) >> 15));
}

static inline uint32_t sr_dsp1_coord(const uint16_t *ram, unsigned at) {
    return ((uint32_t)ram[at ^ 0x80] << 16) | ram[at];
}

#if defined(__GNUC__) || defined(__clang__)
__attribute__((noinline))
#endif
SNESRECOMP_HOT_DSP1_PROJECTION(NativePhase3ac)
static void NativePhase3ac(SrUpd77c25State *s) {
    uint16_t *r = s->ram;
    /* $3ac through $413, excluding the conditional saturation at $3f5.
     * Each helper adds its own execution cost, including nested calls. */
    unsigned cycles = 103;
    r[s->dp] = s->dr;
    r[s->dp ^ 0x80] = (uint16_t)(s->acc_a | sr_dsp1_mul(s->dr, s->l));

    /* Subtract the eye, then align all coordinates to a shared exponent. */
    unsigned at = s->dp ^ 0x20;
    unsigned eye = (at & 0xf0) | ((at - 1) & 15);
    SrDsp1Float x = sr_dsp1_wide(sr_dsp1_coord(r, at) - sr_dsp1_coord(r, eye), &cycles);
    SrDsp1Float y = sr_dsp1_wide(sr_dsp1_coord(r, 0xac) - sr_dsp1_coord(r, 0xab), &cycles);
    SrDsp1Float z = sr_dsp1_wide(sr_dsp1_coord(r, 0x9c) - sr_dsp1_coord(r, 0x9b), &cycles);
    unsigned common = x.e > y.e ? x.e : y.e;
    cycles += 27 + (x.e >= y.e && common < z.e);
    if (z.e > common) common = z.e;
    const uint16_t e = (uint16_t)(common + 1);
    r[0xf6] = r[0xf5] = r[0xf4] = r[0xf3] = r[0xf2] = e;
    int16_t vx = (int16_t)sr_dsp1_align(x, common);
    int16_t vy = (int16_t)sr_dsp1_align(y, common);
    int16_t vz = (int16_t)sr_dsp1_align(z, common);
    r[0x76] = (uint16_t)vx;
    r[0x75] = (uint16_t)vy;
    r[0x74] = (uint16_t)vz;
    /* Each Q15 product is truncated before summing. */
    r[0x73] = sr_dsp1_dot(r + 0x5c, vx, vy, vz);
    r[0x72] = sr_dsp1_dot(r + 0x5b, vx, vy, vz);
    uint16_t vz_camera = sr_dsp1_dot(r + 0x5a, vx, vy, vz);
    uint32_t depth = sr_dsp1_expand((uint16_t)(0u - vz_camera), (uint16_t)e, &cycles);
    uint32_t offset = sr_dsp1_coord(r, 0xce);
    /* On signed overflow the chip saturates just the high word. */
    uint32_t sum = depth + offset;
    if ((~(depth ^ offset) & (depth ^ sum)) >> 31) {
        ++cycles;
        sum = (sum & 0xffffu) | ((sum >> 31) ? 0x7fff0000u : 0x80000000u);
    }
    SrDsp1Float distance = sr_dsp1_wide(sum, &cycles);
    SrDsp1Float inv = sr_dsp1_inverse(distance, &cycles);
    r[0xf1] = inv.e;
    ++cycles;
    SrDsp1Float lens = sr_dsp1_norm(r[0xce], 15, &cycles);
    s->tr = sr_dsp1_mul(inv.m, lens.m);
    s->trb = (uint16_t)(lens.e + inv.e);
    /* Host reads return horizontal, vertical, then scale. */
    r[0x71] = sr_dsp1_clip(s->tr, (uint16_t)(s->trb + 8), &cycles, 0, 0);
    r[0x72] = sr_dsp1_clip(sr_dsp1_mul(s->tr, r[0x72]), (uint16_t)(s->trb + e), &cycles, 0, 0);
    s->dr = sr_dsp1_clip(sr_dsp1_mul(s->tr, r[0x73]), (uint16_t)(s->trb + e), &cycles, s, r[0x73]);

    /* Publish the first result and the exact state at the next host wait. */
    s->acc_a = s->dr;
    s->acc_b = 0;
    s->flag_b = SR_UPD77C25_FLAG_Z;
    s->sr = (uint16_t)((s->sr | SR_UPD77C25_SR_RQM) & ~SR_UPD77C25_SR_DRS);
    s->pc = 0x414;
    s->dp = 0x72;
    s->sp &= 3;
    s->stack[s->sp] = 0x412;
    s->stack[(s->sp + 1) & 3] = 0x078;
    s->cycles += cycles;
}
