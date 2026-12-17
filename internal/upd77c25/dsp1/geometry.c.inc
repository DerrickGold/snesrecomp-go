/* Camera setup. Store the two orientation matrices as Q15, preserving
 * their in-place layout for subsequent projection, raster and target calls. */
static void sr_dsp1_azimuth(SrDsp1Chip *s) {
    uint16_t *r = s->ram;
    unsigned clocks = 4 + 16;
    unsigned u = s->acc_b & 255, v = sr_dsp1_index(u, -1), w = sr_dsp1_index(u, -2);
    r[0] = s->acc_b;
    s->dp = 0;
    sr_dsp1_sincos(s, s->dr, &clocks);
    sr_dsp1_return(s, 0x28c);
    sr_dsp1_nested(s, 0x17b);
    uint16_t c = s->acc_a, sn = s->acc_b;
    s->tr = sn;
    clocks += sn == 0x8000;
    r[u] = c;
    r[v] = sn == 0x8000 ? 0x7fff : (uint16_t)-sn;
    r[w] = r[w ^ 0x10] = 0;
    r[v ^ 0x10] = c;
    r[u ^ 0x10] = sn;
    r[u ^ 0x20] = r[v ^ 0x20] = 0;
    r[w ^ 0x20] = 0x7fff;
    s->dp = (uint8_t)w;
    s->acc_b = 0x76;
    s->flag_b = SR_UPD77C25_FLAG_Z;
    sr_dsp1_latch(s, 0x28d, s->dr, clocks);
}

/* The reciprocal seed's input magnitude survives in the temporary
 * register until the next nonzero inverse or angle calculation. */
static inline SrDsp1Float sr_dsp1_divisor(SrDsp1Chip *s, uint16_t m, uint16_t e,
                                          unsigned *clocks) {
    SrDsp1Float f = sr_dsp1_norm(m, e, clocks);
    if (f.m) s->trb = f.m == 0x8000 ? 0x7fff : f.m & 0x8000 ? (uint16_t)-f.m : f.m;
    return sr_dsp1_inverse(f, clocks);
}

