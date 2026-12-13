/* Signed full-turn angles, with a coarse sine/cosine pair and a
 * fixed-point correction for the fractional part. Retain the final
 * multiplier and flags for the command variants that expose them. */
static void sr_dsp1_sincos(SrDsp1Chip *s, uint16_t angle, unsigned *clocks) {
    s->dp &= 0xf0;
    if (angle == 0x8000) {
        s->acc_a = 0x8000;
        s->acc_b = 0;
        s->flag_a = SR_UPD77C25_FLAG_S0 | SR_UPD77C25_FLAG_S1 |
                    SR_UPD77C25_FLAG_OV0 | SR_UPD77C25_FLAG_OV1;
        s->flag_b = SR_UPD77C25_FLAG_Z;
        *clocks += 6;
        return;
    }
    unsigned neg = angle >> 15;
    unsigned mag = neg ? 65536 - angle : angle;
    unsigned index = 0x118 + (mag >> 8);
    uint16_t sine = kData[index], cosine = kData[index + 128];
    uint16_t fraction = sr_dsp1_mul((mag & 255) << 2, kData[0x218]);
    s->rp = (uint16_t)(index + 128);
    s->tr = sine;
    s->trb = 128;
    sr_dsp1_product(s, fraction, cosine);
    s->flag_a = 0;
    uint16_t x = sr_upd77c25_subtract(cosine, sr_dsp1_mul(fraction, sine), 0, &s->flag_a);
    s->flag_b = SR_UPD77C25_FLAG_Z;
    uint16_t y = sr_upd77c25_add(sine, (uint16_t)(s->product >> 16), 0, &s->flag_b);
    *clocks += 22 + 4 * neg;
    if (s->flag_a & SR_UPD77C25_FLAG_OV0) {
        x = 0x8001;
        *clocks += 1;
    }
    if (s->flag_b & SR_UPD77C25_FLAG_OV0) {
        y = 0x7fff;
        *clocks += 1;
    }
    if (neg) {
        y ^= 0xffff;
        s->flag_b = sr_dsp1_flags(y);
        y = sr_upd77c25_add(y, 1, 0, &s->flag_b);
    }
    s->acc_a = x;
    s->acc_b = y;
}

static inline uint16_t sr_dsp1_result(SrDsp1Chip *s, uint16_t m, uint16_t e,
                                      uint16_t key, unsigned *clocks) {
    s->dp = 0;
    s->flag_b = SR_UPD77C25_FLAG_Z;
    s->acc_b = 0;
    s->acc_a = sr_dsp1_clip(m, e, clocks, s, key);
    return s->acc_a;
}

static void sr_dsp1_reciprocal_command(SrDsp1Chip *s) {
    unsigned clocks = 5;
    SrDsp1Float v = sr_dsp1_norm(s->acc_a, s->dr, &clocks);
    if (!v.m) {
        sr_dsp1_product(s, s->k, 0);
        s->flag_b = SR_UPD77C25_FLAG_Z;
    }
    SrDsp1Float result = sr_dsp1_reciprocal(v, &clocks, s);
    sr_dsp1_return(s, 0x1b8);
    s->dp = 0;
    s->acc_a = 0;
    s->flag_a = SR_UPD77C25_FLAG_Z;
    s->acc_b = result.e;
    sr_dsp1_latch(s, 0x1b9, result.m, clocks);
}

/* Finish the three squared components and interpolate between adjacent
 * root table entries. The exponent is divided by two, rounding up. */
static void sr_dsp1_distance(SrDsp1Chip *s) {
    uint32_t squares = ((uint32_t)s->acc_a << 16) | s->acc_b;
    squares += ((s->product >> 16) + !!(s->flag_b & SR_UPD77C25_FLAG_C)) << 16;
    squares += sr_upd77c25_product(s->dr, s->dr);
    unsigned clocks = 11 + 13;
    SrDsp1Float f = sr_dsp1_wide(squares, &clocks);
    uint16_t e = (uint16_t)(f.e - 1);
    if (e & 1) {
        f.m = sr_dsp1_asr(f.m);
        clocks += 2;
    }
    s->trb = (uint16_t)(sr_dsp1_asr(e) + (e & 1));
    unsigned i = 0xd6 + (int16_t)sr_dsp1_mul(f.m, 64);
    uint16_t fraction = (uint16_t)(f.m << 6);
    uint16_t root = (uint16_t)(kData[i - 1] + sr_dsp1_mul(fraction, kData[i] - kData[i - 1]));
    sr_dsp1_return(s, 0x1cd);
    sr_dsp1_nested(s, 0x078);
    sr_dsp1_result(s, root, s->trb, fraction, &clocks);
    sr_dsp1_latch(s, 0, s->acc_a, clocks);
}