#ifdef SNESRECOMP_HOT_DSP1_COMMAND
SNESRECOMP_HOT_DSP1_COMMAND(sr_dsp1_camera)
#endif
static void sr_dsp1_camera(SrDsp1Chip *s) {
    /* Main calculation, elevation setup and two normalizations from exponent 15. */
    unsigned clocks = 188 + 18 + 2;
    uint16_t *r = s->ram;
    unsigned u = s->acc_b & 255, v = sr_dsp1_index(u, -1), w = sr_dsp1_index(u, -2);
    r[u] = 0x7fff;
    r[u ^ 0x10] = r[u ^ 0x20] = r[v] = r[w] = 0;
    r[0] = v ^ 0x10;
    s->dp = 0;
    sr_dsp1_sincos(s, s->dr, &clocks);
    uint16_t c = s->acc_a, sn = s->acc_b;
    clocks += sn == 0x8000;
    r[v ^ 0x10] = c;
    r[v ^ 0x20] = sn == 0x8000 ? 0x7fff : (uint16_t)-sn;
    r[w ^ 0x10] = sn;
    r[w ^ 0x20] = c;
    r[0x49] = sn;
    for (unsigned row = 0x50; row <= 0x70; row += 16) {
        for (unsigned j = 0; j < 3; ++j) {
            r[row + 12 - j] = sr_dsp1_dot(r + 0x56 - j, (int16_t)r[row + 15],
                                           (int16_t)r[row + 14], (int16_t)r[row + 13]);
        }
    }

    /* Focal point and eye in split low/high words. */
    for (unsigned axis = 0; axis < 3; ++axis) {
        unsigned p = 0x3a - 16 * axis;
        uint16_t direction = r[p | 0x40];
        uint16_t focus = (uint16_t)(r[p] + sr_dsp1_mul(direction, r[0xcf]));
        uint16_t eye = (uint16_t)(focus - sr_dsp1_mul(direction, r[0xce]));
        r[p + 0x80] = focus;
        r[p + 0x81] = eye;
        r[p] = focus & 0x8000 ? 0xffff : 0;
        r[p + 1] = eye & 0x8000 ? 0xffff : 0;
    }
    SrDsp1Float height = sr_dsp1_norm(r[0x9a], 15, &clocks);
    r[0x4c] = height.m;
    r[0xcc] = height.e;

    /* Bound the zenith using camera height, then correct the projection
     * plane using the chip's two fixed-point polynomials. */
    SrDsp1Float inverse = sr_dsp1_divisor(s, 0x1200 + height.e, (uint16_t)-11, &clocks);
    uint16_t limit = sr_dsp1_clip(inverse.m, inverse.e, &clocks, 0, 0);
    uint16_t sign = s->dr & 0x8000 ? 0x7fff : 0x8000;
    uint16_t excess = (uint16_t)(-sr_dsp1_mul(s->dr, sign) - limit);
    uint16_t angle = s->dr;
    r[0x40] = 0;
    if (!(excess & 0x8000)) {
        angle = (uint16_t)-sr_dsp1_mul(limit, sign);
        r[0x40] = (uint16_t)((sr_dsp1_mul(excess, sign) << 2) | 3);
    }
    sr_dsp1_sincos(s, angle, &clocks);
    c = s->acc_a;
    r[0x48] = c;
    r[0xc9] = s->acc_b;
    inverse = sr_dsp1_divisor(s, c, 0, &clocks);
    r[0x4a] = inverse.m;
    r[0xca] = inverse.e;
    uint16_t d = r[0x40];
    uint16_t slope = (uint16_t)(kData[0x329] + sr_dsp1_mul(d, sr_dsp1_mul(d, kData[0x32a])));
    r[0x0c] = (uint16_t)-sr_dsp1_mul(r[0xce], sr_dsp1_mul(d, slope));
    uint16_t square = sr_dsp1_mul(d, d);
    uint16_t bend = (uint16_t)(kData[0x327] + sr_dsp1_mul(square, kData[0x326]));
    uint16_t adjusted = (uint16_t)(c + sr_dsp1_mul(c, sr_dsp1_mul(square, bend)));
    r[0xc8] = sr_dsp1_mul(r[0xce], adjusted);
    inverse = sr_dsp1_divisor(s, adjusted, 0, &clocks);
    r[0x4b] = inverse.m;
    r[0xcb] = inverse.e;

    inverse = sr_dsp1_divisor(s, r[0xc9], (uint16_t)-15, &clocks);
    SrDsp1Float plane = sr_dsp1_norm(r[0xc8], inverse.e, &clocks);
    s->tr = sr_dsp1_clip((uint16_t)-sr_dsp1_mul(inverse.m, plane.m), plane.e, &clocks, 0, 0);
    height = sr_dsp1_norm(r[0x9a], 15, &clocks);
    sr_dsp1_result(s, sr_dsp1_mul(height.m, r[0x4a]), height.e + r[0xca], r[0x4a], &clocks);
    sr_dsp1_return(s, 0x34a);
    sr_dsp1_nested(s, 0x078);
    s->dp = 0x4b;
    sr_dsp1_latch(s, 0x34c, r[0x0c], clocks);
}

/* Attitude matrices use three adjacent columns in each of three rows.
 * Keep the order of the in-place updates, including for the aliases whose
 * base column crosses the end of a 16-word row. */
static void sr_dsp1_attitude(SrDsp1Chip *s) {
    uint16_t *r = s->ram;
    unsigned clocks = 0x488 - 0x45b;
    r[s->dp] = (uint16_t)(s->acc_b + (s->product >> 16));
    unsigned slot = (s->dp ^ 0xf0) & 0xf0;
    s->dp = (uint8_t)slot;
    sr_dsp1_sincos(s, s->dr, &clocks);
    uint16_t sy = s->acc_b, cy = s->acc_a;
    unsigned col = r[slot] & 255u;
    unsigned mid = sr_dsp1_index(col, -1), end = sr_dsp1_index(col, -2);
    uint16_t scale = r[col | 0x40], x = r[mid];
    r[col ^ 0x10] = sr_dsp1_mul(scale, sy);
    uint16_t y = r[mid ^ 0x10];
    r[mid ^ 0x10] = sr_dsp1_mul(x, sy);
    r[end ^ 0x10] = sr_dsp1_mul(y, sy);
    x = r[mid];
    r[end ^ 0x20] = sr_dsp1_mul(y, cy);
    scale = r[col];
    r[mid ^ 0x20] = sr_dsp1_mul(x, cy);
    uint16_t angle = r[col ^ 0x20];
    r[col ^ 0x20] = sr_dsp1_mul(scale, cy);

    slot = (col ^ 0xf0) & 0xf0;
    s->dp = (uint8_t)slot;
    sr_dsp1_sincos(s, angle, &clocks);
    sr_dsp1_return(s, 0x46f);
    uint16_t sx = s->acc_b, cx = s->acc_a;
    col = r[slot] & 255u;
    mid = sr_dsp1_index(col, -1);
    end = sr_dsp1_index(col, -2);
    x = r[mid];
    r[col] = sr_dsp1_mul(r[col | 0x40], cx);
    r[mid] = (uint16_t)-sr_dsp1_mul(x, cx);
    y = r[end ^ 0x20];
    r[end ^ 0x10] = (uint16_t)-sr_dsp1_mul(r[end ^ 0x10], cx);
    x = r[end | 0x40];
    r[end ^ 0x20] = sr_dsp1_mul(y, cx);
    r[end] = sr_dsp1_mul(x, sx);

    /* Compose the two remaining pairs. The final sum can inherit an
     * overflow bit from its predecessor across the accumulator load. */
    uint16_t v = r[mid ^ 0x20], w = r[col ^ 0x10];
    s->flag_a = SR_UPD77C25_FLAG_Z;
    r[mid ^ 0x20] = sr_upd77c25_add(sr_dsp1_mul(v, sx), w, 0, &s->flag_a);
    r[col ^ 0x10] = (uint16_t)(v + sr_dsp1_mul(w, sx));
    v = r[mid ^ 0x10];
    w = r[col ^ 0x20];
    s->acc_a = sr_upd77c25_add((uint16_t)-sr_dsp1_mul(v, sx), w, 0, &s->flag_a);
    s->flag_b = SR_UPD77C25_FLAG_Z;
    s->dp = (uint8_t)(col ^ 0x20);
    sr_dsp1_product(s, w, sx);
    r[mid ^ 0x10] = s->acc_a;
    r[col ^ 0x20] = sr_upd77c25_subtract(v, (uint16_t)(s->product >> 16), 0, &s->flag_b);
    sr_dsp1_ready(s, clocks);
}

/* The objective and subjective transforms traverse the same matrix in
 * opposite orientations. Their first and second results overlap the
 * following dot product at the byte port. */
static inline unsigned sr_dsp1_axis(unsigned p, int across, unsigned flip) {
    return across ? sr_dsp1_index(p, -1) : p ^ flip;
}

static void sr_dsp1_transform(SrDsp1Chip *s) {
    unsigned p = s->dp;
    int across = s->pc < 0x4a5;
    unsigned stage = s->pc - (across ? 0x48b : 0x4a5);
    uint16_t *r = s->ram;
    uint16_t x = s->dr, hi = s->product >> 16;
    if (!stage) {
        s->acc_a = x;
        p = kData[s->rp & 1023] & 255u;
        sr_dsp1_product(s, r[p | 0x40], x);
        s->dp = (uint8_t)sr_dsp1_axis(p, across, 0x10);
        sr_dsp1_latch(s, s->pc + 4, x, 4);
    } else if (stage == 4) {
        s->tr = x;
        s->acc_b = sr_upd77c25_add(s->acc_b, hi, 0, &s->flag_b);
        sr_dsp1_product(s, r[p | 0x40], x);
        s->dp = (uint8_t)sr_dsp1_axis(p, across, 0x30);
        sr_dsp1_latch(s, s->pc + 3, x, 3);
    } else if (stage == 7) {
        s->trb = x;
        uint16_t first = (uint16_t)(s->acc_b + hi + sr_dsp1_mul(r[p | 0x40], x));
        p = sr_dsp1_axis(p, !across, 0x10);
        uint16_t z = sr_dsp1_mul(r[p], x);
        p = across ? sr_dsp1_index(p, 1) : p ^ 0x30;
        uint16_t y = sr_dsp1_mul(r[p | 0x40], s->tr);
        p = across ? sr_dsp1_index(p, 1) : p ^ 0x10;
        uint16_t last = sr_dsp1_mul(r[p | 0x40], s->acc_a);
        p = sr_dsp1_axis(p, !across, 0x30);
        s->flag_b = SR_UPD77C25_FLAG_Z;
        uint16_t sum = sr_upd77c25_add(z, y, 0, &s->flag_b);
        s->acc_b = sr_upd77c25_add(sum, last, 0, &s->flag_b);
        sr_dsp1_product(s, r[p], s->acc_a);
        s->dp = (uint8_t)sr_dsp1_axis(p, across, 0x10);
        sr_dsp1_latch(s, s->pc + 8, first, 8);
    } else {
        uint16_t second = s->acc_b;
        uint16_t y = sr_dsp1_mul(r[p | 0x40], s->tr);
        p = sr_dsp1_axis(p, across, 0x30);
        sr_dsp1_product(s, r[p | 0x40], s->trb);
        s->flag_b = SR_UPD77C25_FLAG_Z;
        uint16_t sum = sr_upd77c25_add(hi, y, 0, &s->flag_b);
        s->acc_b = sr_upd77c25_add(sum, s->product >> 16, 0, &s->flag_b);
        s->dp = (uint8_t)p;
        sr_dsp1_latch(s, s->pc + 5, second, 5);
    }
}

/* Compute the two perspective scales for a single raster row. A read
 * of the fourth coefficient continues the stream. A different data word
 * terminates it and returns the chip to its command port. */
static void sr_dsp1_raster(SrDsp1Chip *s, unsigned clocks) {
    uint16_t *r = s->ram;
    uint16_t line = r[9]++;
    uint16_t distance = (uint16_t)((s->acc_a | sr_dsp1_mul(line, r[0x49])) + r[0xc8]);
    SrDsp1Float inv = sr_dsp1_inverse(sr_dsp1_norm(distance, 7, &clocks), &clocks);
    s->tr = sr_dsp1_mul(inv.m, r[0x4c]);
    s->trb = (uint16_t)(inv.e + r[0xcc]);
    uint16_t h = sr_dsp1_clip(s->tr, s->trb, &clocks, 0, 0);
    uint16_t v = sr_dsp1_clip(sr_dsp1_mul(s->tr, r[0x4b]), s->trb + r[0xcb], &clocks, s, r[0x4b]);
    r[0x3f] = r[0x2f] = h;
    r[0x3e] = r[0x2e] = v;
    sr_dsp1_return(s, 0x37b);
    sr_dsp1_nested(s, 0x078);
    s->dp = 0x2e;
    s->acc_a = 0;
    s->flag_a = SR_UPD77C25_FLAG_Z;
    uint16_t first = sr_dsp1_mul(h, r[0x7f]);
    s->acc_b = sr_dsp1_mul(v, r[0x7e]);
    sr_dsp1_product(s, r[0x6f], h);
    if (r[0x46] & 15) {
        s->flag_b = SR_UPD77C25_FLAG_Z;
        (void)sr_upd77c25_add(0, s->acc_b, 0, &s->flag_b);
        s->sr = 1;
        sr_dsp1_latch(s, 0x398, first, clocks + 35);
    } else {
        s->flag_b = sr_dsp1_flags(s->acc_b);
        sr_dsp1_latch(s, 0x386, first, clocks + 34);
    }
}

/* Four complete, sequential data reads at the verified matrix wait.
 * The fourth host read always leaves DR equal to B, selecting the next
 * raster row. A single-word stream ($398) has a different protocol.
 * Byte stores preserve guest byte order and the order of aliased writes. */
static int sr_dsp1_raster_stream(SrDsp1Chip *s, uint8_t *ab, uint8_t *cd, unsigned rows) {
    if (!rows || s->stalled || s->pc != 0x386 || s->sr != SR_UPD77C25_SR_RQM ||
        (s->ram[0x46] & 15) != 0 || s->dp != 0x2e || s->acc_a != 0)
        return -1;
    uint16_t last;
    do {
        const uint16_t c = (uint16_t)(s->product >> 16);
        sr_dsp1_product(s, s->ram[0x6e], s->ram[0x2e]);
        last = (uint16_t)(s->product >> 16);
        ab[0] = (uint8_t)s->dr; ab[1] = (uint8_t)(s->dr >> 8);
        ab[2] = (uint8_t)s->acc_b; ab[3] = (uint8_t)(s->acc_b >> 8);
        cd[0] = (uint8_t)c; cd[1] = (uint8_t)(c >> 8);
        cd[2] = (uint8_t)last; cd[3] = (uint8_t)(last >> 8);
        ab += 4;
        cd += 4;
        /* $386 -> $389 -> $38c -> $38e, then the ordinary math including
         * the extra prefetched row, even on the final iteration. */
        s->sr = 0;
        s->acc_b = 0;
        s->flag_a = s->flag_b = SR_UPD77C25_FLAG_Z;
        sr_dsp1_raster(s, 3 + 3 + 2 + 3);
    } while (--rows);
    return last;
}

/* Map a screen point back onto the ground plane, sharing the camera's
 * cached coefficients and distance representation. */
static void sr_dsp1_target(SrDsp1Chip *s) {
    uint16_t *r = s->ram;
    unsigned clocks = 0x444 - 0x41d;
    unsigned p = s->dp, q = sr_dsp1_index(p, 1);
    r[p] = (uint16_t)(s->acc_a + s->product);
    uint16_t gradient = r[q ^ 0x40];
    r[q] = (uint16_t)sr_upd77c25_product(s->k, s->dr);
    uint16_t distance = (uint16_t)(sr_dsp1_mul(gradient, s->dr) + r[p ^ 0xc0]);
    SrDsp1Float inv = sr_dsp1_inverse(sr_dsp1_norm(distance, 8, &clocks), &clocks);
    uint16_t scale = sr_dsp1_mul(inv.m, r[0x4c]);
    uint16_t power = (uint16_t)(inv.e + r[0xcc]);
    uint16_t h = sr_dsp1_clip(scale, power, &clocks, 0, 0);
    uint16_t v = sr_dsp1_clip(sr_dsp1_mul(scale, r[0x4a]), power + r[0xca], &clocks, s, r[0x4a]);
    sr_dsp1_return(s, 0x433);
    sr_dsp1_nested(s, 0x078);
    s->tr = sr_dsp1_mul(h, r[8]);
    s->trb = sr_dsp1_mul(v, r[9]);
    uint16_t first = (uint16_t)(r[0xb9] + sr_dsp1_mul(s->tr, r[0x7f]) + sr_dsp1_mul(s->trb, r[0x7e]));
    s->flag_b = SR_UPD77C25_FLAG_Z;
    uint16_t second = sr_upd77c25_subtract(r[0xa9], sr_dsp1_mul(s->tr, r[0x6f]), 0, &s->flag_b);
    sr_dsp1_product(s, r[0x6e], s->trb);
    s->acc_b = sr_upd77c25_add(second, s->product >> 16, 0, &s->flag_b);
    s->acc_a = 0;
    s->flag_a = SR_UPD77C25_FLAG_Z;
    s->dp = 0x6e;
    sr_dsp1_latch(s, 0x444, first, clocks);
}

/* Gyroscope update. Rotate the two rates, then form both the sum and
 * the difference at full precision for the secant and tangent terms. */
static void sr_dsp1_gyro(SrDsp1Chip *s) {
    uint16_t *r = s->ram;
    unsigned clocks = 0x234 - 0x208;
    r[s->dp] = s->dr;
    s->dp ^= 0x40;
    sr_dsp1_sincos(s, s->acc_a, &clocks);
    r[s->dp] = s->acc_b;
    SrDsp1Float sec = sr_dsp1_inverse(sr_dsp1_norm(s->acc_a, 16, &clocks), &clocks);
    r[0x40] = sec.m;
    SrDsp1Float sn = sr_dsp1_norm(r[0], sec.e, &clocks);
    r[0] = sec.e;
    r[0x10] = sn.e;
    r[0x50] = sr_dsp1_mul(sn.m, sec.m);

    s->dp = 0x40;
    sr_dsp1_sincos(s, r[0xd0], &clocks);
    uint16_t cosine = s->acc_a, sine = s->acc_b;
    uint16_t u = r[0x41], v = r[0x42];
    r[0xe0] = (uint16_t)(r[0xe0] + sr_dsp1_mul(u, sine) + sr_dsp1_mul(v, cosine));
    uint32_t x = sr_upd77c25_product(u, cosine);
    uint32_t y = sr_upd77c25_product(v, sine);
    r[2] = (uint16_t)x;
    r[1] = (uint16_t)(x + y);
    s->tr = (uint16_t)(x >> 16);
    s->trb = (uint16_t)((x + y) >> 16);
    SrDsp1Float diff = sr_dsp1_wide(x - y, &clocks);
    r[0xf0] = (uint16_t)(r[0xf0] + sr_dsp1_clip(sr_dsp1_mul(sec.m, diff.m),
                                                sec.e + diff.e, &clocks, 0, 0));
    SrDsp1Float sum = sr_dsp1_wide(x + y, &clocks);
    sr_dsp1_result(s, (uint16_t)-sr_dsp1_mul(r[0x50], sum.m), sn.e + sum.e, r[0x50], &clocks);
    sr_dsp1_return(s, 0x234);
    sr_dsp1_nested(s, 0x078);
    sr_dsp1_latch(s, 0x234, s->dr, clocks);
}
